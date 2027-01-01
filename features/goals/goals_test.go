package goals_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

const desktopTok = "tok-desktop"

type env struct {
	h      *kernel.Host
	agents *agent.Registry
	goals  *goals.Service
	mock   *mock.Adapter
	gw     *gateway.Gateway
	tools  *tools.Registry
	inbox  *approval.Inbox
}

func start(t *testing.T, root string) *env {
	t.Helper()
	h := kernel.NewHost(nil)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{approval.Plugin, nil}, {approval.DesktopPlugin, nil}, {llm.Plugin, nil}, {mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil}, {goals.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": desktopTok}}, {goals.APIPlugin, nil},
	} {
		p, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
		if err != nil {
			t.Fatal(err)
		}
		if info, _ := h.Plugin(p.ID()); info.State != kernel.StateActive {
			t.Fatalf("%+v", info)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	g := kernel.Use[*gateway.Gateway](r, gateway.ServiceKey)
	g.AddToken("tok-mobile", "mobile")
	return &env{h: h, agents: kernel.Use[*agent.Registry](r, agent.ServiceKey), goals: kernel.Use[*goals.Service](r, goals.ServiceKey),
		mock: ad.(*mock.Adapter), gw: g, tools: kernel.Use[*tools.Registry](r, tools.ServiceKey), inbox: kernel.Use[*approval.Inbox](r, approval.InboxKey)}
}

func (e *env) api(t *testing.T, method, path, tok string, body any) (int, map[string]any) {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	e.gw.ServeHTTP(w, req)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func waitGoal(t *testing.T, e *env, sid string, cond func(*goals.Goal) bool) *goals.Goal {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		g, _ := e.goals.Get(sid)
		if g != nil && cond(g) {
			return g
		}
		time.Sleep(10 * time.Millisecond)
	}
	g, _ := e.goals.Get(sid)
	t.Fatalf("goal condition not met: %+v", g)
	return nil
}

func textResp(s string) (llm.Response, error) {
	return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, s)}, nil
}

func callResp(id, name, args string) (llm.Response, error) {
	return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{Type: "tool_call", ToolCall: &llm.ToolCall{ID: id, Name: name, Args: json.RawMessage(args)}},
	}}}, nil
}

func lastUser(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == llm.RoleUser {
			return req.Messages[i].Text()
		}
	}
	return ""
}

