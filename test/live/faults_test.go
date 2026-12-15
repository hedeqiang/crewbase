//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/attachments"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
)

// Discard one real reply to simulate a late provider rate limit.
type limited struct {
	llm.Adapter
	delay time.Duration
	calls atomic.Int32
}

func (l *limited) ID() string { return "limited" }
func (l *limited) Stream(ctx context.Context, req llm.Request, emit func(llm.Chunk) error) (llm.Response, error) {
	if l.calls.Add(1) == 1 {
		r, err := l.Adapter.Stream(ctx, req, func(llm.Chunk) error { return nil })
		if err != nil || r.Message.Text() == "" {
			return r, err
		}
		return llm.Response{}, &llm.Error{Provider: l.ID(), Kind: llm.ErrRateLimited, RetryAfter: l.delay, Message: "injected after Magpie reply"}
	}
	return l.Adapter.Stream(ctx, req, emit)
}

func TestLiveRetryAndRouting(t *testing.T) {
	for _, delay := range []time.Duration{300 * time.Millisecond, time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			e := startAt(t, t.TempDir(), "\n- id: router\n  config:\n    adaptive: true\n")
			reg := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey)
			ad, _ := reg.Get("magpie")
			l := &limited{Adapter: ad, delay: delay}
			if err := reg.Register(e.h.Root(), l); err != nil {
				t.Fatal(err)
			}
			bad := "limited/" + strings.TrimPrefix(toolModel, "magpie/")
			a := e.newAgent(t, "Retry", "short replies", bad)
			_, err := a.Enqueue(agent.Input{Text: "Reply READY."})
			if err != nil {
				t.Fatal(err)
			}
			end := endOf(t, a)
			if delay < time.Second {
				if l.calls.Load() != 2 || end.Status != "completed" {
					t.Fatalf("requests %d %+v", l.calls.Load(), end)
				}
				// After the cooldown the first model is usable again. A new conversation
				// should prefer the other configured model based on the failed attempt.
				b := e.newAgent(t, "Adaptive", "short replies", bad, toolModel)
				_, m := ask(t, b, "Reply ADAPTED", 2*time.Minute)
				if m.Model.Full() != toolModel {
					t.Fatal("did not adapt", m.Model)
				}
			} else {
				if end.Status != "failed" || l.calls.Load() != 1 {
					t.Fatalf("requests %d %+v", l.calls.Load(), end)
				}
				a.Enqueue(agent.Input{Text: "Reply AGAIN"})
				if endOf(t, a).Status != "failed" || l.calls.Load() != 1 {
					t.Fatal("cooldown bypass")
				}
			}
		})
	}
}

func TestLiveStall(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Stall", "short replies", toolModel)
	ss, _ := a.Session()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(a.Workspace(), name), []byte("unchanged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var requests atomic.Int32
	// Simulate a provider repeating the same two read requests. The next
	// real request must include the watchdog intervention.
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		if requests.Add(1) == 1 {
			if r.Message.Text() == "" {
				return r, fmt.Errorf("no Magpie response")
			}
			r.StopReason = "tool_use"
			r.Message.Parts = nil
			for i := range 6 {
				c := llm.ToolCall{ID: fmt.Sprintf("call%d", i), Name: "read_file", Args: json.RawMessage(fmt.Sprintf(`{"path":"%c.txt"}`, 'a'+i%2))}
				r.Message.Parts = append(r.Message.Parts, llm.Part{Type: "tool_call", ToolCall: &c})
			}
		}
		return next(ctx, r)
	})
	ask(t, a, "Reply only DONE. No more actions needed.", 2*time.Minute)
	var d session.InjectData
	ev, ok := ss.Last(session.TypeInject)
	if !ok || ev.Decode(&d) != nil || d.Source != "watchdog" || requests.Load() < 2 {
		t.Fatalf("%+v", d)
	}
}

