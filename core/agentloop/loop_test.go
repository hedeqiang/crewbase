package agentloop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type env struct {
	h      *kernel.Host
	agents *agent.Registry
	llms   *llm.Registry
	inbox  *approval.Inbox
	root   string
}

func newEnv(t *testing.T, root string) *env { return configuredEnv(t, root, nil) }
func configuredEnv(t *testing.T, root string, cfg map[string]any) *env {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	load := func(s kernel.Spec, cfg map[string]any) {
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	load(session.Plugin, map[string]any{"dir": root + "/sessions"})
	load(prompt.Plugin, nil)
	load(tools.Plugin, nil)
	load(approval.Plugin, nil)
	load(approval.DesktopPlugin, nil)
	load(llm.Plugin, nil)
	load(mock.Plugin, map[string]any{"ids": []string{"claude-code", "codex"}})
	load(router.Plugin, nil)
	load(agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default", "codex/default"}})
	load(agentloop.Plugin, cfg)
	for _, p := range h.Plugins() {
		if p.State != kernel.StateActive {
			t.Fatalf("plugin not active: %+v", p)
		}
	}
	r := h.Root()
	return &env{h: h, root: root,
		agents: kernel.Use[*agent.Registry](r, agent.ServiceKey),
		llms:   kernel.Use[*llm.Registry](r, llm.ServiceKey),
		inbox:  kernel.Use[*approval.Inbox](r, approval.InboxKey),
	}
}

func lastAssistant(t *testing.T, ss *session.Session) (session.AssistantMessage, string) {
	t.Helper()
	e, ok := ss.Last(session.TypeAssistantMessage)
	if !ok {
		t.Fatal("no assistant message")
	}
	var m session.AssistantMessage
	e.Decode(&m)
	return m, m.Message.Text()
}

func send(t *testing.T, a *agent.Agent, text string) {
	t.Helper()
	if _, err := a.Enqueue(agent.Input{Text: text}); err != nil {
		t.Fatal(err)
	}
}

// Phase 1 exit criteria (with mock models): quota exhaustion switches to
// the next model and continues; a push action is suspended for approval and
// resumes after approval; the session can be rebuilt from the log.
func TestPhase1ExitCriteria(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)

	// a push-category tool, plus a rule asking for push
	e.h.Load(kernel.Spec{Name: "push-tool", Inject: []string{"tools"}, Apply: func(c *kernel.Context) error {
		kernel.Use[*tools.Registry](c, "tools").Register(c, &tools.Tool{
			Name: "git_push", Category: tools.CategoryPush,
			Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("pushed main"), nil },
		})
		tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
			if d.Category == tools.CategoryPush {
				d.RequireApproval("code push asks by default")
			}
			return next(ctx, d)
		})
		return nil
	}}, kernel.LoadOptions{})

	a, err := e.agents.Create(agent.Spec{Name: "Kai", Role: "engineer"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()

	send(t, a, "hello")
	if !agentloop.WaitIdle(a, 2*time.Second) {
		t.Fatal("not idle")
	}
	if m, txt := lastAssistant(t, ss); m.Model.Provider != "claude-code" || txt != "default: hello" {
		t.Fatalf("got %s %q", m.Model, txt)
	}

	// Claude Code quota exhausted → switch to Codex, keep going.
	cc, _ := e.llms.Get("claude-code")
	cc.(*mock.Adapter).SetExhausted(true)
	start := time.Now()
	send(t, a, "continue")
	agentloop.WaitIdle(a, 2*time.Second)
	if time.Since(start) > 5*time.Second {
		t.Fatal("switch must complete within 5s")
	}
	m, txt := lastAssistant(t, ss)
	if m.Model.Provider != "codex" || txt != "default: continue" {
		t.Fatalf("got %s %q", m.Model, txt)
	}
	sw, ok := ss.Last(session.TypeModelSwitched)
	if !ok {
		t.Fatal("no model/switched event")
	}
	var swd session.ModelSwitchData
	sw.Decode(&swd)
	if swd.From.Provider != "claude-code" || swd.To.Provider != "codex" || swd.Reason != "quota_exhausted" {
		t.Fatalf("%+v", swd)
	}

	// Codex's request is reconstructible from the log: it contains the
	// earlier exchange answered by Claude Code.
	cx, _ := e.llms.Get("codex")
	reqs := cx.(*mock.Adapter).Requests()
	got := reqs[len(reqs)-1].Messages
	want := session.DeriveMessages(ss.Events(), a.ID(), e.agents.Names())
	// the log now also holds the final assistant message
	if len(got) != len(want)-1 {
		t.Fatalf("request not rebuilt from log: %d vs %d", len(got), len(want))
	}
	bg, _ := json.Marshal(got)
	bw, _ := json.Marshal(want[:len(want)-1])
	if string(bg) != string(bw) {
		t.Fatalf("mismatch\n%s\n%s", bg, bw)
	}

	// git push → approval → resume from the breakpoint
	send(t, a, `/tool git_push {"branch":"main"}`)
	deadline := time.Now().Add(2 * time.Second)
	for len(e.inbox.Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	p := e.inbox.Pending()
	if len(p) != 1 || p[0].Category != tools.CategoryPush || p[0].Agent != a.ID() {
		t.Fatalf("pending %+v", p)
	}
	if st, _ := a.Status(); st != agent.StatusRunning {
		t.Fatalf("status %s", st)
	}
	if got := a.StatusSession(); got != ss.ID() {
		t.Fatalf("running in %q, want %q", got, ss.ID())
	}
	e.inbox.Decide(p[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	agentloop.WaitIdle(a, 2*time.Second)
	if _, txt := lastAssistant(t, ss); txt != "Tool git_push returned: pushed main" {
		t.Fatalf("%q", txt)
	}

	// Restart from disk: agent, session and messages come back.
	e.h.Close()
	e2 := newEnv(t, root)
	a2, ok := e2.agents.Get(a.ID())
	if !ok {
		t.Fatal("agent not restored")
	}
	ss2, _ := a2.Session()
	if len(ss2.Events()) != len(ss.Events()) {
		t.Fatalf("events %d vs %d", len(ss2.Events()), len(ss.Events()))
	}
	if !strings.Contains(a2.Instructions(), "engineer") {
		t.Fatal("instructions file")
	}
}

func TestRetryAfterDoesNotBlockNextInput(t *testing.T) {
	e := newEnv(t, t.TempDir())
	a, err := e.agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "claude-code", Model: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := e.llms.Get("claude-code")
	var calls atomic.Int32
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		if calls.Add(1) == 1 {
			return llm.Response{}, &llm.Error{Kind: llm.ErrRateLimited, RetryAfter: time.Hour, Message: "rate limited"}
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: "end"}, nil
	}
	send(t, a, "first")
	if !agentloop.WaitIdle(a, 2*time.Second) || calls.Load() != 1 {
		t.Fatalf("long Retry-After should end this attempt, got %d calls", calls.Load())
	}
	send(t, a, "try again")
	if !agentloop.WaitIdle(a, 2*time.Second) || calls.Load() != 2 {
		t.Fatalf("new input did not reach the model, got %d calls", calls.Load())
	}
	ss, _ := a.Session()
	if _, text := lastAssistant(t, ss); text != "ok" {
		t.Fatalf("retry returned %q", text)
	}
}

func TestQueuePauseResumeStopAndNoModel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	a, _ := e.agents.Create(agent.Spec{Name: "Otto"})
	ss, _ := a.Session()
	a.Pause()
	send(t, a, "one")
	send(t, a, "two")
	jump, _ := a.Enqueue(agent.Input{Text: "urgent", Front: true})
	if q := a.Queue(); len(q) != 3 || q[0].ID != jump.ID {
		t.Fatalf("queue %+v", q)
	}
	a.Cancel(a.Queue()[2].ID) // cancel "two"
	a.Resume()
	agentloop.WaitIdle(a, 2*time.Second)
	var texts []string
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeUserMessage {
			var m session.UserMessage
			ev.Decode(&m)
			texts = append(texts, m.Text)
		}
	}
	if strings.Join(texts, ",") != "urgent,one" {
		t.Fatalf("order %v", texts)
	}

	// all models exhausted → failed turn with a clear error
	for _, id := range []string{"claude-code", "codex"} {
		ad, _ := e.llms.Get(id)
		ad.(*mock.Adapter).SetExhausted(true)
	}
	send(t, a, "x")
	agentloop.WaitIdle(a, 2*time.Second)
	if st, detail := a.Status(); st != agent.StatusFailed || !strings.Contains(detail, "no available model") {
		t.Fatalf("%s %s", st, detail)
	}
	rt := kernel.Use[*router.Router](e.h.Root(), agentloop.RouterKey)
	if got := rt.Switches(); got != 1 {
		t.Fatalf("expected one switch before both models failed, got %d", got)
	}
	ad, _ := e.llms.Get("claude-code")
	ad.(*mock.Adapter).SetExhausted(false)
	send(t, a, "recovered")
	if !agentloop.WaitIdle(a, 2*time.Second) {
		t.Fatal("retry did not finish")
	}
	if m, text := lastAssistant(t, ss); m.Model.Provider != "claude-code" || text != "default: recovered" {
		t.Fatalf("retry used %s: %q", m.Model.Provider, text)
	}
}

func TestQueueRestoredAfterRestart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	a, _ := e.agents.Create(agent.Spec{Name: "Iris"})
	a.Pause()
	send(t, a, "later")
	e.h.Close()
	e2 := newEnv(t, root)
	a2, _ := e2.agents.Get(a.ID())
	if q := a2.Queue(); len(q) != 1 || q[0].Text != "later" || !a2.Paused() {
		t.Fatalf("queue not restored: %+v paused=%v", q, a2.Paused())
	}
}