func count(ss *session.Session, typ string) int {
	n := 0
	for _, e := range ss.Events() {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func TestContinuesUntilComplete(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	var n atomic.Int32
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		switch n.Add(1) {
		case 1, 2:
			return textResp(fmt.Sprintf("progress %d", n.Load()))
		case 3:
			if !strings.Contains(lastUser(req), "Continue working toward the goal: ship the report") {
				return textResp("missing continuation prompt")
			}
			return callResp("g1", "goal_complete", `{"summary":"report shipped"}`)
		}
		return textResp("unexpected")
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Ada"})
	ss, _ := a.Session()

	if code, _ := e.api(t, "PUT", "/api/sessions/"+ss.ID()+"/goal", "tok-mobile", map[string]any{"objective": "x"}); code != 403 {
		t.Fatalf("mobile may not set goals: %d", code)
	}
	code, out := e.api(t, "PUT", "/api/sessions/"+ss.ID()+"/goal", desktopTok, map[string]any{"objective": "ship the report", "maxRounds": 5})
	if code != 200 || out["goal"].(map[string]any)["authorized"] != true {
		t.Fatalf("%d %v", code, out)
	}
	g := waitGoal(t, e, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusComplete })
	if g.Rounds != 2 || g.Summary != "report shipped" {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 2*time.Second)
	if c := count(ss, session.TypeInject); c != 2 {
		t.Fatalf("injects %d", c)
	}
	if c := count(ss, session.TypeTurnEnd); c != 1 {
		t.Fatalf("all rounds run in one turn, got %d turns", c)
	}
	// complete goals cannot be resumed
	if code, _ := e.api(t, "POST", "/api/sessions/"+ss.ID()+"/goal/resume", desktopTok, nil); code != 409 {
		t.Fatalf("resume complete: %d", code)
	}
	if code, _ := e.api(t, "GET", "/api/sessions/nope/goal", "tok-mobile", nil); code != 404 {
		t.Fatalf("%d", code)
	}
}

func TestMaxRoundsAndNoProgress(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	var n atomic.Int32
	same := atomic.Bool{}
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		if same.Load() {
			return textResp("still thinking")
		}
		return textResp(fmt.Sprintf("reply %d", n.Add(1)))
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Bo"})
	ss, _ := a.Session()
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "loop", MaxRounds: 3, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	g := waitGoal(t, e, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	if g.BlockedReason != goals.CodeMaxRounds || g.Rounds != 3 {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 2*time.Second)

	// no progress: identical replies
	same.Store(true)
	ch, _ := e.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	if _, err := e.goals.Set(ch.ID(), goals.SetOptions{Objective: "stall", MaxRounds: 10, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	g = waitGoal(t, e, ch.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	if g.BlockedReason != goals.CodeNoProgress || g.Rounds != 1 {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 2*time.Second)
}

func TestBlockedToolAndApprovalRejected(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	r := e.h.Root()
	// every "push" call needs approval
	tools.PreExecute.Use(r, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Category == tools.CategoryPush {
			d.RequireApproval("test")
		}
		return next(ctx, d)
	})
	e.tools.Register(r, &tools.Tool{Name: "push", Category: tools.CategoryPush, Execute: func(context.Context, tools.Call) (tools.Result, error) {
		return tools.Text("pushed"), nil
	}})
	var mode atomic.Value
	mode.Store("blocked")
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == llm.RoleTool {
			return textResp("ok after tool")
		}
		if mode.Load() == "blocked" {
			return callResp("b1", "goal_blocked", `{"reason":"need the API key","code":"needs_input"}`)
		}
		return callResp("p1", "push", `{}`)
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Cy"})
	ss, _ := a.Session()
	e.goals.Set(ss.ID(), goals.SetOptions{Objective: "deploy", Authorize: true})
	g := waitGoal(t, e, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	if g.BlockedReason != goals.CodeNeedsInput || g.BlockedDetail != "need the API key" {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 2*time.Second)

	mode.Store("push")
	go func() {
		for i := 0; i < 500 && len(e.inbox.Pending()) == 0; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		e.inbox.Decide("p1", approval.Decision{Outcome: approval.OutcomeRejected, Message: "not today"})
	}()
	if code, _ := e.api(t, "POST", "/api/sessions/"+ss.ID()+"/goal/resume", desktopTok, nil); code != 200 {
		t.Fatalf("resume %d", code)
	}
	g = waitGoal(t, e, ss.ID(), func(g *goals.Goal) bool {
		return g.Status == goals.StatusBlocked && g.BlockedReason == goals.CodeApprovalRejected
	})
	if !strings.Contains(g.BlockedDetail, "not today") {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 2*time.Second)
	// pause is allowed from mobile
	if code, out := e.api(t, "POST", "/api/sessions/"+ss.ID()+"/goal/pause", "tok-mobile", nil); code != 200 || out["goal"].(map[string]any)["status"] != "paused" {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ := e.api(t, "POST", "/api/sessions/"+ss.ID()+"/goal/authorize", "tok-mobile", nil); code != 403 {
		t.Fatalf("mobile authorize: %d", code)
	}
}

func TestAuthorizationIsNotReplayed(t *testing.T) {
	root := t.TempDir()
	e := start(t, root)
	var replies atomic.Int32
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		return textResp(fmt.Sprintf("r%d", replies.Add(1)))
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Di"})
	ss, _ := a.Session()
	a.Pause() // hold the kickoff input in the queue
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "long job", MaxRounds: 20, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	g, _ := e.goals.Get(ss.ID())
	if !g.Authorized || g.Status != goals.StatusActive || len(a.Queue()) != 1 {
		t.Fatalf("%+v queue=%d", g, len(a.Queue()))
	}
	// fork: the copy has the goal but not the authorisation
	// (up to the goal events: forking copies queued inputs too)
	st, _ := ss.Last(goals.TypeStatus)
	fk, err := e.agents.Sessions().Fork(ss, st.Seq, session.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if fg, _ := e.goals.Get(fk.ID()); fg == nil || fg.Authorized || fg.Objective != "long job" {
		t.Fatalf("fork: %+v", fg)
	}
	sid := ss.ID()
	e.h.Close()

	// restart
	e = start(t, root)
	t.Cleanup(e.h.Close)
	replies.Store(0)
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		return textResp(fmt.Sprintf("r%d", replies.Add(1)))
	}
	g, _ = e.goals.Get(sid)
	if g == nil || g.Authorized || g.Status != goals.StatusActive {
		t.Fatalf("after restart: %+v", g)
	}
	a, _ = e.agents.Get(a.ID())
	ss, _ = e.agents.Sessions().Get(sid)
	a.Resume() // the restored kickoff input runs, but nothing continues
	time.Sleep(50 * time.Millisecond)
	agentloop.WaitIdle(a, 3*time.Second)
	if replies.Load() != 1 || count(ss, session.TypeInject) != 0 {
		t.Fatalf("unauthorised goal continued: replies=%d injects=%d", replies.Load(), count(ss, session.TypeInject))
	}
	// a person re-authorises → continuation resumes (until max rounds)
	if code, out := e.api(t, "POST", "/api/sessions/"+sid+"/goal/authorize", desktopTok, nil); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	g = waitGoal(t, e, sid, func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	if g.BlockedReason != goals.CodeMaxRounds || g.Rounds != 20 {
		t.Fatalf("%+v", g)
	}
	agentloop.WaitIdle(a, 3*time.Second)
}

func TestValidation(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	a, _ := e.agents.Create(agent.Spec{Name: "Ed"})
	ss, _ := a.Session()
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: " "}); err == nil {
		t.Fatal("empty objective")
	}
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "x", MaxRounds: 1000}); err == nil {
		t.Fatal("too many rounds")
	}
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "x", Agent: "stranger"}); err == nil {
		t.Fatal("non-member agent")
	}
	if _, err := e.goals.Authorize(ss.ID(), "t"); err == nil {
		t.Fatal("authorize without goal")
	}
	g, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "x"})
	if err != nil || g.Authorized || g.MaxRounds != 10 {
		t.Fatalf("%+v %v", g, err)
	}
	if code, _ := e.api(t, "DELETE", "/api/sessions/"+ss.ID()+"/goal", desktopTok, nil); code != 200 {
		t.Fatal(code)
	}
	if g, _ := e.goals.Get(ss.ID()); g != nil {
		t.Fatalf("cleared: %+v", g)
	}
	// negative budgets are rejected
	if code, _ := e.api(t, "PUT", "/api/sessions/"+ss.ID()+"/goal", desktopTok, map[string]any{
		"objective": "x", "budget": map[string]any{"maxUsd": -1},
	}); code != 400 {
		t.Fatalf("negative budget: %d", code)
	}
}

