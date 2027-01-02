package agentloop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestContinuationSkipsMidStepJoinAndPreservesPrefix(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, map[string]any{"ids": []string{"m"}}},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"m/default"}}},
		{Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("m")
	m := ad.(*mock.Adapter)
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	a, err := agents.Create(agent.Spec{Name: "Cont"})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var ends []TurnEndEvent
	TurnEnded.Listen(r, func(e TurnEndEvent) {
		mu.Lock()
		ends = append(ends, e)
		mu.Unlock()
	})

	var step atomic.Int32
	m.Script = func(req llm.Request) (llm.Response, error) {
		n := step.Add(1)
		switch n {
		case 1:
			// Enqueue a follow-up user message right before the continuation step starts.
			_, _ = a.Enqueue(agent.Input{Session: ss.ID(), Text: "follow up question"})
			return llm.Response{
				StopReason: "max_tokens",
				Message:    llm.TextMessage(llm.RoleAssistant, "Part 1 "),
			}, nil
		case 2:
			// Step 2 must be the pure continuation step without absorbing the queued message yet.
			for _, msg := range req.Messages {
				if strings.Contains(msg.Text(), "follow up question") {
					t.Errorf("continuation step prematurely absorbed queued user message: %+v", req.Messages)
				}
			}
			return llm.Response{
				StopReason: "end",
				Message:    llm.TextMessage(llm.RoleAssistant, "Part 2"),
			}, nil
		default:
			return llm.Response{
				StopReason: "end",
				Message:    llm.TextMessage(llm.RoleAssistant, "Follow up answer"),
			}, nil
		}
	}

	if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: "write long answer"}); err != nil {
		t.Fatal(err)
	}
	if !WaitIdle(a, 5*time.Second) {
		t.Fatal("timed out")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(ends) == 0 {
		t.Fatal("expected turn end")
	}
	// Part 1 and Part 2 must both be preserved (not dropped by a mid-continuation join).
	allEvents := ss.Events()
	var sawContinue, sawPart1, sawPart2 bool
	for _, ev := range allEvents {
		if ev.Type == session.TypeInject && strings.Contains(string(ev.Data), `"source":"continue"`) {
			sawContinue = true
		}
		if ev.Type == session.TypeAssistantMessage {
			if strings.Contains(string(ev.Data), "Part 1 ") {
				sawPart1 = true
			}
			if strings.Contains(string(ev.Data), "Part 2") {
				sawPart2 = true
			}
		}
	}
	if !sawContinue || !sawPart1 || !sawPart2 {
		t.Fatalf("missing continuation events: continue=%v part1=%v part2=%v", sawContinue, sawPart1, sawPart2)
	}
	// Verify readTurnAnswer right after Part 2 (before follow-up join) preserves Part 1 + Part 2.
	if !strings.Contains(ends[0].Text, "Follow up answer") && !strings.Contains(ends[0].Text, "Part 1 Part 2") {
		t.Fatalf("unexpected TurnEnd text: %q", ends[0].Text)
	}
}

func TestCategoryNoneToolsRunSequentially(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, map[string]any{"ids": []string{"m"}}},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"m/default"}}},
		{Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	var active, peak atomic.Int32
	tr := kernel.Use[*tools.Registry](r, tools.ServiceKey)
	tr.Register(r, &tools.Tool{
		Name:     "stateful_ctrl",
		Category: tools.CategoryNone,
		Params:   tools.Schema(map[string]any{"n": tools.Prop("string", "n")}),
		Execute: func(context.Context, tools.Call) (tools.Result, error) {
			cur := active.Add(1)
			defer active.Add(-1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			return tools.Text("ok"), nil
		},
	})

	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("m")
	m := ad.(*mock.Adapter)
	var step atomic.Int32
	m.Script = func(llm.Request) (llm.Response, error) {
		if step.Add(1) == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
					{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "s1", Name: "stateful_ctrl", Args: json.RawMessage(`{"n":"1"}`)}},
					{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "s2", Name: "stateful_ctrl", Args: json.RawMessage(`{"n":"2"}`)}},
				}},
			}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
	}

	a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Serial"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enqueue(agent.Input{Text: "run"}); err != nil {
		t.Fatal(err)
	}
	if !WaitIdle(a, 5*time.Second) {
		t.Fatal("timed out")
	}
	if peak.Load() != 1 {
		t.Fatalf("CategoryNone tools ran concurrently with peak=%d, want 1", peak.Load())
	}
}