func TestEphemeralAgentNotPersisted(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	a, err := e.agents.Create(agent.Spec{Name: "Lead-sub-1", Ephemeral: true, Parent: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	ws := a.Workspace()
	send(t, a, "hi")
	agentloop.WaitIdle(a, 2*time.Second)
	e.h.Close() // crash-like: never deleted
	e2 := newEnv(t, root)
	if _, ok := e2.agents.Get(a.ID()); ok {
		t.Fatal("ephemeral agent restored")
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatal("leftover ephemeral workspace not swept")
	}
	b, _ := e2.agents.Create(agent.Spec{Name: "Tmp", Ephemeral: true})
	ws = b.Workspace()
	e2.agents.Delete(b.ID())
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatal("ephemeral workspace kept after delete")
	}
}

// A blank chat works like an agent (tools run) but its system prompt
// carries no persona, instructions, memory or plugin fragments.
func TestBlankChat(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ran := false
	tr := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	tr.Register(e.h.Root(), &tools.Tool{Name: "touch", Description: "x", Execute: func(context.Context, tools.Call) (tools.Result, error) {
		ran = true
		return tools.Result{Content: "done"}, nil
	}})
	pa := kernel.Use[*prompt.Assembler](e.h.Root(), prompt.ServiceKey)
	pa.Register(e.h.Root(), prompt.Static("plugin-style", 50, "ALWAYS ANSWER IN PIRATE"))
	c, err := e.agents.Create(agent.Spec{Kind: agent.KindChat})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.ID(), "chat") || c.Spec().Name != "新对话" || c.Mode() != agent.ModeSandbox {
		t.Fatalf("chat spec %+v", c.Spec())
	}
	if _, err := os.Stat(c.Workspace() + "/INSTRUCTIONS.md"); err == nil {
		t.Fatal("a chat must not get instructions")
	}
	c2, _ := e.agents.Create(agent.Spec{Kind: agent.KindChat})
	if c2.ID() == c.ID() {
		t.Fatal("chat ids must be unique")
	}
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	send(t, c, "hello there")
	agentloop.WaitIdle(c, 2*time.Second)
	reqs := m.Requests()
	if len(reqs) == 0 {
		t.Fatal("no request")
	}
	r := reqs[0]
	// a blank chat is a plain conversation with the model
	if r.System != "" || len(r.Tools) != 0 || len(r.NativeTools) != 0 {
		t.Fatalf("chat request carries system %q / %d tools", r.System, len(r.Tools))
	}
	_ = ran
	if n := c.Spec().Name; n != "hello there" {
		t.Fatalf("chat not named after its first message: %q", n)
	}
	// an agent gets the full prompt
	a, _ := e.agents.Create(agent.Spec{Name: "Otto"})
	if !strings.Contains(agentloop.System(pa, a), "PIRATE") {
		t.Fatal("agents keep plugin fragments")
	}
	if _, err := e.agents.Create(agent.Spec{Name: "x", Kind: "robot"}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func userTexts(ss *session.Session) []string {
	var out []string
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeUserMessage {
			var m session.UserMessage
			ev.Decode(&m)
			out = append(out, m.Text)
		}
	}
	return out
}

func count(ss *session.Session, typ string) int {
	n := 0
	for _, ev := range ss.Events() {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

// Messages sent in a row become one turn with one reply; tagged inputs
// (IM, workflows, routines, subagents) and other conversations never join.
func TestMessagesInARowJoinOneTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	a, _ := e.agents.Create(agent.Spec{Name: "Ivy"})
	ss, _ := a.Session()
	a.Pause()
	send(t, a, "fix the login bug")
	send(t, a, "it's in auth.go")
	send(t, a, "and add a test")
	tagged, _ := a.Enqueue(agent.Input{Text: "from slack", Tag: "workflow:x"})
	a.Resume()
	agentloop.WaitIdle(a, 3*time.Second)
	if got := count(ss, session.TypeTurnStart); got != 2 {
		t.Fatalf("turns = %d, want 2 (three joined + the tagged one)", got)
	}
	reqs := m.Requests()
	first := reqs[0].Messages[len(reqs[0].Messages)-1].Text()
	for _, want := range []string{"fix the login bug", "it's in auth.go", "and add a test"} {
		if !strings.Contains(first, want) {
			t.Fatalf("first request misses %q: %q", want, first)
		}
	}
	if strings.Contains(first, "from slack") {
		t.Fatal("a tagged input joined")
	}
	if got := strings.Join(userTexts(ss), "|"); got != "fix the login bug|it's in auth.go|and add a test|from slack" {
		t.Fatalf("log order %q", got)
	}
	_ = tagged
}

// A message sent while the agent works is seen at its next step, in the
// same turn.
func TestMessageMidTurnIsSeenNextStep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	a, _ := e.agents.Create(agent.Spec{Name: "Max"})
	ss, _ := a.Session()
	var calls int
	m.Script = func(req llm.Request) (llm.Response, error) {
		calls++
		last := req.Messages[len(req.Messages)-1].Text()
		switch calls {
		case 1: // first step: start work and, meanwhile, the person writes again
			send(t, a, "actually, use port 8080")
			return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "t1", Name: "noop", Args: json.RawMessage(`{}`)}}}}, StopReason: "tool_use"}, nil
		default:
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok: "+last), StopReason: "end"}, nil
		}
	}
	send(t, a, "start the server")
	agentloop.WaitIdle(a, 3*time.Second)
	if got := count(ss, session.TypeTurnStart); got != 1 {
		t.Fatalf("turns = %d, want 1", got)
	}
	_, text := lastAssistant(t, ss)
	if !strings.Contains(text, "use port 8080") {
		t.Fatalf("mid-turn message not seen at the next step: %q", text)
	}
}