type fullEnv struct {
	*env
	notify *notify.Service
	usage  *usage.Service
}

func startFull(t *testing.T, root string, usageCfg map[string]any) *fullEnv {
	t.Helper()
	h := kernel.NewHost(nil)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{approval.Plugin, nil}, {approval.DesktopPlugin, nil}, {notify.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{usage.Plugin, usageCfg},
		{agentloop.Plugin, nil}, {goals.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": desktopTok}}, {goals.APIPlugin, nil},
	} {
		p, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
		if err != nil {
			t.Fatal(err)
		}
		if info, _ := h.Plugin(p.ID()); info.State != kernel.StateActive {
			t.Fatalf("%+v", info)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	g := kernel.Use[*gateway.Gateway](r, gateway.ServiceKey)
	g.AddToken("tok-mobile", "mobile")
	base := &env{
		h:      h,
		agents: kernel.Use[*agent.Registry](r, agent.ServiceKey),
		goals:  kernel.Use[*goals.Service](r, goals.ServiceKey),
		mock:   ad.(*mock.Adapter),
		gw:     g,
		tools:  kernel.Use[*tools.Registry](r, tools.ServiceKey),
		inbox:  kernel.Use[*approval.Inbox](r, approval.InboxKey),
	}
	return &fullEnv{
		env:    base,
		notify: kernel.Use[*notify.Service](r, notify.ServiceKey),
		usage:  kernel.Use[*usage.Service](r, usage.ServiceKey),
	}
}

func waitNotify(t *testing.T, n *notify.Service, kind string) notify.Notification {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, item := range n.Recent() {
			if item.Kind == kind {
				return item
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("notification kind %q not received; recent=%+v", kind, n.Recent())
	return notify.Notification{}
}

func TestMaxTokensBudgetBetweenRoundsAndMidTurn(t *testing.T) {
	fe := startFull(t, t.TempDir(), nil)
	t.Cleanup(fe.h.Close)

	a, _ := fe.agents.Create(agent.Spec{Name: "Tok"})
	ss, _ := a.Session()

	// Append a large pre-goal assistant message; SetSeq must ignore it!
	if _, err := ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{
		Message: llm.TextMessage(llm.RoleAssistant, "old history"),
		Model:   llm.ModelRef{Provider: "mock", Model: "default"},
		Usage:   llm.Usage{InputTokens: 5000, OutputTokens: 5000},
	}); err != nil {
		t.Fatal(err)
	}

	// Part A: between rounds (onStopping)
	var calls atomic.Int32
	fe.mock.Script = func(req llm.Request) (llm.Response, error) {
		calls.Add(1)
		// Long enough text so this single goal reply exceeds 150 tokens.
		return textResp(strings.Repeat("token ", 250))
	}
	if _, err := fe.goals.Set(ss.ID(), goals.SetOptions{
		Objective: "token cap between rounds",
		MaxRounds: 10,
		Budget:    goals.Budget{MaxTokens: 150},
		Authorize: true,
	}); err != nil {
		t.Fatal(err)
	}
	g := waitGoal(t, fe.env, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	if g.BlockedReason != goals.CodeBudgetTokens {
		t.Fatalf("expected %s, got %+v", goals.CodeBudgetTokens, g)
	}
	if g.SpentTokens < 150 || g.SpentTokens >= 10000 {
		t.Fatalf("expected spentTokens >= 150 and excluding pre-goal 10000, got %d", g.SpentTokens)
	}
	if g.Rounds != 0 {
		t.Fatalf("expected 0 continuation rounds after budget exceeded, got %d", g.Rounds)
	}
	agentloop.WaitIdle(a, 2*time.Second)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call, got %d", calls.Load())
	}
	n := waitNotify(t, fe.notify, notify.KindNeedsYou)
	if n.Session != ss.ID() || !strings.Contains(n.Body, goals.CodeBudgetTokens) {
		t.Fatalf("unexpected notification: %+v", n)
	}

	// Part B: mid-turn enforcement via agentloop.Request
	fe.tools.Register(fe.h.Root(), &tools.Tool{
		Name:     "noop",
		Category: tools.CategoryNone,
		Execute: func(context.Context, tools.Call) (tools.Result, error) {
			return tools.Text("ok"), nil
		},
	})
	ss2, _ := fe.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	calls.Store(0)
	fe.mock.Script = func(req llm.Request) (llm.Response, error) {
		if calls.Add(1) == 1 {
			// Return a tool call so the turn tries to continue directly to step 2
			// without firing onStopping. The request+text itself exceeds 20 tokens.
			return callResp("c1", "noop", `{}`)
		}
		return textResp("step 2 must never execute")
	}
	if _, err := fe.goals.Set(ss2.ID(), goals.SetOptions{
		Objective: "mid-turn token guard",
		MaxRounds: 10,
		Budget:    goals.Budget{MaxTokens: 20},
		Authorize: true,
	}); err != nil {
		t.Fatal(err)
	}
	g2 := waitGoal(t, fe.env, ss2.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	agentloop.WaitIdle(a, 2*time.Second)
	if g2.BlockedReason != goals.CodeBudgetTokens {
		t.Fatalf("mid-turn guard expected %s, got %+v", goals.CodeBudgetTokens, g2)
	}
	if calls.Load() != 1 {
		t.Fatalf("mid-turn guard must stop before step 2, got %d LLM calls", calls.Load())
	}
}

func TestMaxUSDBudget(t *testing.T) {
	// Price mock provider at $10,000 / 1M tokens ($0.01 per token) so a short reply easily exceeds $0.10.
	fe := startFull(t, t.TempDir(), map[string]any{
		"prices": map[string]any{
			"mock": map[string]any{"input": 10000.0, "output": 10000.0},
		},
	})
	t.Cleanup(fe.h.Close)

	var n atomic.Int32
	fe.mock.Script = func(req llm.Request) (llm.Response, error) {
		return textResp(fmt.Sprintf("expensive step %d", n.Add(1)))
	}
	a, _ := fe.agents.Create(agent.Spec{Name: "Priced"})
	ss, _ := a.Session()
	if _, err := fe.goals.Set(ss.ID(), goals.SetOptions{
		Objective: "cost capped task",
		MaxRounds: 10,
		Budget:    goals.Budget{MaxUSD: 0.10},
		Authorize: true,
	}); err != nil {
		t.Fatal(err)
	}
	g := waitGoal(t, fe.env, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	agentloop.WaitIdle(a, 2*time.Second)
	if g.BlockedReason != goals.CodeBudgetUSD {
		t.Fatalf("expected %s, got %+v", goals.CodeBudgetUSD, g)
	}
	if g.SpentUSD < 0.10 {
		t.Fatalf("expected spentUsd >= 0.10, got %f", g.SpentUSD)
	}
	if !strings.Contains(g.BlockedDetail, "$") {
		t.Fatalf("expected dollar detail, got %q", g.BlockedDetail)
	}
}

func TestMaxMinutesBudget(t *testing.T) {
	fe := startFull(t, t.TempDir(), nil)
	t.Cleanup(fe.h.Close)

	now := time.Now()
	var clockMu sync.Mutex
	fe.goals.SetNow(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	var step atomic.Int32
	fe.mock.Script = func(req llm.Request) (llm.Response, error) {
		c := step.Add(1)
		if c == 2 {
			// Advance clock past the 5-minute budget during round 1.
			clockMu.Lock()
			now = now.Add(6 * time.Minute)
			clockMu.Unlock()
		}
		return textResp(fmt.Sprintf("minute progress %d", c))
	}

	a, _ := fe.agents.Create(agent.Spec{Name: "Clock"})
	ss, _ := a.Session()
	if _, err := fe.goals.Set(ss.ID(), goals.SetOptions{
		Objective: "timed task",
		MaxRounds: 10,
		Budget:    goals.Budget{MaxMinutes: 5},
		Authorize: true,
	}); err != nil {
		t.Fatal(err)
	}
	g := waitGoal(t, fe.env, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusBlocked })
	agentloop.WaitIdle(a, 2*time.Second)
	if g.BlockedReason != goals.CodeBudgetTime {
		t.Fatalf("expected %s, got %+v", goals.CodeBudgetTime, g)
	}
	if g.ElapsedSec < 300 {
		t.Fatalf("expected elapsedSec >= 300, got %d", g.ElapsedSec)
	}
}

func TestCheckpointCriteriaStallResetAndVerificationPrompt(t *testing.T) {
	fe := startFull(t, t.TempDir(), nil)
	t.Cleanup(fe.h.Close)

	var (
		mu      sync.Mutex
		prompts []string
		step    int
	)
	fe.mock.Script = func(req llm.Request) (llm.Response, error) {
		mu.Lock()
		step++
		s := step
		last := req.Messages[len(req.Messages)-1]
		if last.Role == llm.RoleUser {
			prompts = append(prompts, last.Text())
		}
		mu.Unlock()

		switch s {
		case 1:
			// Round 0: plain text reply "still working"
			return textResp("still working")
		case 2:
			// Round 1 step 1: log a checkpoint completing first criterion (must NOT stop turn)
			return callResp("cp1", "goal_checkpoint", `{"summary":"code implemented","completed_criteria":["write code"],"verified":false}`)
		case 3:
			// Round 1 step 2 (after goal_checkpoint tool result): reply with EXACT SAME text as Round 0!
			// Because goal_checkpoint reset stall detection, this must NOT trigger CodeNoProgress.
			if last.Role != llm.RoleTool || !strings.Contains(last.Parts[0].ToolResult.Content, "Checkpoint recorded") {
				return textResp("missing checkpoint result")
			}
			return textResp("still working")
		case 4:
			// Round 2: complete with verified=true and second criterion
			return callResp("done1", "goal_complete", `{"summary":"all criteria met","verified":true,"completed_criteria":["run tests"]}`)
		}
		return textResp("unexpected")
	}

	a, _ := fe.agents.Create(agent.Spec{Name: "Check"})
	ss, _ := a.Session()

	code, out := fe.api(t, "PUT", "/api/sessions/"+ss.ID()+"/goal", desktopTok, map[string]any{
		"objective": "ship feature",
		"maxRounds": 5,
		"budget":    map[string]any{"maxTokens": 50000, "maxMinutes": 30},
		"criteria":  []string{"write code", "run tests"},
		"verify":    "run go test before calling goal_complete",
	})
	if code != 200 || out["goal"] == nil {
		t.Fatalf("PUT goal failed: %d %v", code, out)
	}

	g := waitGoal(t, fe.env, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusComplete })
	agentloop.WaitIdle(a, 2*time.Second)

	if g.Rounds != 2 || g.Summary != "all criteria met" || !g.Verified {
		t.Fatalf("unexpected completed goal: %+v", g)
	}
	if len(g.Checkpoints) != 1 {
		t.Fatalf("expected 1 checkpoint, got %+v", g.Checkpoints)
	}
	cp := g.Checkpoints[0]
	if cp.Summary != "code implemented" || cp.Round != 1 || cp.Tokens <= 0 || cp.At.IsZero() {
		t.Fatalf("unexpected checkpoint: %+v", cp)
	}
	if len(g.CompletedCriteria) != 2 || g.CompletedCriteria[0] != "write code" || g.CompletedCriteria[1] != "run tests" {
		t.Fatalf("unexpected completedCriteria: %+v", g.CompletedCriteria)
	}

	// Verify continuation prompts dynamically reflected remaining criteria, budgets, verify instruction, and goal_checkpoint.
	mu.Lock()
	ps := append([]string(nil), prompts...)
	mu.Unlock()
	if len(ps) < 3 {
		t.Fatalf("expected at least 3 user/inject prompts, got %d: %v", len(ps), ps)
	}
	round1Prompt := ps[1]
	if !strings.Contains(round1Prompt, "Round 1/5") ||
		!strings.Contains(round1Prompt, "- [ ] write code") ||
		!strings.Contains(round1Prompt, "- [ ] run tests") ||
		!strings.Contains(round1Prompt, "run go test before calling goal_complete") ||
		!strings.Contains(round1Prompt, "goal_checkpoint") ||
		!strings.Contains(round1Prompt, "tokens remaining") {
		t.Fatalf("round 1 continuation prompt missing dynamic fields:\n%s", round1Prompt)
	}
	round2Prompt := ps[2]
	if strings.Contains(round2Prompt, "- [ ] write code") {
		t.Fatalf("round 2 prompt should omit completed criterion 'write code':\n%s", round2Prompt)
	}
	if !strings.Contains(round2Prompt, "- [ ] run tests") {
		t.Fatalf("round 2 prompt should still list remaining criterion 'run tests':\n%s", round2Prompt)
	}

	n := waitNotify(t, fe.notify, notify.KindTaskDone)
	if n.Session != ss.ID() || !strings.Contains(n.Body, "all criteria met") {
		t.Fatalf("unexpected completion notification: %+v", n)
	}
}

type fakeAccess struct {
	deny string
}

func (f fakeAccess) Session(_, id string) bool { return id != f.deny }

type ssePipeWriter struct {
	hdr http.Header
	pw  *io.PipeWriter
}

func (w *ssePipeWriter) Header() http.Header         { return w.hdr }
func (w *ssePipeWriter) WriteHeader(int)             {}
func (w *ssePipeWriter) Write(p []byte) (int, error) { return w.pw.Write(p) }
func (w *ssePipeWriter) Flush()                      {}

func TestListGoalsAPIAndTeamVisibilityAndSSE(t *testing.T) {
	fe := startFull(t, t.TempDir(), nil)
	t.Cleanup(fe.h.Close)

	// Subscribe to live SSE events in-process via ServeHTTP (no TCP socket needed).
	pr, pw := io.Pipe()
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	sseDone := make(chan struct{})
	go func() {
		defer close(sseDone)
		defer pw.Close()
		req := httptest.NewRequest("GET", "/api/events", nil).WithContext(sseCtx)
		req.Header.Set("Authorization", "Bearer "+desktopTok)
		fe.gw.ServeHTTP(&ssePipeWriter{hdr: make(http.Header), pw: pw}, req)
	}()
	t.Cleanup(func() {
		cancelSSE()
		_ = pr.Close()
		<-sseDone
	})

	eventsCh := make(chan string, 64)
	helloCh := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		helloSent := false
		for sc.Scan() {
			line := sc.Text()
			if !helloSent && strings.HasPrefix(line, "event: hello") {
				helloSent = true
				close(helloCh)
			}
			if strings.HasPrefix(line, "event: goals.changed") || strings.HasPrefix(line, "data: ") {
				eventsCh <- line
			}
		}
	}()
	select {
	case <-helloCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE hello")
	}

	a, _ := fe.agents.Create(agent.Spec{Name: "ListAgent"})
	a.Pause() // hold execution so we control exact statuses deterministically

	sActive, _ := a.Session()
	sPaused, _ := fe.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	sComplete, _ := fe.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	sCleared, _ := fe.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})

	if _, err := fe.goals.Set(sComplete.ID(), goals.SetOptions{Objective: "complete goal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sComplete.Append(goals.TypeStatus, a.ID(), goals.StatusData{Status: goals.StatusComplete, Summary: "done"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := fe.goals.Set(sPaused.ID(), goals.SetOptions{Objective: "paused goal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := fe.goals.Pause(sPaused.ID(), "test"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := fe.goals.Set(sActive.ID(), goals.SetOptions{Objective: "active goal", Authorize: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := fe.goals.Set(sCleared.ID(), goals.SetOptions{Objective: "cleared goal"}); err != nil {
		t.Fatal(err)
	}
	if err := fe.goals.Clear(sCleared.ID(), "test"); err != nil {
		t.Fatal(err)
	}

	// Verify SSE goals.changed was emitted
	gotSSE := false
	deadline := time.After(2 * time.Second)
	for !gotSSE {
		select {
		case line := <-eventsCh:
			if strings.Contains(line, "goals.changed") {
				gotSSE = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for SSE goals.changed event")
		}
	}

	// Mobile token is allowed to list goals
	code, out := fe.api(t, "GET", "/api/goals", "tok-mobile", nil)
	if code != 200 {
		t.Fatalf("GET /api/goals mobile: %d %v", code, out)
	}
	raw, _ := json.Marshal(out["goals"])
	var list []goals.Goal
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 non-cleared goals, got %d: %+v", len(list), list)
	}
	// Ordering: active/blocked first, then paused, then complete
	if list[0].Session != sActive.ID() || !list[0].Authorized ||
		list[1].Session != sPaused.ID() || list[1].Status != goals.StatusPaused ||
		list[2].Session != sComplete.ID() || list[2].Status != goals.StatusComplete {
		t.Fatalf("unexpected goal ordering/fields: %+v", list)
	}

	// Register access service that hides sPaused; GET /api/goals must filter it out.
	if err := fe.h.Root().Provide("access", fakeAccess{deny: sPaused.ID()}); err != nil {
		t.Fatal(err)
	}
	code, out = fe.api(t, "GET", "/api/goals", desktopTok, nil)
	if code != 200 {
		t.Fatalf("GET /api/goals with access: %d %v", code, out)
	}
	raw, _ = json.Marshal(out["goals"])
	list = nil
	_ = json.Unmarshal(raw, &list)
	if len(list) != 2 {
		t.Fatalf("expected 2 visible goals after access filter, got %d: %+v", len(list), list)
	}
	for _, g := range list {
		if g.Session == sPaused.ID() {
			t.Fatalf("hidden session goal leaked: %+v", g)
		}
	}
}

func TestRestartPreservesBudgetsCriteriaAndRequiresReauth(t *testing.T) {
	root := t.TempDir()
	e := start(t, root)
	a, _ := e.agents.Create(agent.Spec{Name: "Persist"})
	ss, _ := a.Session()
	a.Pause()

	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{
		Objective: "long horizon job",
		MaxRounds: 15,
		Budget:    goals.Budget{MaxUSD: 2.5, MaxTokens: 100000, MaxMinutes: 45},
		Criteria:  []string{"design", "implement", "verify"},
		Verify:    "run full test suite",
		Authorize: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ss.Append(goals.TypeGoalCheckpoint, a.ID(), goals.CheckpointData{
		Round:             1,
		Summary:           "design complete",
		CompletedCriteria: []string{"design"},
		Tokens:            1234,
		USD:               0.05,
	}); err != nil {
		t.Fatal(err)
	}
	lastEv, _ := ss.Last(goals.TypeGoalCheckpoint)
	fk, err := e.agents.Sessions().Fork(ss, lastEv.Seq, session.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	// Fork must preserve budgets/criteria/checkpoints and MUST NOT replay Authorized!
	fg, _ := e.goals.Get(fk.ID())
	if fg == nil || fg.Authorized || fg.Budget.MaxUSD != 2.5 || fg.Budget.MaxTokens != 100000 || fg.Budget.MaxMinutes != 45 ||
		len(fg.Criteria) != 3 || fg.Verify != "run full test suite" || len(fg.Checkpoints) != 1 || len(fg.CompletedCriteria) != 1 {
		t.Fatalf("forked goal mismatch: %+v", fg)
	}
	sid := ss.ID()
	e.h.Close()

	// Restart daemon on same root
	e = start(t, root)
	t.Cleanup(e.h.Close)

	g, err := e.goals.Get(sid)
	if err != nil || g == nil {
		t.Fatalf("after restart: %+v %v", g, err)
	}
	if g.Authorized {
		t.Fatalf("SECURITY INVARIANT VIOLATED: Authorized was replayed after restart: %+v", g)
	}
	if g.Budget.MaxUSD != 2.5 || g.Budget.MaxTokens != 100000 || g.Budget.MaxMinutes != 45 ||
		len(g.Criteria) != 3 || g.Verify != "run full test suite" ||
		len(g.Checkpoints) != 1 || g.Checkpoints[0].Summary != "design complete" ||
		len(g.CompletedCriteria) != 1 || g.CompletedCriteria[0] != "design" {
		t.Fatalf("after restart fields not preserved: %+v", g)
	}

	// Mobile cannot re-authorize after restart
	if code, _ := e.api(t, "POST", "/api/sessions/"+sid+"/goal/authorize", "tok-mobile", nil); code != 403 {
		t.Fatalf("mobile re-authorize must be forbidden, got %d", code)
	}
	// Desktop re-authorization works
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		return callResp("done", "goal_complete", `{"summary":"resumed and finished","verified":true,"completed_criteria":["implement","verify"]}`)
	}
	a, _ = e.agents.Get(a.ID())
	// Authorize while paused so the queued kickoff cannot complete the goal
	// before the HTTP handler finishes processing /goal/authorize.
	a.Pause()
	if code, out := e.api(t, "POST", "/api/sessions/"+sid+"/goal/authorize", desktopTok, nil); code != 200 || out["goal"].(map[string]any)["authorized"] != true {
		t.Fatalf("desktop re-authorize failed: %d %v", code, out)
	}
	a.Resume()
	g = waitGoal(t, e, sid, func(g *goals.Goal) bool { return g.Status == goals.StatusComplete })
	agentloop.WaitIdle(a, 2*time.Second)
	if !g.Verified || g.Summary != "resumed and finished" {
		t.Fatalf("unexpected goal after re-auth completion: %+v", g)
	}
}

func TestSetGoalNoKickoffInjectsFirstTurnContext(t *testing.T) {
	e := start(t, t.TempDir())
	a, _ := e.agents.Create(agent.Spec{Name: "A"})
	ss, _ := a.Session()
	var mu sync.Mutex
	var seenReq llm.Request
	var calls int
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		mu.Lock()
		calls++
		seenReq = req
		mu.Unlock()
		return callResp("done", "goal_complete", `{"summary":"shipped via @goal"}`)
	}
	code, out := e.api(t, "PUT", "/api/sessions/"+ss.ID()+"/goal", desktopTok, map[string]any{
		"objective": "refactor auth and pass tests",
		"kickoff":   false,
	})
	if code != 200 || out["goal"].(map[string]any)["authorized"] != true {
		t.Fatalf("PUT goal with kickoff=false failed: %d %v", code, out)
	}
	// No synthetic kickoff turn should be queued automatically.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 0 {
		t.Fatalf("expected 0 LLM calls when kickoff=false, got %d", gotCalls)
	}
	// Sending the user's own chat message starts turn 1 with the active goal injected as a tail reminder.
	if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: "refactor auth and pass tests"}); err != nil {
		t.Fatalf("enqueue user message: %v", err)
	}
	g := waitGoal(t, e, ss.ID(), func(g *goals.Goal) bool { return g.Status == goals.StatusComplete })
	agentloop.WaitIdle(a, 2*time.Second)
	mu.Lock()
	req := seenReq
	mu.Unlock()
	if strings.Contains(req.System, "[Active autonomous goal]") {
		t.Fatalf("active goal reminder must not pollute req.System, got %q", req.System)
	}
	tail := ""
	if len(req.Messages) > 0 {
		tail = req.Messages[len(req.Messages)-1].Text()
	}
	if !strings.Contains(tail, "<system-reminder>") || !strings.Contains(tail, "[Active autonomous goal]") || !strings.Contains(tail, "refactor auth and pass tests") {
		t.Fatalf("expected active goal context in turn-1 tail reminder, got %q", tail)
	}
	if g.Summary != "shipped via @goal" {
		t.Fatalf("unexpected goal summary: %+v", g)
	}
}

func TestGoalToolsFollowSession(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	a, _ := e.agents.Create(agent.Spec{Name: "Ada"})
	ss, _ := a.Session()
	planner := kernel.Use[agentloop.ToolPlanner](e.h.Root(), agentloop.ToolPlannerKey)
	check := func(want int) {
		t.Helper()
		n := 0
		for _, schema := range planner.PlannedTools(a, ss, e.mock, "default", 128000) {
			if strings.HasPrefix(schema.Name, "goal_") {
				n++
			}
		}
		if n != want {
			t.Fatalf("offered %d goal tools, want %d", n, want)
		}
	}
	check(0)
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "ship report"}); err != nil {
		t.Fatal(err)
	}
	check(3)
	if err := e.goals.Clear(ss.ID(), "test"); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := a.Update(func(spec *agent.Spec) { spec.AlwaysLoad = []string{"goal_complete"} }); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := a.Update(func(spec *agent.Spec) { spec.ToolSearch = tools.DeferNever }); err != nil {
		t.Fatal(err)
	}
	check(3)
}

func TestGoalChecksPrecedeCommit(t *testing.T) {
	for _, tc := range []struct {
		name, completion string
		criteria         []string
		verify, want     string
	}{
		{"self check required", `{"summary":"done","completed_criteria":["deploy"],"verified":false}`, []string{"deploy"}, "check deployment", goals.StatusBlocked},
		{"partial checklist", `{"summary":"done","completed_criteria":["deploy"],"verified":true}`, []string{"deploy", "measure"}, "", goals.StatusBlocked},
		{"host evidence missing", `{"summary":"done","verified":true,"completed_criteria":["test:go test ./..."]}`, []string{"test:go test ./..."}, "", goals.StatusBlocked},
		{"all done", `{"summary":"done","verified":true,"completed_criteria":["deploy"]}`, []string{"deploy"}, "check deployment", goals.StatusComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := start(t, t.TempDir())
			t.Cleanup(e.h.Close)
			e.mock.Script = func(req llm.Request) (llm.Response, error) { return callResp("finish", "goal_complete", tc.completion) }
			a, _ := e.agents.Create(agent.Spec{Name: "Ada"})
			ss, _ := a.Session()
			if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "ship", MaxRounds: 2, Authorize: true, Criteria: tc.criteria, Verify: tc.verify}); err != nil {
				t.Fatal(err)
			}
			if !agentloop.WaitIdle(a, 5*time.Second) {
				t.Fatal("goal did not settle")
			}
			g, _ := e.goals.Get(ss.ID())
			if g.Status != tc.want {
				t.Fatalf("goal=%+v", g)
			}
			end, _ := ss.Last(session.TypeTurnEnd)
			for _, ev := range ss.Events() {
				var status goals.StatusData
				if ev.Type == goals.TypeStatus && ev.Decode(&status) == nil && status.Status == goals.StatusComplete && (ev.Seq < end.Seq || tc.want != goals.StatusComplete) {
					t.Fatalf("premature completion at %d", ev.Seq)
				}
			}
		})
	}
}