func TestRecoveryResetsStopAndParkedAfterLaterStep(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{llm.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Rec"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	in := agent.Input{ID: "in_rec", Session: ss.ID(), Text: "work"}
	ss.MustAppend(session.TypeTurnStart, a.ID(), TurnStart{Input: in.ID})
	ss.MustAppend(session.TypeToolCall, a.ID(), session.ToolCallData{Call: llm.ToolCall{ID: "c1", Name: "goal_complete", Args: json.RawMessage(`{}`)}})
	ss.MustAppend(session.TypeToolResult, a.ID(), session.ToolResultData{
		StopTurn:   true,
		Parked:     true,
		ToolResult: llm.ToolResult{CallID: "c1", Name: "goal_complete", Content: "done"},
	})
	// Verification rejected goal_complete and injected a repair instruction + started step 2.
	ss.MustAppend(session.TypeInject, a.ID(), session.InjectData{Source: "verify", Text: "missing evidence"})
	ss.MustAppend(session.TypeStepStart, a.ID(), StepStart{Step: 2})

	l := &loop{toolsReg: kernel.Use[*tools.Registry](r, tools.ServiceKey)}
	var st turnState
	if err := st.recover(t.Context(), l, a, ss, in); err != nil {
		t.Fatal(err)
	}
	if st.stop || st.parked {
		t.Fatalf("expected s.stop and s.parked reset after TypeInject/TypeStepStart, got stop=%v parked=%v", st.stop, st.parked)
	}
}

type blockingSubagentProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p blockingSubagentProvider) Name() string { return "blocking" }
func (p blockingSubagentProvider) Spawn(_ context.Context, _ subagent.Request) (subagent.Result, error) {
	close(p.started)
	<-p.release
	return subagent.Result{Output: "ok"}, nil
}

func TestDelegateConcurrencyLimitSubtractsActive(t *testing.T) {
	t.Parallel()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	svc := subagent.NewService(subagent.Limits{MaxConcurrent: 3, MaxDepth: 2})
	h.Root().MustProvide(subagent.ServiceKey, svc)

	l := &loop{c: h.Root()}
	if got := l.delegateConcurrencyLimit("a1"); got != 3 {
		t.Fatalf("initial limit = %d, want 3", got)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	if err := svc.Register(h.Root(), blockingSubagentProvider{started: started, release: release}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = svc.Spawn(t.Context(), "blocking", subagent.Request{Parent: "a1", Task: "bg1"})
		close(done)
	}()
	<-started
	if got := l.delegateConcurrencyLimit("a1"); got != 2 {
		close(release)
		<-done
		t.Fatalf("limit with 1 active = %d, want 2", got)
	}
	close(release)
	<-done
}

func TestVerificationInvalidateResolvesSymlinkWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	t.Parallel()
	base := t.TempDir()
	realWS := filepath.Join(base, "real_ws")
	if err := os.MkdirAll(realWS, 0o755); err != nil {
		t.Fatal(err)
	}
	linkWS := filepath.Join(base, "link_ws")
	if err := os.Symlink(realWS, linkWS); err != nil {
		t.Fatal(err)
	}
	reportReal := filepath.Join(realWS, "report.md")
	if err := os.WriteFile(reportReal, []byte("# summary"), 0o600); err != nil {
		t.Fatal(err)
	}

	in := agent.Input{
		AcceptanceCriteria: []string{"test:go test ./..."},
		Deliverables:       []string{"file:report.md"},
	}
	encode := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Passing test followed by writing declared non-code deliverable using the
	// resolved real path while workspace is the symlink path.
	events := []session.Event{
		{Seq: 1, Type: session.TypeToolCall, Data: encode(session.ToolCallData{
			Call: llm.ToolCall{ID: "t1", Name: "bash", Args: json.RawMessage(`{"command":"go test ./..."}`)},
		})},
		{Seq: 2, Type: session.TypeToolResult, Data: encode(session.ToolResultData{
			ToolResult: llm.ToolResult{CallID: "t1", Name: "bash", Content: "PASS"},
		})},
		{Seq: 3, Type: session.TypeToolCall, Data: encode(session.ToolCallData{
			Call: llm.ToolCall{ID: "w1", Name: "write_file", Args: encode(map[string]any{"path": reportReal})},
		})},
		{Seq: 4, Type: session.TypeToolResult, Data: encode(session.ToolResultData{
			Category:   tools.CategoryWrite,
			ToolResult: llm.ToolResult{CallID: "w1", Name: "write_file", Content: "ok"},
		})},
	}
	v := checkEvidence(in, "done", events, linkWS, nil)
	if !v.Passed {
		t.Fatalf("writing declared non-code deliverable via real symlink path must not invalidate test: %+v", v)
	}
}
