//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

func endOf(t *testing.T, a *agent.Agent) agentloop.TurnEnd {
	t.Helper()
	if !agentloop.WaitIdle(a, 2*time.Minute) {
		t.Fatal("agent busy")
	}
	ss, _ := a.Session()
	e, ok := ss.Last(session.TypeTurnEnd)
	var end agentloop.TurnEnd
	if !ok || e.Decode(&end) != nil {
		t.Fatal("missing turn end")
	}
	return end
}

func TestLiveAcceptance(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Evidence", "engineer", toolModel)
	ss, _ := a.Session()
	in, err := a.Enqueue(agent.Input{Text: "Use write_file to save the word PINE in pine.txt, then read it using read_file, then reply PINE. Use those exact tool names.", AcceptanceCriteria: []string{"tool:read_file", "answer:PINE"}, Deliverables: []string{"file:pine.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	_, msg := waitTurn(t, a, ss, in.ID, 2*time.Minute)
	te := endOf(t, a)
	if te.Verification == nil || !te.Verification.Passed || len(te.Verification.Evidence) != 3 || msg.Model.Full() != toolModel {
		t.Fatalf("%+v", te)
	}
	usage := kernel.Use[*compaction.Service](e.h.Root(), agentloop.CompactionKey)
	for range 2 {
		b, err := usage.Usage(a.ID(), ss.ID())
		if err != nil || b.Used <= 0 || !b.Recorded {
			t.Fatalf("usage %v, recorded %v used %d", err, b.Recorded, b.Used)
		}
		t.Logf("measured usage %d estimated %d threshold %.3f evidence %v", b.Used, b.Estimated, b.Threshold, te.Verification.Evidence)
	}
}

func TestLiveHandoff(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Delegator", "coordinator", toolModel)
	ss, _ := a.Session()
	svc := kernel.Use[*subagent.Service](e.h.Root(), subagent.ServiceKey)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	res, err := svc.Spawn(ctx, "local", subagent.Request{Parent: a.ID(), ParentSession: ss.ID(), Depth: 1, Task: "Return a JSON object with the key result and numeric value 42. No markdown.", AcceptanceCriteria: []string{"json:result"}, Deliverables: []string{"answer:42"}})
	if err != nil || res.StopReason != "completed" || res.Handoff == nil || len(res.Handoff.Evidence) != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	ev, ok := ss.Last(subagent.TypeFinished)
	var d subagent.FinishedData
	if !ok || ev.Decode(&d) != nil || d.Receipt == nil || d.Receipt.Handoff == nil || len(d.Receipt.Handoff.Evidence) != 2 {
		t.Fatal("missing receipt")
	}
	t.Log(res.Output, res.Handoff.Evidence)
}

// Two real calls share one agent, session and tag. The waiter registered
// for the second input must ignore the first turn ending.
func TestMagpieQueuedInputs(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Queue", "echo the current code only", toolModel)
	a.Pause()
	first, err := a.Enqueue(agent.Input{Text: "Reply with only ALPHA17.", Tag: "shared", Queue: true, Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var id string
	end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "Reply with only BETA28.", Tag: first.Tag, Mode: agent.ModeReadOnly}, func(in agent.Input) {
		id = in.ID
		a.Resume()
	})
	if err != nil || end.Input.ID != id || end.Status != "completed" || strings.TrimSpace(end.Text) != "BETA28" {
		t.Fatalf("wrong turn: %+v %v", end, err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	var replies []string
	var last int64
	for ev := range ss.All() {
		if ev.Agent == a.ID() && ev.Type == session.TypeAssistantMessage {
			var msg session.AssistantMessage
			if ev.Decode(&msg) != nil || msg.Model.Provider != magpie.ProviderID {
				t.Fatal("missing Magpie response")
			}
			replies = append(replies, strings.TrimSpace(msg.Message.Text()))
			last = ev.Seq
		}
	}
	if len(replies) != 2 || replies[0] != "ALPHA17" || replies[1] != "BETA28" || last != end.AnswerSeq {
		t.Fatalf("mismatched replies %q at #%d, waiter returned #%d", replies, last, end.AnswerSeq)
	}
	t.Logf("queued replies %q, matched #%d", replies, last)
}

func TestLiveLastStep(t *testing.T) {
	e := startAt(t, t.TempDir(), "\n- id: agent-loop\n  config:\n    maxSteps: 1\n")
	a := e.newAgent(t, "Last", "answer briefly", toolModel)
	ss, _ := a.Session()
	var seen atomic.Int32
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		if seen.Add(1) == 1 {
			if _, err := a.Enqueue(agent.Input{Text: "Reply only BETA."}); err != nil {
				return r, err
			}
		}
		return next(ctx, r)
	})
	ask(t, a, "Reply only ALPHA.", 2*time.Minute)
	end := endOf(t, a)
	if end.Status != "completed" || seen.Load() != 2 || count(ss, session.TypeTurnStart) != 2 {
		t.Fatalf("requests %d %+v", seen.Load(), end)
	}
}

func TestLiveRestartQueue(t *testing.T) {
	root := t.TempDir()
	e := startAt(t, root, "")
	a := e.newAgent(t, "Resuming", "echo only", toolModel)
	id := a.ID()
	ss, _ := a.Session()
	a.Pause()
	var ids []string
	for i := range 4 {
		in, err := a.Enqueue(agent.Input{Text: fmt.Sprintf("Reply exactly TOKEN%d", i), Queue: true, Front: i == 1, Mode: agent.ModeReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	if !a.Move(ids[2], -1) || !a.Steer(ids[3]) {
		t.Fatal("order")
	}
	// Simulate a shutdown after claim + durable user message, before turn/start.
	ss.MustAppend(session.TypeInputClaimed, id, map[string]string{"id": ids[3], "phase": "claimed"})
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{InputID: ids[3], Text: "Reply exactly TOKEN3", To: id})
	e.h.Close()
	e = startAt(t, root, "")
	a, _ = e.agents.Get(id)
	q := a.Queue()
	if len(q) != 4 || !q[0].Logged || q[0].Queue || q[0].Mode != agent.ModeReadOnly {
		t.Fatalf("queue %+v", q)
	}
	for i, n := range []int{3, 1, 2, 0} {
		if q[i].ID != ids[n] {
			t.Fatal("order", i)
		}
	}
	a.Resume()
	te := endOf(t, a)
	ss, _ = a.Session()
	if te.Status != "completed" || count(ss, session.TypeUserMessage) != 4 || count(ss, session.TypeAssistantMessage) != 4 {
		t.Fatalf("%+v", te)
	}
	var order []string
	for ev := range ss.All() {
		if ev.Type == session.TypeAssistantMessage {
			var m session.AssistantMessage
			ev.Decode(&m)
			order = append(order, m.Message.Text())
		}
	}
	t.Log("restored answers", order)
	for i, n := range []int{3, 1, 2, 0} {
		if !strings.Contains(order[i], fmt.Sprintf("TOKEN%d", n)) {
			t.Fatal("wrong reply", i)
		}
	}
}

// Use real Magpie replies and inject only the exceptional stop signal.
func TestLiveWorkflowStops(t *testing.T) {
	for _, stop := range []string{"max_tokens", llm.StopRefusal, "empty"} {
		t.Run(stop, func(t *testing.T) {
			e := start(t)
			a := e.newAgent(t, "Writer", "writer", toolModel)
			var attempts atomic.Int32
			agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
				if strings.TrimSpace(r.Message.Text()) != "" {
					attempts.Add(1)
				}
				if stop == "empty" {
					r.Message = llm.TextMessage(llm.RoleAssistant, "")
				} else {
					r.StopReason = stop
				}
				return next(ctx, r)
			})
			svc := kernel.Use[*workflows.Service](e.h.Root(), workflows.ServiceKey)
			wf, err := svc.Create(workflows.Workflow{Name: "Stop", Steps: []workflows.Step{{ID: "a", Kind: "agent", Agent: a.ID(), Prompt: "Reply exactly FIRST."}, {ID: "b", Kind: "agent", Agent: a.ID(), Prompt: "Repeat {{prev}}"}}})
			if err != nil {
				t.Fatal(err)
			}
			run, err := svc.Start(wf.ID, "go")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			result, err := svc.Wait(ctx, run.ID)
			if err != nil || result.Status != workflows.StatusFailed || attempts.Load() != 1 {
				t.Fatalf("%v %s %d", err, result.Status, attempts.Load())
			}
			t.Log(stop, result.Status)
		})
	}
}

func TestLiveBoundedReplan(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Recheck", "answer briefly", toolModel)
	ss, _ := a.Session()
	_, err := a.Enqueue(agent.Input{Text: "Reply only READY. Do not call any tools. A missing tool is unavailable.", AcceptanceCriteria: []string{"tool:unavailable_receipt"}})
	if err != nil {
		t.Fatal(err)
	}
	end := endOf(t, a)
	if end.Status != "blocked" || end.Verification == nil || len(end.Verification.Missing) != 1 {
		t.Fatalf("%+v", end)
	}
	n := 0
	for ev := range ss.All() {
		if ev.Type == session.TypeInject {
			var d session.InjectData
			json.Unmarshal(ev.Data, &d)
			if d.Source == "verify" {
				n++
			}
		}
	}
	if n != 2 {
		t.Fatalf("replans %d", n)
	}
}

// Cut a genuine tool-using trace at three durability boundaries, then boot
// the full stack against the resulting logs. No real user data is copied.
func TestLiveCrashBoundaries(t *testing.T) {
	root := t.TempDir()
	e := startAt(t, root, "")
	a := e.newAgent(t, "Replay", "engineer", toolModel)
	id := a.ID()
	ss, _ := a.Session()
	ask(t, a, "Use write_file exactly once to create receipt.txt with content TULIP. When that succeeds just reply TULIP. No other tools.", 2*time.Minute)
	endOf(t, a)
	a.Pause()
	var source agent.Input
	var call llm.ToolCall
	var cut, done, answer int64
	for ev := range ss.All() {
		switch ev.Type {
		case session.TypeInputQueued:
			ev.Decode(&source)
		case session.TypeToolCall:
			var c session.ToolCallData
			ev.Decode(&c)
			if c.Call.Name == "write_file" {
				cut = ev.Seq
				call = c.Call
			}
		case session.TypeToolResult:
			var r llm.ToolResult
			ev.Decode(&r)
			if r.CallID == call.ID && !r.IsError {
				done = ev.Seq
			}
		case session.TypeAssistantMessage:
			answer = ev.Seq
		}
	}
	if !(cut > 0 && done > cut && answer > done) {
		t.Fatalf("missing trace %d %d %d", cut, done, answer)
	}
	var sessions []string
	for i, limit := range []int64{cut, done, answer} {
		dest, err := e.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{id}})
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, dest.ID())
		in := source
		in.ID = fmt.Sprintf("crash-%d", i)
		in.Session = dest.ID()
		in.Queue = true
		dest.MustAppend(session.TypeInputQueued, id, in)
		dest.MustAppend(session.TypeInputClaimed, id, map[string]string{"id": in.ID})
		dest.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: in.Text, To: id, InputID: in.ID})
		dest.MustAppend(session.TypeTurnStart, id, agentloop.TurnStart{Input: in.ID})
		for ev := range ss.All() {
			if ev.Seq > limit {
				break
			}
			switch ev.Type {
			case session.TypeAssistantMessage, session.TypeStepStart, session.TypeStepEnd, session.TypeToolCall, session.TypeToolResult:
				dest.MustAppend(ev.Type, id, ev.Data)
			}
		}
	}
	e.h.Close()
	e = startAt(t, root, "")
	a, _ = e.agents.Get(id)
	if len(a.Queue()) != 3 {
		t.Fatalf("restored %d", len(a.Queue()))
	}
	var attempts atomic.Int32
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		if attempts.Add(1) == 1 {
			// The first real continuation attempts the same already-completed
			// operation. Its original result must be reused.
			call.ID = "duplicate"
			r.StopReason = "tool_use"
			r.Message.Parts = []llm.Part{{Type: "tool_call", ToolCall: &call}}
		}
		return next(ctx, r)
	})
	a.Resume()
	if !agentloop.WaitIdle(a, 2*time.Minute) {
		t.Fatal("busy")
	}
	for i, sid := range sessions {
		dest, _ := e.agents.Sessions().Get(sid)
		ev, ok := dest.Last(session.TypeTurnEnd)
		var te agentloop.TurnEnd
		if !ok || ev.Decode(&te) != nil || te.Status != []string{"blocked", "completed", "completed"}[i] || count(dest, session.TypeToolCall) != 1 {
			t.Fatalf("cut %d %+v", i, te)
		}
		if i == 1 && count(dest, session.TypeToolResult) < 2 {
			t.Fatal("missing reused result")
		}
		if i == 2 && count(dest, session.TypeAssistantMessage) != count(ss, session.TypeAssistantMessage) {
			t.Fatal("answer repeated")
		}
		t.Log(sid, ev.Phase, te.Steps)
	}
}