// A model repeating the same call is nudged once, then stopped, instead of
// running to the step limit.
func TestStuckLoopIsNudgedThenStopped(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	a, _ := e.agents.Create(agent.Spec{Name: "Loopy"})
	ss, _ := a.Session()
	calls := 0
	nudgeSeen := false
	m.Script = func(req llm.Request) (llm.Response, error) {
		calls++
		for _, msg := range req.Messages {
			if strings.Contains(msg.Text(), "[watchdog]") {
				nudgeSeen = true
			}
		}
		return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
			{Type: "tool_call", ToolCall: &llm.ToolCall{ID: fmt.Sprintf("t%d", calls), Name: "missing_tool", Args: json.RawMessage(`{"x":1}`)}}}}}, nil
	}
	send(t, a, "do it")
	agentloop.WaitIdle(a, 5*time.Second)
	if !nudgeSeen {
		t.Fatal("the model was never told it was repeating itself")
	}
	if calls > 6 {
		t.Fatalf("ran %d steps; should stop after 5 identical calls", calls)
	}
	st, detail := a.Status()
	if st != agent.StatusFailed || !strings.Contains(detail, "原地打转") {
		t.Fatalf("status %s %q", st, detail)
	}
	_ = ss
}

// A turn cut off by a shutdown is picked up again after the restart, once,
// without repeating the person's message; a turn a person stopped is not.
func TestInterruptedTurnResumesAfterRestart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	m.SetDelay(10 * time.Second) // still working when the host shuts down
	a, _ := e.agents.Create(agent.Spec{Name: "Rex"})
	ss, _ := a.Session()
	send(t, a, "migrate the database")
	deadline := time.Now().Add(3 * time.Second)
	for len(m.Requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	e.h.Close()

	// The resumed turn starts while the host loads, before a test could
	// script the model; what the model was sent is what matters.
	e2 := newEnv(t, root)
	ad2, _ := e2.llms.Get("claude-code")
	m2 := ad2.(*mock.Adapter)
	a2, _ := e2.agents.Get(a.ID())
	deadline = time.Now().Add(3 * time.Second)
	for len(m2.Requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	agentloop.WaitIdle(a2, 3*time.Second)
	sawNote := false
	for _, req := range m2.Requests() {
		for _, msg := range req.Messages {
			sawNote = sawNote || strings.Contains(msg.Text(), "Crewbase restarted")
		}
	}
	ss2, _ := e2.agents.Sessions().Get(ss.ID())
	if _, text := lastAssistant(t, ss2); text == "" || !sawNote {
		t.Fatalf("not resumed: %q note=%v", text, sawNote)
	}
	if got := strings.Join(userTexts(ss2), "|"); got != "migrate the database" {
		t.Fatalf("the message was repeated: %q", got)
	}
	e2.h.Close()

	// a third start does not run it again
	e3 := newEnv(t, root)
	a3, _ := e3.agents.Get(a.ID())
	if q := a3.Queue(); len(q) != 0 {
		t.Fatalf("resumed twice: %+v", q)
	}
}

func TestStoppedTurnIsNotResumed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	m.SetDelay(3 * time.Second)
	started := make(chan struct{}, 1)
	agentloop.Request.Use(e.h.Root(), func(ctx context.Context, x agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		return next(ctx, x)
	})
	a, _ := e.agents.Create(agent.Spec{Name: "Sid"})
	send(t, a, "long task")
	<-started
	deadline := time.Now().Add(3 * time.Second)
	for len(m.Requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	a.Stop()
	agentloop.WaitIdle(a, 5*time.Second)
	e.h.Close()
	e2 := newEnv(t, root)
	a2, _ := e2.agents.Get(a.ID())
	if q := a2.Queue(); len(q) != 0 {
		t.Fatalf("a stopped turn was resumed: %+v", q)
	}
}

// Writing to an agent that waits for approval declines the request, and
// the message is what the agent reads next, in the same turn.
func TestReplyInsteadOfApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	ran := false
	reg.Register(e.h.Root(), &tools.Tool{Name: "deploy", Category: tools.CategoryPublish, Description: "deploy",
		Execute: func(context.Context, tools.Call) (tools.Result, error) {
			ran = true
			return tools.Text("deployed"), nil
		}})
	tools.PreExecute.Use(e.h.Root(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call.Name == "deploy" {
			d.RequireApproval("deploys need approval")
		}
		return next(ctx, d)
	})
	a, _ := e.agents.Create(agent.Spec{Name: "Dee"})
	ss, _ := a.Session()
	step := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "d1", Name: "deploy", Args: json.RawMessage(`{}`)}}}}}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "ok: "+req.Messages[len(req.Messages)-1].Text())}, nil
	}
	send(t, a, "deploy to prod")
	deadline := time.Now().Add(3 * time.Second)
	for len(e.inbox.Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(e.inbox.Pending()) != 1 {
		t.Fatal("no approval asked")
	}
	send(t, a, "wait, deploy to staging first")
	agentloop.WaitIdle(a, 3*time.Second)
	if ran {
		t.Fatal("the declined deploy ran")
	}
	if len(e.inbox.Pending()) != 0 {
		t.Fatal("approval still pending")
	}
	if got := count(ss, session.TypeTurnStart); got != 1 {
		t.Fatalf("turns = %d, want 1", got)
	}
	if _, text := lastAssistant(t, ss); !strings.Contains(text, "staging first") {
		t.Fatalf("reply not read next: %q", text)
	}
}

