package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// AttemptMetric contains no prompt, arguments, or response data.
type AttemptMetric struct {
	Model          llm.ModelRef
	Latency, First time.Duration
	OK             bool
}
type ToolMetric struct {
	Model llm.ModelRef
	OK    bool
}

var AttemptMeasured = kernel.NewEmit[AttemptMetric]("agent/attempt-measured")
var ToolMeasured = kernel.NewEmit[ToolMetric]("agent/tool-measured")

type retryBudget struct {
	count  int
	waited time.Duration
}

func (b *retryBudget) take(delay time.Duration) bool {
	if b.count >= 6 || b.waited+delay > 10*time.Second {
		return false
	}
	b.count++
	b.waited += delay
	return true
}

// Preserve large numbers when canonicalizing JSON for recovery and loop detection.
func callKey(name string, args json.RawMessage) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	if dec.Decode(&v) == nil {
		if data, err := json.Marshal(v); err == nil {
			args = data
		}
	}
	return name + "\x00" + string(args)
}

type turnState struct {
	ssh          sshProgress
	watch        stuckWatch
	strategy     strategy
	recordErr    error
	retry        retryBudget
	answer       *llm.Response
	successes    map[string]llm.ToolResult
	stop, parked bool
	// partial: the answer text the cancelled model call had streamed.
	partial       string
	replans       int
	progress      int
	continuations int
}

// previous is the result a call had before a restart, when the resumed
// model asks for it again. Each serves once (a repeated call is a new
// call), and none after any call really ran: the world may have changed.
func (s *turnState) previous(c tools.Call) (llm.ToolResult, bool) {
	if len(s.successes) == 0 {
		return llm.ToolResult{}, false
	}
	k := callKey(c.Name, c.Args)
	r, ok := s.successes[k]
	delete(s.successes, k)
	return r, ok
}

// turnEvents includes earlier attempts of this same input after a restart.
func turnEvents(ss *session.Session, id, input string) []session.Event {
	events := ss.View()
	start := len(events)
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Agent != id || e.Type != session.TypeTurnStart {
			continue
		}
		var ts TurnStart
		if e.Decode(&ts) != nil || ts.Input != input {
			break
		}
		start = i
	}
	return events[start:]
}

// Only a terminal read can be safely requested again after an abrupt exit.
// In particular, line/input, interrupts and one-shot shell commands may
// already have had effects on the host.
func sshReadWait(name string, args json.RawMessage) int {
	var p struct {
		Terminal string
		Wait     int `json:"wait_ms"`
	}
	if name != "bash" || json.Unmarshal(args, &p) != nil || p.Terminal != "read" {
		return -1
	}
	return max(0, p.Wait)
}

// unansweredApproval is the result of a call whose approval card was open
// when Crewbase stopped.
const unansweredApproval = "Not run: Crewbase restarted while this call was waiting for approval, and nobody had answered. If it is still needed, call it again; the person is asked again."

