package heartbeat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	"github.com/hedeqiang/crewbase/features/heartbeat"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/workitems"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type testEnv struct {
	h          *kernel.Host
	root       string
	agents     *agent.Registry
	svc        *heartbeat.Service
	notify     *notify.Service
	goals      *goals.Service
	working    *memory.Working
	gateway    *gateway.Gateway
	mock       *mock.Adapter
	desktopTok string
	mobileTok  string
}

func newTestEnv(t *testing.T, withAPI bool) *testEnv {
	t.Helper()
	root := t.TempDir() // Close the session writers before removing their directory.
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	const desktopTok = "desktop-token-0123456789abcdef0123456789"
	const mobileTok = "mobile-token-0123456789abcdef01234567890"

	specs := []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, nil},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil},
		{notify.Plugin, nil},
		{goals.Plugin, nil},
		{memory.WorkingPlugin, nil},
		{heartbeat.Plugin, map[string]any{"dir": root}},
	}
	if withAPI {
		specs = append(specs,
			struct {
				s   kernel.Spec
				cfg map[string]any
			}{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": desktopTok}},
			struct {
				s   kernel.Spec
				cfg map[string]any
			}{heartbeat.APIPlugin, nil},
		)
	}
	for _, x := range specs {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatalf("load %s: %v", x.s.Name, err)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	env := &testEnv{
		h:          h,
		root:       root,
		agents:     kernel.Use[*agent.Registry](r, agent.ServiceKey),
		svc:        kernel.Use[*heartbeat.Service](r, heartbeat.ServiceKey),
		notify:     kernel.Use[*notify.Service](r, notify.ServiceKey),
		goals:      kernel.Use[*goals.Service](r, goals.ServiceKey),
		working:    kernel.Use[*memory.Working](r, memory.WorkingKey),
		mock:       ad.(*mock.Adapter),
		desktopTok: desktopTok,
		mobileTok:  mobileTok,
	}
	if withAPI {
		env.gateway = kernel.Use[*gateway.Gateway](r, gateway.ServiceKey)
		env.gateway.AddToken(mobileTok, "mobile")
	}
	return env
}

func waitOutcome(t *testing.T, svc *heartbeat.Service, agentID string, want ...string) heartbeat.AgentStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, st := range svc.Statuses() {
			if st.Agent == agentID {
				for _, w := range want {
					if st.LastOutcome == w {
						return st
					}
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for agent %s outcome in %v (statuses=%+v)", agentID, want, svc.Statuses())
	return heartbeat.AgentStatus{}
}

func TestSmartGatingZeroLLMCost(t *testing.T) {
	env := newTestEnv(t, false)
	otto, err := env.agents.Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		calls.Add(1)
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "unexpected call")}, nil
	}

	// 1. No signals and no checklist -> skipped_idle with 0 LLM calls.
	res, err := env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != heartbeat.OutcomeSkippedIdle || calls.Load() != 0 {
		t.Fatalf("got outcome=%q calls=%d, want skipped_idle and 0 calls", res.Outcome, calls.Load())
	}

	// Add a checklist so signals exist for subsequent gating checks.
	cfg := env.svc.Config()
	cfg.Agents[otto.ID()] = heartbeat.AgentConfig{Checklist: "检查线上告警是否新增"}
	if _, err := env.svc.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}

	// 2. Quiet hours / DND -> skipped_quiet_hours with 0 LLM calls.
	env.notify.SetDoNotDisturb(time.Now().Add(time.Hour))
	if !env.notify.QuietNow() || !env.svc.QuietNow() {
		t.Fatal("expected QuietNow() to be true during DND")
	}
	res, err = env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != heartbeat.OutcomeSkippedQuietHours || calls.Load() != 0 {
		t.Fatalf("got outcome=%q calls=%d, want skipped_quiet_hours and 0 calls", res.Outcome, calls.Load())
	}
	env.notify.SetDoNotDisturb(time.Time{})

	// 3. Busy agent -> skipped_busy with 0 LLM calls.
	otto.SetStatus(agent.StatusRunning, "working")
	res, err = env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != heartbeat.OutcomeSkippedBusy || calls.Load() != 0 {
		t.Fatalf("got outcome=%q calls=%d, want skipped_busy and 0 calls", res.Outcome, calls.Load())
	}
	otto.SetStatus(agent.StatusIdle, "")

	// 4. Daily budget limit -> skipped_budget after hitting MaxNudgesPerDay.
	baseNow := time.Date(2026, 12, 6, 10, 0, 0, 0, time.Local)
	curNow := baseNow
	var nowMu sync.Mutex
	env.svc.SetClock(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	})

	cfg = env.svc.Config()
	cfg.MaxNudgesPerDay = 1
	if _, err := env.svc.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}

	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		calls.Add(1)
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "线上告警新增 2 条 502 错误，请尽快排查。")}, nil
	}
	res, err = env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil || res.Outcome != heartbeat.OutcomeTriggered {
		t.Fatalf("first pulse failed: res=%+v err=%v", res, err)
	}
	waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeNudged)
	agentloop.WaitIdle(otto, 2*time.Second)

	if env.svc.NudgesToday() != 1 || calls.Load() != 1 {
		t.Fatalf("nudgesToday=%d calls=%d, want 1 and 1", env.svc.NudgesToday(), calls.Load())
	}

	// Next automatic pulse on the same day must be suppressed by budget (0 extra LLM calls).
	res, err = env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != heartbeat.OutcomeSkippedBudget || calls.Load() != 1 {
		t.Fatalf("got outcome=%q calls=%d, want skipped_budget and 1 total call", res.Outcome, calls.Load())
	}

	// Advancing to the next day resets the daily budget.
	nowMu.Lock()
	curNow = baseNow.Add(24 * time.Hour)
	nowMu.Unlock()
	if env.svc.NudgesToday() != 0 {
		t.Fatalf("expected NudgesToday=0 next day, got %d", env.svc.NudgesToday())
	}
}