// A turn waiting for an approval does not hold the agent up: a background
// result arriving parks it (the request stays open), the agent moves on,
// and once the person approves, the same call runs without asking again.
func TestParkedApproval(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	var mu sync.Mutex
	var ran []string
	got := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ran...)
	}
	reg.Register(e.h.Root(), &tools.Tool{Name: "deploy", Category: tools.CategoryPublish, Description: "deploy",
		Execute: func(_ context.Context, c tools.Call) (tools.Result, error) {
			mu.Lock()
			ran = append(ran, string(c.Args))
			mu.Unlock()
			return tools.Text("deployed"), nil
		}})
	tools.PreExecute.Use(e.h.Root(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call.Name == "deploy" {
			d.RequireApproval("deploys need approval")
		}
		return next(ctx, d)
	})
	a, _ := e.agents.Create(agent.Spec{Name: "Dee"})
	ss, _ := a.Session()
	calls := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		last := req.Messages[len(req.Messages)-1]
		text := last.Text()
		if last.Role != llm.RoleTool && (strings.Contains(text, "deploy to prod") || strings.Contains(text, "[Approved]")) {
			calls++
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{Type: "tool_call", ToolCall: &llm.ToolCall{ID: fmt.Sprintf("d%d", calls), Name: "deploy", Args: json.RawMessage(`{"env":"prod"}`)}}}}}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "noted")}, nil
	}
	waitPending := func(n int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for len(e.inbox.Pending()) != n && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := len(e.inbox.Pending()); got != n {
			t.Fatalf("pending approvals = %d, want %d", got, n)
		}
	}

	send(t, a, "deploy to prod")
	waitPending(1)
	// a background result is not the person answering: it parks the call
	if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Tag: "job:build", Text: "build finished"}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("agent still held up by the approval")
	}
	waitPending(1) // the request is still open
	if len(got()) != 0 {
		t.Fatal("ran before approval")
	}
	if r := lastToolResult(t, ss); r.Content != tools.ParkedResult {
		t.Fatalf("parked call result: %q", r.Content)
	}
	if _, err := os.Stat(root + "/parked.json"); err != nil {
		t.Fatal("parked call not recorded")
	}

	// an unrelated chat in the same conversation, with a follow-up sent
	// while that turn runs, does not answer the parked request
	m.SetDelay(300 * time.Millisecond)
	send(t, a, "what's the weather?")
	deadline0 := time.Now().Add(3 * time.Second)
	for st, _ := a.Status(); st != agent.StatusRunning && time.Now().Before(deadline0); st, _ = a.Status() {
		time.Sleep(5 * time.Millisecond)
	}
	send(t, a, "and tomorrow?")
	agentloop.WaitIdle(a, 5*time.Second)
	m.SetDelay(0)
	waitPending(1)

	e.inbox.Decide(e.inbox.Pending()[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	deadline := time.Now().Add(3 * time.Second)
	for len(got()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	agentloop.WaitIdle(a, 3*time.Second)
	if r := got(); len(r) != 1 || r[0] != `{"env":"prod"}` {
		t.Fatalf("approved call ran %v", r)
	}
	if len(e.inbox.Pending()) != 0 {
		t.Fatal("asked again after approval")
	}
	if _, err := os.Stat(root + "/parked.json"); !os.IsNotExist(err) {
		t.Fatal("parked record not cleared")
	}
	// the grant was used up: the same call asks again
	send(t, a, "deploy to prod")
	waitPending(1)
}

// A parked approval lost in a restart: the agent is told to ask again.
func TestParkedApprovalLostInRestart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	e := newEnv(t, root)
	a, _ := e.agents.Create(agent.Spec{Name: "Dee"})
	ss, _ := a.Session()
	id, sid := a.ID(), ss.ID()
	e.h.Close()
	if err := os.WriteFile(root+"/parked.json", []byte(`[{"agent":"`+id+`","session":"`+sid+`","callId":"d1","tool":"deploy"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	e2 := newEnv(t, root)
	a2, _ := e2.agents.Get(id)
	agentloop.WaitIdle(a2, 3*time.Second)
	ss2, _ := a2.Session()
	found := false
	for _, ev := range ss2.Events() {
		if ev.Type == session.TypeUserMessage && strings.Contains(string(ev.Data), "lost in the restart") {
			found = true
		}
	}
	if !found {
		t.Fatal("agent not told the approval was lost")
	}
	if _, err := os.Stat(root + "/parked.json"); !os.IsNotExist(err) {
		t.Fatal("record not cleared")
	}
}

func lastToolResult(t *testing.T, ss *session.Session) llm.ToolResult {
	t.Helper()
	e, ok := ss.Last(session.TypeToolResult)
	if !ok {
		t.Fatal("no tool result")
	}
	var r llm.ToolResult
	e.Decode(&r)
	return r
}

func TestTurnPanicRecoveryKeepsDriverAlive(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	calls := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			panic("adapter exploded")
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "recovered ok")}, nil
	}
	var ends []agentloop.TurnEndEvent
	var mu sync.Mutex
	agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) {
		mu.Lock()
		ends = append(ends, ev)
		mu.Unlock()
	})

	a, err := e.agents.Create(agent.Spec{Name: "Panicky"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	send(t, a, "first")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("driver did not recover to idle/failed after panic")
	}
	if st, detail := a.Status(); st != agent.StatusFailed || !strings.Contains(detail, "adapter exploded") {
		t.Fatalf("after panic: status=%s detail=%q", st, detail)
	}
	// Driver must still process subsequent inputs.
	send(t, a, "second")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("driver stopped processing inputs after panic")
	}
	if _, txt := lastAssistant(t, ss); txt != "recovered ok" {
		t.Fatalf("expected recovered reply, got %q", txt)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ends) != 2 || ends[0].Status != "failed" || ends[1].Status != "completed" {
		t.Fatalf("turn ends = %+v", ends)
	}
}

func TestMaxStepsOffByOneAndFailureStatus(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	load := func(s kernel.Spec, cfg map[string]any) {
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	load(session.Plugin, map[string]any{"dir": root + "/sessions"})
	load(prompt.Plugin, nil)
	load(tools.Plugin, nil)
	load(approval.Plugin, nil)
	load(approval.DesktopPlugin, nil)
	load(llm.Plugin, nil)
	load(mock.Plugin, map[string]any{"ids": []string{"claude-code"}})
	load(router.Plugin, nil)
	load(agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default"}})
	load(agentloop.Plugin, map[string]any{"maxSteps": 2})

	tr := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	tr.Register(h.Root(), &tools.Tool{
		Name: "ping",
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			return tools.Text("pong " + call.String("n")), nil
		},
	})
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ad, _ := llms.Get("claude-code")
	m := ad.(*mock.Adapter)

	var ends []agentloop.TurnEndEvent
	var mu sync.Mutex
	agentloop.TurnEnded.Listen(h.Root(), func(ev agentloop.TurnEndEvent) {
		mu.Lock()
		ends = append(ends, ev)
		mu.Unlock()
	})

	a, err := agents.Create(agent.Spec{Name: "Stepper"})
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: finishes cleanly ON step 2 (== MaxSteps): must be completed with no error.
	step := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c1", Name: "ping", Args: json.RawMessage(`{"n":"1"}`)}}}}}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "done on step 2")}, nil
	}
	send(t, a, "finish in 2")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}

	// Case 2: still emitting tool calls on step 2 (== MaxSteps): must be failed.
	step2 := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step2++
		return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
			{Type: "tool_call", ToolCall: &llm.ToolCall{ID: fmt.Sprintf("x%d", step2), Name: "ping", Args: json.RawMessage(fmt.Sprintf(`{"n":"%d"}`, step2))}}}}}, nil
	}
	send(t, a, "loop forever")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(ends) != 2 {
		t.Fatalf("expected 2 turn ends, got %+v", ends)
	}
	if ends[0].Status != "completed" || ends[0].Error != "" || ends[0].Steps != 2 {
		t.Fatalf("clean completion on MaxSteps flagged wrongly: %+v", ends[0])
	}
	if ends[1].Status != "failed" || !strings.Contains(ends[1].Error, "stopped after 2 steps") {
		t.Fatalf("exhausted MaxSteps should fail: %+v", ends[1])
	}
}

func TestQueuedInputInSameSessionDoesNotParkApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	reg.Register(e.h.Root(), &tools.Tool{Name: "deploy", Category: tools.CategoryPublish,
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("deployed"), nil }})
	tools.PreExecute.Use(e.h.Root(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call.Name == "deploy" {
			d.RequireApproval("needs approval")
		}
		return next(ctx, d)
	})
	a, _ := e.agents.Create(agent.Spec{Name: "QueueApproval"})
	ss, _ := a.Session()
	calls := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "q1", Name: "deploy", Args: json.RawMessage(`{}`)}}}}}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "ok")}, nil
	}
	send(t, a, "deploy")
	deadline := time.Now().Add(3 * time.Second)
	for len(e.inbox.Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(e.inbox.Pending()) != 1 {
		t.Fatal("no approval asked")
	}
	// Choosing Queue=true in the same session must NOT park the active approval.
	if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: "afterwards", Queue: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if !reg.Waiting(a.ID()) {
		t.Fatal("Queue=true in same session parked the active approval")
	}
	e.inbox.Decide(e.inbox.Pending()[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle after approval")
	}
}

func TestParallelReadOnlyToolExecution(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)

	var (
		readActive  atomic.Int32
		readPeak    atomic.Int32
		writeActive atomic.Int32
		writePeak   atomic.Int32
		mu          sync.Mutex
		order       []string
	)
	recordPeak := func(cur, peak *atomic.Int32) {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
	}

	// Release the batch only when all four calls have started. No wall-clock
	// performance assumption about the machine running the race detector.
	allReading := make(chan struct{})
	var started atomic.Int32
	reg.Register(e.h.Root(), &tools.Tool{
		Name:     "slow_read",
		Category: tools.CategoryRead,
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			recordPeak(&readActive, &readPeak)
			defer readActive.Add(-1)
			if started.Add(1) == 4 {
				close(allReading)
			}
			select {
			case <-allReading:
			case <-time.After(2 * time.Second):
				t.Error("read calls did not overlap")
			}
			return tools.Text("read:" + call.String("id")), nil
		},
	})
	reg.Register(e.h.Root(), &tools.Tool{
		Name:     "slow_write",
		Category: tools.CategoryWrite,
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			recordPeak(&writeActive, &writePeak)
			defer writeActive.Add(-1)
			if readActive.Load() != 0 {
				t.Errorf("write tool overlapped with active read tool")
			}
			mu.Lock()
			order = append(order, call.String("id"))
			mu.Unlock()
			time.Sleep(35 * time.Millisecond)
			return tools.Text("write:" + call.String("id")), nil
		},
	})

	a, err := e.agents.Create(agent.Spec{Name: "Par"})
	if err != nil {
		t.Fatal(err)
	}

	// Part 1: all four CategoryRead calls can overlap.
	var step int
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{
					Role: llm.RoleAssistant,
					Parts: []llm.Part{
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "r1", Name: "slow_read", Args: json.RawMessage(`{"id":"1"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "r2", Name: "slow_read", Args: json.RawMessage(`{"id":"2"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "r3", Name: "slow_read", Args: json.RawMessage(`{"id":"3"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "r4", Name: "slow_read", Args: json.RawMessage(`{"id":"4"}`)}},
					},
				},
			}, nil
		}
		// Verify deterministic tool result ordering in the next request.
		var gotIDs []string
		for _, msg := range req.Messages {
			for _, p := range msg.Parts {
				if p.ToolResult != nil {
					gotIDs = append(gotIDs, p.ToolResult.CallID)
				}
			}
		}
		if strings.Join(gotIDs, ",") != "r1,r2,r3,r4" {
			t.Errorf("tool result order = %v, want [r1 r2 r3 r4]", gotIDs)
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "reads done")}, nil
	}
	send(t, a, "read 4")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle after parallel reads")
	}
	if readPeak.Load() != 4 {
		t.Fatalf("read peak concurrency = %d, want 4", readPeak.Load())
	}

	// Part 2: CategoryWrite tools must execute strictly serially in exact order.
	step = 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{
					Role: llm.RoleAssistant,
					Parts: []llm.Part{
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "w1", Name: "slow_write", Args: json.RawMessage(`{"id":"w1"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "w2", Name: "slow_write", Args: json.RawMessage(`{"id":"w2"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "w3", Name: "slow_write", Args: json.RawMessage(`{"id":"w3"}`)}},
					},
				},
			}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "writes done")}, nil
	}
	send(t, a, "write 3")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle after serial writes")
	}
	if writePeak.Load() != 1 {
		t.Fatalf("write peak concurrency = %d, want 1", writePeak.Load())
	}
	mu.Lock()
	gotOrder := strings.Join(order, ",")
	mu.Unlock()
	if gotOrder != "w1,w2,w3" {
		t.Fatalf("write order = %q, want w1,w2,w3", gotOrder)
	}
}