func TestLiveAttachmentAndCompaction(t *testing.T) {
	e := startAt(t, t.TempDir(), "\n- id: compaction\n  config:\n    keepRecentTokens: 30\n    pruneToolResultChars: 400\n- id: router\n  config:\n    routes: []\n")
	a := e.newAgent(t, "Logs", "summarize evidence", toolModel)
	ss, _ := a.Session()
	body := strings.Repeat("harmless sample line\n", 120) + "\nFAIL CheckOrange\n" + strings.Repeat("more sample line\n", 120)
	excerpt, n := compaction.Prune([]llm.Message{{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "sample", Content: body}}}}}, 400, ss.ID(), nil)
	if n != 1 {
		t.Fatal("not pruned")
	}
	at, err := attachments.Save(a.Workspace(), "sample.txt", []byte(excerpt[0].Parts[0].ToolResult.Content), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	in, err := a.Enqueue(agent.Input{Text: "Which check failed in the attached text? Just its name.", Attachments: []llm.Attachment{at}})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := waitTurn(t, a, ss, in.ID, 2*time.Minute)
	if !strings.Contains(text, "CheckOrange") {
		t.Fatal(text)
	}
	rec, _, ok := kernel.Use[agentloop.SentRequests](e.h.Root(), agentloop.SentRequestsKey).LastSent(a.ID(), ss.ID())
	if !ok {
		t.Fatal("no snapshot")
	}
	found := false
	for _, m := range rec.Messages {
		for _, p := range m.Parts {
			if x := p.Attachment; x != nil {
				found = true
				if x.Tokens == 0 || x.Text != "" || x.Alt != "" || len(x.Data) > 0 {
					t.Fatal("snapshot retained payload")
				}
			}
		}
	}
	if !found {
		t.Fatal("missing attachment")
	}
	ask(t, a, "The following is filler. Reply OK.\n"+strings.Repeat("sample data ", 100), 2*time.Minute)
	svc := kernel.Use[*compaction.Service](e.h.Root(), agentloop.CompactionKey)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	result, err := svc.CompactNow(ctx, a.ID(), ss.ID())
	if err != nil || result.Method != "model" {
		t.Fatalf("compact %v %s", err, result.Method)
	}
	t.Log("summary", result.Method, result.UptoSeq)
	text, _ = ask(t, a, "Recall the exact name of the failed check from the first message.", 2*time.Minute)
	if !strings.Contains(text, "CheckOrange") {
		t.Fatal(text)
	}
}