func TestNoNudgeSentinelStaysSilent(t *testing.T) {
	env := newTestEnv(t, false)
	otto, err := env.agents.Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := env.svc.Config()
	cfg.Agents[otto.ID()] = heartbeat.AgentConfig{Checklist: "检查构建状态"}
	if _, err := env.svc.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var sent []notify.Notification
	notify.Sent.Listen(env.h.Root(), func(n notify.Notification) {
		mu.Lock()
		sent = append(sent, n)
		mu.Unlock()
	})

	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "  no_nudge. ")}, nil
	}

	res, err := env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil || res.Outcome != heartbeat.OutcomeTriggered {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	st := waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeQuiet)
	agentloop.WaitIdle(otto, 2*time.Second)

	if st.LastOutcome != heartbeat.OutcomeQuiet {
		t.Fatalf("lastOutcome=%q, want quiet", st.LastOutcome)
	}
	if ns := env.svc.Nudges(); len(ns) != 0 {
		t.Fatalf("expected 0 nudges for NO_NUDGE, got %+v", ns)
	}
	mu.Lock()
	sentCount := len(sent)
	mu.Unlock()
	if sentCount != 0 {
		t.Fatalf("expected 0 notifications for NO_NUDGE, got %d", sentCount)
	}
}

func TestSignalsReadOnlyNudgeAckSnoozeAndDismissFeedback(t *testing.T) {
	env := newTestEnv(t, false)
	otto, err := env.agents.Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}

	baseNow := time.Date(2026, 12, 6, 14, 0, 0, 0, time.Local)
	curNow := baseNow
	var nowMu sync.Mutex
	env.svc.SetClock(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	})

	// Signal 1: Stale & unchecked working task.
	if _, err := env.working.WriteTask(otto, "release-check", "# 发布检查\n- [ ] 确认灰度指标\n- [ ] 验证回滚脚本", false); err != nil {
		t.Fatal(err)
	}
	oldTime := baseNow.Add(-5 * time.Hour)
	taskFile := filepath.Join(otto.Home(), "tasks", "release-check.md")
	if err := os.Chtimes(taskFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// Signal 2: Unauthorised / waiting-reauth goal on Otto's session.
	if _, err := env.goals.Set(otto.Spec().Session, goals.SetOptions{
		Objective: "完成 Q4 账单对账",
		Agent:     otto.ID(),
		Authorize: false,
	}); err != nil {
		t.Fatal(err)
	}

	// Register a tool to verify the turn enforces agent.ModeReadOnly.
	var mu sync.Mutex
	var toolModes []string
	var prompts []string
	var sent []notify.Notification
	tools.OnCall.Listen(env.h.Root(), func(c tools.Call) {
		mu.Lock()
		toolModes = append(toolModes, c.Mode)
		mu.Unlock()
	})
	notify.Sent.Listen(env.h.Root(), func(n notify.Notification) {
		mu.Lock()
		sent = append(sent, n)
		mu.Unlock()
	})
	kernel.Use[*tools.Registry](env.h.Root(), tools.ServiceKey).Register(env.h.Root(), &tools.Tool{
		Name: "inspect_status",
		Execute: func(context.Context, tools.Call) (tools.Result, error) {
			return tools.Text("status=needs-review"), nil
		},
	})

	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == llm.RoleUser {
			mu.Lock()
			prompts = append(prompts, last.Text())
			mu.Unlock()
		}
		if last.Role == llm.RoleTool {
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Q4 账单对账目标尚未授权继续，且发布检查还有 2 项未勾选。\n建议先确认灰度指标并重新授权目标。")}, nil
		}
		return llm.Response{Message: llm.Message{
			Role: llm.RoleAssistant,
			Parts: []llm.Part{{
				Type:     "tool_call",
				ToolCall: &llm.ToolCall{ID: "c1", Name: "inspect_status", Args: []byte("{}")},
			}},
		}}, nil
	}

	res, err := env.svc.PulseAuto(context.Background(), otto.ID())
	if err != nil || res.Outcome != heartbeat.OutcomeTriggered {
		t.Fatalf("pulse failed: res=%+v err=%v", res, err)
	}
	if len(res.Signals) < 2 {
		t.Fatalf("expected >=2 signals (task + goal), got %v", res.Signals)
	}

	waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeNudged)
	agentloop.WaitIdle(otto, 2*time.Second)

	mu.Lock()
	modesCopy := append([]string(nil), toolModes...)
	sentCopy := append([]notify.Notification(nil), sent...)
	mu.Unlock()

	if len(modesCopy) == 0 || modesCopy[0] != agent.ModeReadOnly {
		t.Fatalf("heartbeat turn must run read-only, got tool modes %v", modesCopy)
	}
	if len(sentCopy) != 1 || sentCopy[0].Kind != notify.KindRoutine || sentCopy[0].Agent != otto.ID() {
		t.Fatalf("unexpected notifications: %+v", sentCopy)
	}

	nudges := env.svc.Nudges()
	if len(nudges) != 1 {
		t.Fatalf("expected 1 nudge, got %+v", nudges)
	}
	n := nudges[0]
	if n.Status != heartbeat.NudgeUnread || n.Session != otto.Spec().Session || len(n.Signals) < 2 {
		t.Fatalf("unexpected nudge: %+v", n)
	}

	// Ack: seen
	seenNudge, err := env.svc.AckNudge(n.ID, "seen", 0)
	if err != nil || seenNudge.Status != heartbeat.NudgeSeen {
		t.Fatalf("seen ack failed: %+v err=%v", seenNudge, err)
	}

	// Ack: snooze 30 minutes -> Tick before due stays snoozed -> Tick after due wakes back to unread & notifies.
	snoozed, err := env.svc.AckNudge(n.ID, "snooze", 30)
	if err != nil || snoozed.Status != heartbeat.NudgeSnoozed || snoozed.SnoozeUntil == nil {
		t.Fatalf("snooze ack failed: %+v err=%v", snoozed, err)
	}
	if woken := env.svc.WakeSnoozed(); len(woken) != 0 {
		t.Fatalf("should not wake early: %+v", woken)
	}
	nowMu.Lock()
	curNow = baseNow.Add(31 * time.Minute)
	nowMu.Unlock()
	woken := env.svc.WakeSnoozed()
	if len(woken) != 1 || woken[0].ID != n.ID || woken[0].Status != heartbeat.NudgeUnread {
		t.Fatalf("expected snoozed nudge to wake to unread, got %+v", woken)
	}
	mu.Lock()
	notifAfterWake := len(sent)
	mu.Unlock()
	if notifAfterWake != 2 {
		t.Fatalf("expected notification on snooze wake, got total %d", notifAfterWake)
	}

	// Ack: dismiss -> subsequent pulse prompt must include the dismissed title as anti-spam context.
	dismissed, err := env.svc.AckNudge(n.ID, "dismiss", 0)
	if err != nil || dismissed.Status != heartbeat.NudgeDismissed {
		t.Fatalf("dismiss ack failed: %+v err=%v", dismissed, err)
	}

	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == llm.RoleUser {
			mu.Lock()
			prompts = append(prompts, last.Text())
			mu.Unlock()
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NO_NUDGE")}, nil
	}

	if _, err := env.svc.PulseAuto(context.Background(), otto.ID()); err != nil {
		t.Fatal(err)
	}
	waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeQuiet)
	agentloop.WaitIdle(otto, 2*time.Second)

	mu.Lock()
	lastPrompt := prompts[len(prompts)-1]
	mu.Unlock()
	if !strings.Contains(lastPrompt, "Recently dismissed reminders") || !strings.Contains(lastPrompt, n.Title) {
		t.Fatalf("dismissed title not fed back into subsequent prompt:\n%s", lastPrompt)
	}
}