func TestWaitIdleIncludesTurnEndListeners(t *testing.T) {
	e := newEnv(t, t.TempDir())
	a, err := e.agents.Create(agent.Spec{Name: "Listener"})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) {
		if ev.Agent == a.ID() {
			close(entered)
			<-release
		}
	})
	send(t, a, "hello")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing turn end")
	}
	if agentloop.WaitIdle(a, 50*time.Millisecond) {
		t.Fatal("idle before listener completed")
	}
	unblock()
	if !agentloop.WaitIdle(a, time.Second) {
		t.Fatal("still busy after listener completed")
	}
}

func TestOutputLimitWithoutAnswerFailsTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{StopReason: "max_tokens", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "thinking", Text: "internal"}, {Type: "text", Text: "  "}}}}, nil
	}
	a, err := e.agents.Create(agent.Spec{Name: "Kai"})
	if err != nil {
		t.Fatal(err)
	}
	var end agentloop.TurnEndEvent
	agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) { end = ev })
	send(t, a, "summarize")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("timeout")
	}
	if end.Status != "incomplete" || !strings.Contains(end.Error, "输出上限") || end.Steps != 1 || strings.TrimSpace(end.Text) != "" {
		t.Fatalf("unexpected turn end %+v", end)
	}
	ss, _ := a.Session()
	last, _ := lastAssistant(t, ss)
	if last.Stop != "max_tokens" || last.Usage.InputTokens == 0 {
		t.Fatal("missing stop reason or usage")
	}
}

func TestTurnOutcomesAndLateJoin(t *testing.T) {
	for _, tc := range []string{"truncated", "empty", "refusal", "lateJoin"} {
		t.Run(tc, func(t *testing.T) {
			e := configuredEnv(t, t.TempDir(), map[string]any{"maxSteps": 1})
			a, err := e.agents.Create(agent.Spec{Name: "Probe"})
			if err != nil {
				t.Fatal(err)
			}
			ss, _ := a.Session()
			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			m.Script = func(req llm.Request) (llm.Response, error) {
				stop, text := "end", ""
				switch tc {
				case "truncated":
					stop, text = "max_tokens", "partial"
				case "refusal":
					stop, text = llm.StopRefusal, "declined"
				case "lateJoin":
					if len(m.Requests()) == 1 {
						if _, err := a.Enqueue(agent.Input{Text: "followup"}); err != nil {
							return llm.Response{}, err
						}
					}
					text = "hello"
				}
				return llm.Response{StopReason: stop, Message: llm.TextMessage(llm.RoleAssistant, text)}, nil
			}
			send(t, a, "first")
			if !agentloop.WaitIdle(a, 3*time.Second) {
				t.Fatal("busy")
			}
			end, ok := ss.Last(session.TypeTurnEnd)
			var te agentloop.TurnEnd
			if !ok || end.Decode(&te) != nil {
				t.Fatal("missing end")
			}
			if (tc == "lateJoin" && len(m.Requests()) != 2) || (tc != "lateJoin" && te.Status == "completed") {
				t.Errorf("requests=%d pending=%d status=%s error=%q", len(m.Requests()), len(a.Queue()), te.Status, te.Error)
			}
		})
	}
}