func TestLiveConsumers(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Outcome", "answer very briefly", toolModel)
	var real atomic.Int32
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		if r.Message.Text() != "" {
			real.Add(1)
		}
		r.StopReason = "max_tokens"
		return next(ctx, r)
	})
	t.Run("goal", func(t *testing.T) {
		svc := kernel.Use[*goals.Service](e.h.Root(), goals.ServiceKey)
		ss, _ := a.Session()
		if _, err := svc.Set(ss.ID(), goals.SetOptions{Objective: "Answer ORANGE and do nothing else.", Agent: a.ID(), Authorize: true, NoKickoff: true}); err != nil {
			t.Fatal(err)
		}
		a.Enqueue(agent.Input{Text: "Just reply ORANGE."})
		if endOf(t, a).Status != "incomplete" {
			t.Fatal("bad outcome")
		}
		g, err := svc.Get(ss.ID())
		if err != nil || g.Status != goals.StatusBlocked {
			t.Fatalf("%v %+v", err, g)
		}
	})
	t.Run("routine", func(t *testing.T) {
		svc := kernel.Use[*routines.Service](e.h.Root(), routines.ServiceKey)
		r, err := svc.Create(routines.Routine{Name: "test routine", Prompt: "Please reply ORANGE.", Schedule: "webhook", Agent: a.ID(), Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.RunNow(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 2*time.Minute) {
			t.Fatal("busy")
		}
		runs, err := svc.Runs(r.ID)
		if err != nil || len(runs) == 0 || runs[0].Status != routines.StatusFailed {
			t.Fatalf("%v %+v", err, runs)
		}
	})
	t.Run("im", func(t *testing.T) {
		transport := imtest.NewFake()
		if _, err := e.h.Load(imtest.Plugin("capture", transport), kernel.LoadOptions{Config: map[string]any{"channel": "room", "allowUsers": []string{"ada"}, "defaultAgent": a.ID(), "stateDir": e.root, "relayReplies": true}}); err != nil {
			t.Fatal(err)
		}
		g := kernel.Use[*im.Gateway](e.h.Root(), im.ServicePrefix+"capture")
		g.Message(t.Context(), im.Inbound{User: im.User{ID: "ada"}, Chat: "room", Direct: true, Private: true, MessageID: "sample", Text: "Reply ORANGE."})
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			for _, m := range append(transport.Posts(), transport.Edits()...) {
				if strings.Contains(fmt.Sprint(m.Msg), "任务没有完成") {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("missing failure relay")
	})
	if real.Load() < 3 {
		t.Fatalf("real answers %d", real.Load())
	}
}

func TestLiveWaitingAndApproval(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Approvals", "use the requested tools", toolModel)
	ss, _ := a.Session()
	tools.PreExecute.Use(e.h.Root(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call.Name == "bash" {
			d.RequireApproval("live test approval")
		}
		return next(ctx, d)
	})
	// Inbox.prepare precedes the durable approval/asked event. Wait for
	// publication, then bind the decision to that exact request.
	asked := make(chan approval.Request, 4)
	approval.Asked.Listen(e.h.Root(), func(req approval.Request) {
		if req.Agent == a.ID() {
			asked <- req
		}
	})
	for _, phase := range []string{"waiting_user", "waiting_approval"} {
		in := agent.Input{Text: "Ask me which color I prefer, using the ask_user tool with choices red and blue. After my reply just repeat my choice."}
		decision := approval.Decision{Outcome: approval.OutcomeRejected, Message: "Blue"}
		if phase == "waiting_approval" {
			in = agent.Input{Text: "Use bash once with the exact command 'printf ORANGE' without quotes. Reply with its output.", AcceptanceCriteria: []string{"test:printf ORANGE"}}
			decision = approval.Decision{Outcome: approval.OutcomeAllowedOnce}
		}
		if _, err := a.Enqueue(in); err != nil {
			t.Fatal(err)
		}
		var pending approval.Request
		select {
		case pending = <-asked:
		case <-time.After(time.Minute):
			t.Fatal("approval was not announced")
		}
		ev, ok := ss.Last(session.TypeApprovalAsked)
		var recorded approval.Request
		if !ok || ev.Decode(&recorded) != nil || recorded.CallID != pending.CallID || ev.Phase != phase {
			t.Fatalf("expected %s got %s for %s", phase, ev.Phase, pending.Tool)
		}
		if phase == "waiting_approval" && (pending.Tool != "bash" || !strings.Contains(pending.Summary, "printf ORANGE")) {
			t.Fatal("unexpected request")
		}
		if phase == "waiting_approval" {
			var d session.ToolCallData
			last, _ := ss.Last(session.TypeToolCall)
			last.Decode(&d)
			var args struct{ Command string }
			if d.Call.ID != pending.CallID || json.Unmarshal(d.Call.Args, &args) != nil || args.Command != "printf ORANGE" {
				t.Fatal("unexpected command")
			}
		}
		if !e.inbox.DecidePending(pending, decision) {
			t.Fatal("request expired")
		}
		te := endOf(t, a)
		if te.Status != "completed" || phase == "waiting_approval" && (te.Verification == nil || !te.Verification.Passed) {
			t.Fatalf("%+v", te)
		}
		t.Log(phase, te.Status)
	}
}

func TestLiveJournalFailure(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Journal", "use write_file", toolModel)
	ss, _ := a.Session()
	defer ss.SetFailAppend(nil)
	ended := make(chan agentloop.TurnEnd, 1)
	agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) {
		if ev.Agent == a.ID() {
			ended <- ev.TurnEnd
		}
	})
	tools.OnResult.Listen(e.h.Root(), func(ex tools.Execution) {
		if ex.Call.Agent == a.ID() && ex.Call.Name == "write_file" && !ex.Result.IsError {
			ss.SetFailAppend(fmt.Errorf("injected journal failure"))
		}
	})
	if _, err := a.Enqueue(agent.Input{Text: "Use write_file to create sample.txt with text APPLE. Then reply APPLE."}); err != nil {
		t.Fatal(err)
	}
	select {
	case end := <-ended:
		if end.Status != "failed" || count(ss, session.TypeToolCall) == 0 || count(ss, session.TypeTurnEnd) != 0 {
			t.Fatalf("%+v", end)
		}
		if b, err := os.ReadFile(filepath.Join(a.Workspace(), "sample.txt")); err != nil || !strings.Contains(string(b), "APPLE") {
			t.Fatal("missing tool effect")
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("timeout")
	}
}

func TestLiveCancellation(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Cancel", "reply briefly", toolModel)
	var received atomic.Bool
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		received.Store(r.Message.Text() != "")
		a.Stop()
		return next(ctx, r)
	})
	if _, err := a.Enqueue(agent.Input{Text: "Reply HELLO."}); err != nil {
		t.Fatal(err)
	}
	if end := endOf(t, a); end.Status != "cancelled" || !received.Load() {
		t.Fatalf("%+v", end)
	}
}