func TestHeartbeatAPIRoutesAndPersistence(t *testing.T) {
	env := newTestEnv(t, true)
	otto, err := env.agents.Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, rdr)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		env.gateway.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/heartbeat allowed for mobile and returns expected shape.
	rec := doReq("GET", "/api/heartbeat", env.mobileTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/heartbeat mobile: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var hbResp struct {
		Config      heartbeat.Config        `json:"config"`
		Agents      []heartbeat.AgentStatus `json:"agents"`
		Nudges      []heartbeat.Nudge       `json:"nudges"`
		Unread      int                     `json:"unread"`
		NudgesToday int                     `json:"nudgesToday"`
		QuietNow    bool                    `json:"quietNow"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hbResp); err != nil {
		t.Fatal(err)
	}
	if !hbResp.Config.Enabled || hbResp.Config.DefaultIntervalMin != 60 || len(hbResp.Agents) != 1 || hbResp.Agents[0].Agent != otto.ID() {
		t.Fatalf("unexpected GET /api/heartbeat: %+v", hbResp)
	}

	// 2. PUT /api/heartbeat blocked for mobile (desktop only).
	rec = doReq("PUT", "/api/heartbeat", env.mobileTok, heartbeat.DefaultConfig())
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT /api/heartbeat mobile should be 403, got %d", rec.Code)
	}

	// 3. PUT /api/heartbeat validates bounds.
	badCfg := heartbeat.DefaultConfig()
	badCfg.DefaultIntervalMin = 5
	rec = doReq("PUT", "/api/heartbeat", env.desktopTok, badCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid defaultIntervalMin should be 400, got %d (%s)", rec.Code, rec.Body.String())
	}
	badCfg = heartbeat.DefaultConfig()
	badCfg.MaxNudgesPerDay = 99
	rec = doReq("PUT", "/api/heartbeat", env.desktopTok, badCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid maxNudgesPerDay should be 400, got %d", rec.Code)
	}
	badCfg = heartbeat.DefaultConfig()
	badCfg.Agents[otto.ID()] = heartbeat.AgentConfig{IntervalMin: 10}
	rec = doReq("PUT", "/api/heartbeat", env.desktopTok, badCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid agent intervalMin should be 400, got %d", rec.Code)
	}

	// 4. Valid PUT /api/heartbeat persists heartbeat.json atomically.
	goodCfg := heartbeat.DefaultConfig()
	goodCfg.DefaultIntervalMin = 30
	goodCfg.MaxNudgesPerDay = 10
	goodCfg.Agents[otto.ID()] = heartbeat.AgentConfig{IntervalMin: 15, Checklist: "留意重要依赖 PR"}
	rec = doReq("PUT", "/api/heartbeat", env.desktopTok, goodCfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid config failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(env.root, "heartbeat.json")); err != nil {
		t.Fatalf("expected heartbeat.json persisted: %v", err)
	}

	// 5. POST /api/heartbeat/{agent}/pulse blocked for mobile, allowed for desktop (even during DND).
	rec = doReq("POST", "/api/heartbeat/"+otto.ID()+"/pulse", env.mobileTok, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST pulse mobile should be 403, got %d", rec.Code)
	}

	env.notify.SetDoNotDisturb(time.Now().Add(time.Hour))
	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "依赖 PR #42 已经通过 CI，可以合并了。")}, nil
	}
	rec = doReq("POST", "/api/heartbeat/"+otto.ID()+"/pulse", env.desktopTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST pulse desktop failed: %d %s", rec.Code, rec.Body.String())
	}
	var pulseResp struct {
		OK      bool     `json:"ok"`
		Outcome string   `json:"outcome"`
		Signals []string `json:"signals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pulseResp); err != nil {
		t.Fatal(err)
	}
	if !pulseResp.OK || pulseResp.Outcome != heartbeat.OutcomeTriggered || len(pulseResp.Signals) == 0 {
		t.Fatalf("unexpected pulse response: %+v", pulseResp)
	}
	waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeNudged)
	agentloop.WaitIdle(otto, 2*time.Second)

	// 6. GET /api/nudges (mobile allowed) returns the new unread nudge.
	rec = doReq("GET", "/api/nudges", env.mobileTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/nudges failed: %d %s", rec.Code, rec.Body.String())
	}
	var nudgesResp struct {
		Nudges []heartbeat.Nudge `json:"nudges"`
		Unread int               `json:"unread"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nudgesResp); err != nil {
		t.Fatal(err)
	}
	if len(nudgesResp.Nudges) != 1 || nudgesResp.Unread != 1 {
		t.Fatalf("unexpected GET /api/nudges: %+v", nudgesResp)
	}
	nid := nudgesResp.Nudges[0].ID

	// 7. POST /api/nudges/{id}/ack (mobile allowed) validates and updates status.
	rec = doReq("POST", "/api/nudges/"+nid+"/ack", env.mobileTok, map[string]any{"action": "bogus"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid ack action should be 400, got %d", rec.Code)
	}
	rec = doReq("POST", "/api/nudges/nonexistent/ack", env.mobileTok, map[string]any{"action": "seen"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown nudge ack should be 404, got %d", rec.Code)
	}
	rec = doReq("POST", "/api/nudges/"+nid+"/ack", env.mobileTok, map[string]any{"action": "acted"})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid ack failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq("GET", "/api/nudges", env.mobileTok, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &nudgesResp); err != nil {
		t.Fatal(err)
	}
	if nudgesResp.Unread != 0 || nudgesResp.Nudges[0].Status != heartbeat.NudgeActed {
		t.Fatalf("expected acted + 0 unread, got %+v", nudgesResp)
	}
	if _, err := os.Stat(filepath.Join(env.root, "nudges.json")); err != nil {
		t.Fatalf("expected nudges.json persisted: %v", err)
	}
}

func TestTickSchedulePendingApprovalAndReload(t *testing.T) {
	env := newTestEnv(t, false)
	otto, err := env.agents.Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}

	baseNow := time.Date(2026, 12, 6, 9, 0, 0, 0, time.Local)
	curNow := baseNow
	var nowMu sync.Mutex
	env.svc.SetClock(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	})

	// Configure a 15-minute interval for Otto so nextPulse is initialized cleanly.
	cfg := env.svc.Config()
	cfg.DefaultIntervalMin = 15
	if _, err := env.svc.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}

	// Simulate a pending approval belonging to Otto.
	inbox := kernel.Use[*approval.Inbox](env.h.Root(), approval.InboxKey)
	apCtx, apCancel := context.WithCancel(context.Background())
	defer apCancel()
	apDone := make(chan struct{})
	go func() {
		defer close(apDone)
		inbox.Respond(apCtx, approval.Request{
			CallID:  "call-1",
			Session: otto.Spec().Session,
			Agent:   otto.ID(),
			Tool:    "shell_exec",
			Summary: "部署新版本到预发环境",
			Asked:   baseNow,
		})
	}()
	deadline := time.Now().Add(time.Second)
	for len(inbox.Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "有一项预发环境部署审批仍在等待你确认。")}, nil
	}

	// Advance clock past 15m + max stagger so Tick() fires Otto's automatic pulse.
	nowMu.Lock()
	curNow = baseNow.Add(20 * time.Minute)
	nowMu.Unlock()

	env.svc.Tick(context.Background())
	waitOutcome(t, env.svc, otto.ID(), heartbeat.OutcomeNudged)
	agentloop.WaitIdle(otto, 2*time.Second)

	apCancel()
	<-apDone

	nudges := env.svc.Nudges()
	if len(nudges) != 1 || len(nudges[0].Signals) == 0 || !strings.Contains(nudges[0].Signals[0], "Pending approval") {
		t.Fatalf("expected pending approval signal on nudge, got %+v", nudges)
	}

	// Reload from the same root directory on a fresh kernel.Host to verify atomic persistence.
	h2 := kernel.NewHost(nil)
	defer h2.Close()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(env.root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": env.root, "defaultModels": []string{"mock/default"}}},
		{heartbeat.Plugin, map[string]any{"dir": env.root}},
	} {
		if _, err := h2.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatalf("reload %s: %v", x.s.Name, err)
		}
	}
	svc2 := kernel.Use[*heartbeat.Service](h2.Root(), heartbeat.ServiceKey)
	if got := svc2.Config(); got.DefaultIntervalMin != 15 {
		t.Fatalf("reloaded config mismatch: %+v", got)
	}
	if got := svc2.Nudges(); len(got) != 1 || got[0].ID != nudges[0].ID {
		t.Fatalf("reloaded nudges mismatch: %+v", got)
	}
}

func TestPersonalBriefAndFollowup(t *testing.T) {
	e := newTestEnv(t, true)
	if _, err := e.h.Load(workitems.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	a, err := e.agents.Create(agent.Spec{Name: "Mine", Kind: agent.KindAssistant})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	ss.MustAppend("board/task", a.ID(), map[string]string{"id": "1", "title": "private", "status": "blocked"})
	check := func(day, hour, min, want int) {
		t.Helper()
		now := time.Date(2026, 12, day, hour, min, 0, 0, time.Local)
		e.svc.SetClock(func() time.Time { return now })
		e.svc.CheckBrief(t.Context(), a)
		if ns := e.svc.Nudges(); len(ns) != want {
			t.Fatalf("%v got %+v want %d", now, ns, want)
		}
	}
	check(1, 8, 55, 0)
	e.notify.SetDoNotDisturb(time.Now().Add(time.Hour))
	check(1, 9, 0, 0)
	e.notify.SetDoNotDisturb(time.Time{})
	check(1, 9, 6, 1)
	if n := e.svc.Nudges()[0]; n.Source != "daily:2026-12-01" || n.Body != "异常或受阻 1 项" {
		t.Fatal(n)
	}
	e.h.Unload(heartbeat.Plugin.Name)
	if _, err := e.h.Load(heartbeat.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": e.root}}); err != nil {
		t.Fatal(err)
	}
	e.svc = kernel.Use[*heartbeat.Service](e.h.Root(), heartbeat.ServiceKey)
	check(1, 10, 0, 1)
	check(2, 10, 0, 1)
	ss.MustAppend("board/task", a.ID(), map[string]string{"id": "2", "title": "private2", "status": "blocked"})
	check(2, 10, 6, 2)
	ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{Name: "old_tool"})
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "current"})
	ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{Name: "my_work", Content: "private-output"})
	ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{Name: "read_file", IsError: true})
	ss.MustAppend(session.TypeToolResult, "other", llm.ToolResult{Name: "other_tool"})
	ev := agentloop.TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: agent.Input{ID: "current", Tag: "followup:x", Scope: e.agents.ConversationScope(a.ID(), ss.ID())}, TurnEnd: agentloop.TurnEnd{Status: "completed"}, Text: "checked"}
	for range 2 {
		agentloop.TurnEnded.Emit(kernel.For(e.h, a.ID()), ev)
	}
	if ns := e.svc.Nudges(); len(ns) != 3 {
		t.Fatal(ns)
	}
	got := e.svc.Nudges()[0].Body
	if e.svc.Nudges()[0].Title != "跟进待核实" || strings.Contains(got, "checked") {
		t.Fatal("unverified answer in notification", got)
	}
	if !strings.HasPrefix(got, "本轮工具回执 · read_file #") || !strings.Contains(got, "（失败）、my_work #") || strings.Contains(got, "_tool") || strings.Contains(got, "private-output") {
		t.Fatal(got)
	}
	// An earlier failure must not be hidden by the three-entry preview.
	for range 3 {
		ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{Name: "my_work"})
	}
	ev.Input.Tag = "followup:more"
	agentloop.TurnEnded.Emit(kernel.For(e.h, a.ID()), ev)
	if n := e.svc.Nudges()[0]; n.Title != "跟进待核实" || !strings.Contains(n.Body, "共 5 条，失败 1 条") {
		t.Fatal(n)
	}
	ev.Input.ID, ev.Input.Tag = "empty", "followup:y"
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: ev.Input.ID})
	agentloop.TurnEnded.Emit(kernel.For(e.h, a.ID()), ev)
	if got := e.svc.Nudges()[0].Body; got != "本轮工具回执 · 无，未取得新的工具证据\nchecked" {
		t.Fatal(got)
	}
	ev.Input.ID, ev.Input.Tag = "no-log", "followup:z"
	agentloop.TurnEnded.Emit(kernel.For(e.h, a.ID()), ev)
	if got := e.svc.Nudges()[0].Body; !strings.Contains(got, "无法核对") {
		t.Fatal(got)
	}
}