func TestRevocationDuringToolBatch(t *testing.T) {
	e := newEnv(t, t.TempDir())
	a, err := e.agents.Create(agent.Spec{Name: "Worker"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(s *agent.Spec) { s.Mode = agent.ModeHost }); err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	c := e.h.Root()
	observed := make(chan string, 2)
	reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
	reg.Register(c, &tools.Tool{Name: "mode_probe", Category: tools.CategoryWrite, Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
		observed <- call.Mode
		return tools.Text("done"), a.Update(func(s *agent.Spec) { s.Mode = agent.ModeSandbox })
	}})
	adapter, _ := e.llms.Get("claude-code")
	var calls atomic.Int32
	adapter.(*mock.Adapter).Script = func(req llm.Request) (llm.Response, error) {
		if calls.Add(1) > 1 {
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
		}
		msg := llm.Message{Role: llm.RoleAssistant}
		for _, id := range []string{"first", "second"} {
			msg.Parts = append(msg.Parts, llm.Part{Type: "tool_call", ToolCall: &llm.ToolCall{ID: id, Name: "mode_probe", Args: json.RawMessage("{}")}})
		}
		return llm.Response{Message: msg, StopReason: "tool_use"}, nil
	}
	send(t, a, "check modes")
	if !agentloop.WaitIdle(a, 5*time.Second) || len(observed) != 2 {
		t.Fatal("expected two calls")
	}
	if first, second := <-observed, <-observed; first != agent.ModeHost || second != agent.ModeSandbox {
		t.Errorf("batch used %s then %s", first, second)
	}
	svc := kernel.Use[*approval.Service](c, approval.ServiceKey)
	approval.Asked.Listen(c, func(req approval.Request) {
		e.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected})
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	d := svc.Authorize(ctx, ss, approval.Request{Agent: a.ID(), CallID: "nested", Tool: "mode_probe", Category: tools.CategoryWrite}, agent.ModeHost)
	if d.By == approval.ByFullAccess || d.Outcome == approval.OutcomeAllowedOnce {
		t.Fatal("stale full-access decision", d)
	}
}

// A message whose / pick is still being resolved (a skill, an MCP prompt
// fetched over the network) when the host shuts down was not refused: like
// any turn cut off by a shutdown it is delivered after the restart, both as
// the turn's own message and as one that joined a turn.
func TestShutdownWhileResolvingInputKeepsIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		texts []string
	}{
		{"own", []string{"/deploy now"}},
		{"joined", []string{"hello", "/deploy now"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			e := newEnv(t, root)
			entered := make(chan struct{}, 1)
			agentloop.ResolveUse.Use(e.h.Root(), func(ctx context.Context, r *agentloop.UseRequest, _ kernel.Next[*agentloop.UseRequest, *agentloop.UseRequest]) (*agentloop.UseRequest, error) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return nil, ctx.Err()
			})
			a, _ := e.agents.Create(agent.Spec{Name: "Uma"})
			ss, _ := a.Session()
			a.Pause()
			for _, text := range tc.texts {
				send(t, a, text)
			}
			a.Resume()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("the pick was never resolved")
			}
			e.h.Close()

			e2 := newEnv(t, root)
			a2, _ := e2.agents.Get(a.ID())
			ss2, _ := e2.agents.Sessions().Get(ss.ID())
			want := strings.Join(tc.texts, "|")
			deadline := time.Now().Add(5 * time.Second)
			for strings.Join(userTexts(ss2), "|") != want && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			agentloop.WaitIdle(a2, 5*time.Second)
			if got := strings.Join(userTexts(ss2), "|"); got != want {
				t.Fatalf("delivered after the restart: %q, want %q", got, want)
			}
			if _, text := lastAssistant(t, ss2); text == "" {
				t.Fatal("no reply after the restart")
			}
		})
	}
}

// A person who stops a reply mid-stream keeps what was already on their
// screen: the streamed text is recorded as the (cut short) answer, and the
// next turn's model sees it. Tool calls of the cut reply are not kept.
func TestStoppedStreamKeepsThePartialAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	m.Script = func(req llm.Request) (llm.Response, error) {
		if strings.Contains(req.Messages[len(req.Messages)-1].Text(), "essay") {
			return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{Type: "text", Text: "Rivers are "},
				{Type: "text", Text: "old."},
				{Type: "text", Text: "NEVER STREAMED"},
			}}, StopReason: "end"}, nil
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: "end"}, nil
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Ria"})
	ss, _ := a.Session()
	// the person presses Stop when the third chunk is on its way
	llm.StreamChunk.Use(e.h.Root(), func(ctx context.Context, ch llm.Chunk, next kernel.Next[llm.Chunk, llm.Chunk]) (llm.Chunk, error) {
		if ch.Text == "NEVER STREAMED" {
			a.Stop()
			return ch, ctx.Err()
		}
		return next(ctx, ch)
	})
	send(t, a, "write an essay")
	agentloop.WaitIdle(a, 5*time.Second)
	end, _ := ss.Last(session.TypeTurnEnd)
	var te agentloop.TurnEnd
	_ = end.Decode(&te)
	if te.Status != "cancelled" {
		t.Fatalf("turn end = %+v", te)
	}
	msg, text := lastAssistant(t, ss)
	if text != "Rivers are old." || msg.Stop != "cancelled" {
		t.Fatalf("partial answer = %q stop=%q", text, msg.Stop)
	}
	send(t, a, "what did you say?")
	agentloop.WaitIdle(a, 5*time.Second)
	reqs := m.Requests()
	seen := false
	for _, x := range reqs[len(reqs)-1].Messages {
		seen = seen || x.Role == llm.RoleAssistant && x.Text() == "Rivers are old."
	}
	if !seen {
		t.Fatalf("the next turn does not see the partial answer: %+v", reqs[len(reqs)-1].Messages)
	}
}

type stubCompactor struct {
	mu      sync.Mutex
	reasons []string
	commit  func(reason string) bool
}

func (c *stubCompactor) Compact(ctx context.Context, a *agent.Agent, ss *session.Session, model llm.ModelRef, reason string) error {
	_, err := c.CompactWithResult(ctx, a, ss, model, reason)
	return err
}

func (c *stubCompactor) CompactWithResult(_ context.Context, a *agent.Agent, ss *session.Session, _ llm.ModelRef, reason string) (bool, error) {
	c.mu.Lock()
	c.reasons = append(c.reasons, reason)
	commit := c.commit(reason)
	c.mu.Unlock()
	if !commit {
		return false, nil
	}
	_, err := ss.Append(session.TypeCompaction, a.ID(), session.CompactionData{Summary: "compacted:" + reason, UptoSeq: ss.LastSeq()})
	return err == nil, err
}

func TestOverflowCompactionRunsAfterSkippedOrCommittedThresholdCompaction(t *testing.T) {
	t.Parallel()
	for _, thresholdCommits := range []bool{false, true} {
		t.Run(fmt.Sprintf("thresholdCommits=%v", thresholdCommits), func(t *testing.T) {
			// Tiny threshold so the very first step triggers threshold compaction.
			e := configuredEnv(t, t.TempDir(), map[string]any{"compactThreshold": 0.0001, "defaultWindow": 100})
			comp := &stubCompactor{commit: func(reason string) bool {
				return reason == "overflow" || thresholdCommits
			}}
			e.h.Root().MustProvide(agentloop.CompactionKey, comp)

			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			var attempts atomic.Int32
			m.Script = func(req llm.Request) (llm.Response, error) {
				if attempts.Add(1) == 1 {
					return llm.Response{}, &llm.Error{Kind: llm.ErrContextOverflow, Provider: "claude-code", Message: "context length exceeded"}
				}
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "recovered"), StopReason: "end"}, nil
			}

			a, err := e.agents.Create(agent.Spec{Name: "Compact"})
			if err != nil {
				t.Fatal(err)
			}
			end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: strings.Repeat("hello world ", 40)}, nil)
			if err != nil || end.Status != "completed" || end.Text != "recovered" {
				t.Fatalf("expected recovery after overflow compaction, got end=%+v err=%v", end, err)
			}
			if attempts.Load() != 2 {
				t.Fatalf("model attempts = %d, want 2", attempts.Load())
			}
			comp.mu.Lock()
			gotReasons := strings.Join(comp.reasons, ",")
			comp.mu.Unlock()
			if gotReasons != "threshold,overflow" {
				t.Fatalf("compaction reasons = %q, want threshold,overflow", gotReasons)
			}
		})
	}
}