// Recover from the same durable events used for projection. A model request
// alone never means a tool ran. A recorded call without a result may have
// committed externally, so only known read-only operations can be retried.
func (s *turnState) recover(ctx context.Context, l *loop, a *agent.Agent, ss *session.Session, in agent.Input) error {
	pending := map[string]llm.ToolCall{}
	asked, decided := map[string]bool{}, map[string]bool{}
	s.successes = map[string]llm.ToolResult{}
	for _, e := range turnEvents(ss, a.ID(), in.ID) {
		if e.Agent != a.ID() {
			if e.Type == session.TypeUserMessage {
				var m session.UserMessage
				if e.Decode(&m) == nil && m.To == a.ID() {
					s.answer = nil
					s.stop = false
					s.parked = false
				}
			}
			continue
		}
		switch e.Type {
		case session.TypeStepStart, session.TypeInject:
			s.answer = nil
			s.stop = false
			s.parked = false
			if in.Remote != "" && e.Type == session.TypeStepStart {
				var step StepStart
				if e.Decode(&step) == nil && s.ssh.observeBoot(step.SSHBoot) {
					clear(s.successes)
				}
			}
			if e.Type == session.TypeInject {
				var d session.InjectData
				if e.Decode(&d) == nil {
					switch d.Source {
					case "verify":
						s.replans++
					case "progress":
						s.progress++
					case "continue":
						s.continuations++
					}
				}
			}
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			s.answer = nil
			if e.Decode(&m) == nil && len(m.Message.ToolCalls()) == 0 {
				s.answer = &llm.Response{Message: m.Message, Usage: m.Usage, StopReason: m.Stop}
			}
		case session.TypeToolCall:
			s.progress = 0
			s.continuations = 0
			var d session.ToolCallData
			if e.Decode(&d) != nil {
				return fmt.Errorf("工具调用记录损坏，请核对执行结果。")
			}
			// Nested reads are audit records, never reusable direct calls.
			if d.ParentID == "" {
				pending[d.Call.ID] = d.Call
			}
		case session.TypeApprovalAsked:
			// a form or question a running tool shows is not an approval
			var req approval.Request
			if e.Decode(&req) == nil && req.Elicit == nil {
				asked[req.CallID] = true
			}
		case session.TypeApprovalDecided:
			var dd approval.DecidedData
			if e.Decode(&dd) == nil {
				decided[dd.CallID] = true
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if e.Decode(&r) != nil {
				continue
			}
			s.stop = s.stop || r.StopTurn
			s.parked = s.parked || r.Parked
			if c, ok := pending[r.CallID]; ok && c.Name == r.Name && !r.Parked && !r.Denied {
				if in.Remote != "" {
					s.ssh.record(c.Name, c.Args, !r.IsError)
				}
				if !r.IsError && (in.Remote == "" || sshReadWait(c.Name, c.Args) < 0) {
					s.successes[callKey(c.Name, c.Args)] = r.ToolResult
				}
			}
			delete(pending, r.CallID)
		}
	}
	for _, c := range pending {
		if asked[c.ID] && !decided[c.ID] {
			// nobody approved it, so it never ran: the model can ask again
			if _, err := ss.Append(session.TypeApprovalDecided, a.ID(), approval.DecidedData{
				CallID: c.ID, Agent: a.ID(), Session: ss.ID(), Tool: c.Name,
				Decision: approval.Decision{Outcome: approval.OutcomeCancelled, By: "system", Message: "restarted before an answer"},
			}); err != nil {
				return err
			}
			if _, err := ss.Append(session.TypeToolResult, a.ID(), session.ToolResultData{Denied: true, ToolResult: llm.ToolResult{
				CallID: c.ID, Name: c.Name, IsError: true, Content: unansweredApproval,
			}}); err != nil {
				return err
			}
			continue
		}
		if in.Remote != "" && sshReadWait(c.Name, c.Args) >= 0 {
			// A hard exit can leave a tool call without its matching result.
			// Close the old read explicitly so providers and UI see a complete pair.
			if _, err := ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{
				CallID: c.ID, Name: c.Name, IsError: true,
				Content: "SSH terminal read interrupted by restart. Read again for current output.",
			}); err != nil {
				return err
			}
			continue
		}
		if s.ssh.lostLaunch(ctx, l, a.ID(), ss.ID(), in.Remote, c) {
			if _, err := ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{CallID: c.ID, Name: c.Name, IsError: true, Content: interruptedLaunch}); err != nil {
				return err
			}
			s.ssh.record(c.Name, c.Args, false)
			continue
		}
		t, ok := l.toolsReg.Get(a.ID(), c.Name)
		if !ok || t.Category != tools.CategoryRead || t.Classify != nil {
			return fmt.Errorf("重启前的工具 %s 缺少执行结果，请先核对是否已生效。", c.Name)
		}
	}
	return nil
}