func TestParallelDelegateExecutionAndConflictSerialization(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)

	var (
		active atomic.Int32
		peak   atomic.Int32
		mu     sync.Mutex
		order  []string
	)
	recordPeak := func() {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
	}

	var gate atomic.Pointer[chan struct{}]
	var started atomic.Int32
	reg.Register(e.h.Root(), &tools.Tool{
		Name:     "delegate",
		Category: tools.CategoryNone,
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			recordPeak()
			defer active.Add(-1)
			if ch := gate.Load(); ch != nil {
				if started.Add(1) == 2 {
					close(*ch)
				}
				select {
				case <-*ch:
				case <-time.After(2 * time.Second):
					t.Error("non-conflicting delegate calls did not run in parallel")
				}
			} else {
				time.Sleep(25 * time.Millisecond)
			}
			mu.Lock()
			order = append(order, call.String("task"))
			mu.Unlock()
			return tools.Text("done:" + call.String("task")), nil
		},
	})

	a, err := e.agents.Create(agent.Spec{Name: "Coordinator"})
	if err != nil {
		t.Fatal(err)
	}

	// Part 1: non-conflicting delegates (distinct task_id) execute concurrently.
	ch := make(chan struct{})
	gate.Store(&ch)
	step := 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{
					Role: llm.RoleAssistant,
					Parts: []llm.Part{
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "d1", Name: "delegate", Args: json.RawMessage(`{"task":"a","task_id":"1"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "d2", Name: "delegate", Args: json.RawMessage(`{"task":"b","task_id":"2"}`)}},
					},
				},
			}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "parallel ok")}, nil
	}
	send(t, a, "run parallel")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}
	if peak.Load() != 2 {
		t.Fatalf("non-conflicting delegate peak = %d, want 2", peak.Load())
	}

	// Part 2: conflicting delegates (same task_id, normalized "#7" vs "7") serialize.
	gate.Store(nil)
	peak.Store(0)
	mu.Lock()
	order = nil
	mu.Unlock()
	step = 0
	m.Script = func(req llm.Request) (llm.Response, error) {
		step++
		if step == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{
					Role: llm.RoleAssistant,
					Parts: []llm.Part{
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c1", Name: "delegate", Args: json.RawMessage(`{"task":"first","task_id":"#7"}`)}},
						{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c2", Name: "delegate", Args: json.RawMessage(`{"task":"second","task_id":"7"}`)}},
					},
				},
			}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "serial ok")}, nil
	}
	send(t, a, "run conflicting")
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}
	if peak.Load() != 1 {
		t.Fatalf("conflicting delegate peak = %d, want 1", peak.Load())
	}
	mu.Lock()
	gotOrder := strings.Join(order, ",")
	mu.Unlock()
	if gotOrder != "first,second" {
		t.Fatalf("conflicting delegate order = %q, want first,second", gotOrder)
	}
}

func TestParallelDelegateRespectsMaxConcurrentCap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		register bool
		limit    int
	}{
		{"default cap without subagent service", false, subagent.DefaultMaxConcurrent},
		{"registered subagent service cap 3", true, 3},
		{"registered subagent service cap 2", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, t.TempDir())
			if tc.register {
				e.h.Root().MustProvide(subagent.ServiceKey, subagent.NewService(subagent.Limits{MaxConcurrent: tc.limit}))
			}
			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)

			var (
				active atomic.Int32
				peak   atomic.Int32
				busy   atomic.Int32
			)
			reg.Register(e.h.Root(), &tools.Tool{
				Name:     "delegate",
				Category: tools.CategoryNone,
				Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
					n := active.Add(1)
					defer active.Add(-1)
					for {
						p := peak.Load()
						if n <= p || peak.CompareAndSwap(p, n) {
							break
						}
					}
					if int(n) > tc.limit {
						busy.Add(1)
						return tools.Errorf("%v", subagent.ErrBusy), nil
					}
					time.Sleep(30 * time.Millisecond)
					return tools.Text("ok:" + call.String("task")), nil
				},
			})

			a, err := e.agents.Create(agent.Spec{Name: "BoundedCoordinator"})
			if err != nil {
				t.Fatal(err)
			}
			var step int
			var gotResults []string
			m.Script = func(req llm.Request) (llm.Response, error) {
				step++
				if step == 1 {
					parts := make([]llm.Part, 6)
					for i := range parts {
						parts[i] = llm.Part{
							Type: "tool_call",
							ToolCall: &llm.ToolCall{
								ID:   fmt.Sprintf("d%d", i+1),
								Name: "delegate",
								Args: json.RawMessage(fmt.Sprintf(`{"task":"t%d"}`, i+1)),
							},
						}
					}
					return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: parts}}, nil
				}
				for _, msg := range req.Messages {
					for _, p := range msg.Parts {
						if p.ToolResult != nil {
							if p.ToolResult.IsError {
								t.Errorf("unexpected delegate error for %s: %s", p.ToolResult.CallID, p.ToolResult.Content)
							}
							gotResults = append(gotResults, p.ToolResult.Content)
						}
					}
				}
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "all 6 done")}, nil
			}

			end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: "run 6 delegates"}, nil)
			if err != nil || end.Status != "completed" || end.Text != "all 6 done" {
				t.Fatalf("end=%+v err=%v", end, err)
			}
			if busy.Load() != 0 {
				t.Fatalf("hit ErrBusy %d times", busy.Load())
			}
			if p := int(peak.Load()); p > tc.limit || p < 2 {
				t.Fatalf("peak concurrency = %d, want in [2, %d]", p, tc.limit)
			}
			if got := strings.Join(gotResults, ","); got != "ok:t1,ok:t2,ok:t3,ok:t4,ok:t5,ok:t6" {
				t.Fatalf("results = %q", got)
			}
		})
	}
}

func TestPrimaryShortRetryBeforeFailover(t *testing.T) {
	t.Parallel()
	t.Run("recovers on primary without failover", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		primaryAd, _ := e.llms.Get("claude-code")
		backupAd, _ := e.llms.Get("codex")
		pm := primaryAd.(*mock.Adapter)
		bm := backupAd.(*mock.Adapter)

		var primaryCalls, backupCalls atomic.Int32
		pm.Script = func(llm.Request) (llm.Response, error) {
			if primaryCalls.Add(1) == 1 {
				return llm.Response{}, &llm.Error{Kind: llm.ErrRateLimited, Provider: "claude-code", RetryAfter: 5 * time.Millisecond, Message: "transient 429"}
			}
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "from primary"), StopReason: "end"}, nil
		}
		bm.Script = func(llm.Request) (llm.Response, error) {
			backupCalls.Add(1)
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "from backup"), StopReason: "end"}, nil
		}
		a, _ := e.agents.Create(agent.Spec{Name: "RetryPrimary"})
		ss, _ := a.Session()
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: "hi"}, nil)
		if err != nil || end.Status != "completed" || end.Text != "from primary" {
			t.Fatalf("end=%+v err=%v", end, err)
		}
		if primaryCalls.Load() != 2 || backupCalls.Load() != 0 {
			t.Fatalf("primaryCalls=%d backupCalls=%d, want 2 and 0", primaryCalls.Load(), backupCalls.Load())
		}
		if _, switched := ss.Last(session.TypeModelSwitched); switched {
			t.Fatal("unexpected failover after transient primary hiccup")
		}
	})

	t.Run("fails over after primary short retry still fails", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		primaryAd, _ := e.llms.Get("claude-code")
		backupAd, _ := e.llms.Get("codex")
		pm := primaryAd.(*mock.Adapter)
		bm := backupAd.(*mock.Adapter)

		var primaryCalls, backupCalls atomic.Int32
		pm.Script = func(llm.Request) (llm.Response, error) {
			primaryCalls.Add(1)
			return llm.Response{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: "claude-code", RetryAfter: 5 * time.Millisecond, Message: "503"}
		}
		bm.Script = func(llm.Request) (llm.Response, error) {
			backupCalls.Add(1)
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "from backup"), StopReason: "end"}, nil
		}
		a, _ := e.agents.Create(agent.Spec{Name: "FailoverAfterRetry"})
		ss, _ := a.Session()
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: "hi"}, nil)
		if err != nil || end.Status != "completed" || end.Text != "from backup" {
			t.Fatalf("end=%+v err=%v", end, err)
		}
		if primaryCalls.Load() != 2 || backupCalls.Load() != 1 {
			t.Fatalf("primaryCalls=%d backupCalls=%d, want 2 and 1", primaryCalls.Load(), backupCalls.Load())
		}
		if _, switched := ss.Last(session.TypeModelSwitched); !switched {
			t.Fatal("expected model switch event after failover")
		}
	})
}

func TestMaxTokensAutoContinuation(t *testing.T) {
	t.Parallel()
	t.Run("continues truncated text and stitches full answer", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		var step atomic.Int32
		m.Script = func(req llm.Request) (llm.Response, error) {
			switch step.Add(1) {
			case 1:
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Part 1 "), StopReason: "max_tokens"}, nil
			default:
				if !strings.Contains(req.Messages[len(req.Messages)-1].Text(), "Continue directly") {
					t.Errorf("missing continuation prompt: %+v", req.Messages[len(req.Messages)-1])
				}
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Part 2."), StopReason: "end"}, nil
			}
		}
		a, _ := e.agents.Create(agent.Spec{Name: "Continue"})
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{
			Text:               "write long answer",
			AcceptanceCriteria: []string{"answer:Part 1 Part 2."},
		}, nil)
		if err != nil || end.Status != "completed" || end.Steps != 2 || end.Text != "Part 1 Part 2." {
			t.Fatalf("end=%+v err=%v", end, err)
		}
	})

	t.Run("caps auto-continuation after two retries", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		var step atomic.Int32
		m.Script = func(llm.Request) (llm.Response, error) {
			n := step.Add(1)
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("chunk%d ", n)), StopReason: "max_tokens"}, nil
		}
		a, _ := e.agents.Create(agent.Spec{Name: "Cap"})
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: "write endless text"}, nil)
		if err != nil || end.Status != "incomplete" || end.StopReason != "max_tokens" || end.Steps != 3 || end.Text != "chunk1 chunk2 chunk3 " {
			t.Fatalf("end=%+v err=%v", end, err)
		}
	})

	t.Run("stitches across operational events between continuations", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		primaryAd, _ := e.llms.Get("claude-code")
		backupAd, _ := e.llms.Get("codex")
		pm := primaryAd.(*mock.Adapter)
		bm := backupAd.(*mock.Adapter)

		a, _ := e.agents.Create(agent.Spec{Name: "OpEvents"})
		ss, _ := a.Session()
		var primaryCalls atomic.Int32
		pm.Script = func(llm.Request) (llm.Response, error) {
			if primaryCalls.Add(1) == 1 {
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Alpha "), StopReason: "max_tokens"}, nil
			}
			// Failover records TypeModelSwitched before backup completes the continuation.
			return llm.Response{}, &llm.Error{Kind: llm.ErrQuotaExhausted, Provider: "claude-code", Message: "quota"}
		}
		bm.Script = func(llm.Request) (llm.Response, error) {
			// Record benign operational events between continuation steps.
			ss.MustAppend(agentloop.TypeExtraUsage, a.ID(), map[string]any{"purpose": "attempt", "usage": llm.Usage{InputTokens: 10, OutputTokens: 1}})
			ss.MustAppend(session.TypeCompaction, a.ID(), session.CompactionData{Summary: "earlier", UptoSeq: 1})
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Beta."), StopReason: "end"}, nil
		}
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{
			Text:               "long text",
			AcceptanceCriteria: []string{"answer:Alpha Beta."},
		}, nil)
		if err != nil || end.Status != "completed" || end.Text != "Alpha Beta." {
			t.Fatalf("end=%+v err=%v", end, err)
		}
		if _, ok := ss.Last(agentloop.TypeExtraUsage); !ok {
			t.Fatal("expected TypeExtraUsage event between continuation steps")
		}
		if _, ok := ss.Last(session.TypeModelSwitched); !ok {
			t.Fatal("expected TypeModelSwitched event between continuation steps")
		}
	})

	t.Run("does not stitch across mid-turn join", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		a, _ := e.agents.Create(agent.Spec{Name: "JoinBoundary"})
		var step atomic.Int32
		m.Script = func(llm.Request) (llm.Response, error) {
			if step.Add(1) == 1 {
				// Queue a follow-up user message that joins before step 2 runs.
				_, _ = a.Enqueue(agent.Input{Text: "actually answer only: NEW_RESULT"})
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "OLD_PARTIAL "), StopReason: "max_tokens"}, nil
			}
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NEW_RESULT"), StopReason: "end"}, nil
		}
		end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{Text: "start"}, nil)
		if err != nil || end.Status != "completed" || end.Text != "NEW_RESULT" {
			t.Fatalf("expected only post-join reply, got end=%+v err=%v", end, err)
		}
	})

	t.Run("resumed turn matches verification and TurnEndEvent text", func(t *testing.T) {
		e := newEnv(t, t.TempDir())
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		a, _ := e.agents.Create(agent.Spec{Name: "ResumeStitch"})
		ss, _ := a.Session()
		inID := "in_resume_1"
		ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{InputID: inID, To: a.ID(), Text: "write report"})
		ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: inID})
		ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{
			Message: llm.TextMessage(llm.RoleAssistant, "Part 1 "),
			Stop:    "max_tokens",
		})
		ss.MustAppend(session.TypeStepEnd, a.ID(), map[string]int{"step": 1})
		ss.MustAppend(session.TypeInject, a.ID(), session.InjectData{Source: "continue", Text: "Continue"})
		ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{
			Message: llm.TextMessage(llm.RoleAssistant, "Part 2."),
			Stop:    "end",
		})
		ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{InputID: inID, Status: agentloop.StatusInterrupted, Steps: 2})

		m.Script = func(llm.Request) (llm.Response, error) {
			t.Error("unexpected model call when resumed turn already recorded final answer")
			return llm.Response{}, nil
		}
		done := make(chan agentloop.TurnEndEvent, 1)
		agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) {
			if ev.Agent == a.ID() && ev.Input.ID == inID {
				done <- ev
			}
		})
		if _, err := a.Enqueue(agent.Input{
			ID:                 inID,
			Session:            ss.ID(),
			Text:               "write report",
			Resumed:            true,
			AcceptanceCriteria: []string{"answer:Part 1 Part 2."},
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case end := <-done:
			if end.Status != "completed" || end.Text != "Part 1 Part 2." {
				t.Fatalf("resumed turn failed to verify stitched answer: end=%+v", end)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("resumed turn timed out")
		}
	})
}
