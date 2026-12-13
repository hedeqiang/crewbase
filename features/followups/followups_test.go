package followups

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	h      *kernel.Host
	agents *agent.Registry
	sched  *schedule.Service
	s      *Service
	tools  *tools.Registry
	clk    *clock
}

func newEnv(t *testing.T, root string, clk *clock) *env {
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
	load(llm.Plugin, nil)
	load(mock.Plugin, map[string]any{"ids": []string{"m"}})
	load(router.Plugin, nil)
	load(agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"m/default"}})
	load(agentloop.Plugin, nil)
	load(kernel.Spec{Name: "test-schedule", Apply: func(c *kernel.Context) error {
		s, err := schedule.New(c, root, clk.now)
		if err != nil {
			return err
		}
		return c.Provide(schedule.ServiceKey, s)
	}}, nil)
	load(Plugin, nil)
	r := h.Root()
	e := &env{h: h, agents: kernel.Use[*agent.Registry](r, agent.ServiceKey), sched: kernel.Use[*schedule.Service](r, schedule.ServiceKey),
		s: kernel.Use[*Service](r, ServiceKey), tools: kernel.Use[*tools.Registry](r, tools.ServiceKey), clk: clk}
	e.s.now = clk.now
	return e
}

func (e *env) call(t *testing.T, a *agent.Agent, ss *session.Session, name, args string) tools.Result {
	t.Helper()
	exe := e.tools.Run(context.Background(), e.h.Root(), tools.Call{ID: "c" + name, Name: name, Agent: a.ID(), Session: ss, Args: json.RawMessage(args)})
	return exe.Result
}

func TestFollowupComesBack(t *testing.T) {
	root := t.TempDir()
	clk := &clock{t: time.Date(2026, 11, 15, 10, 0, 0, 0, time.Local)}
	e := newEnv(t, root, clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Ops"})
	ss, _ := a.Session()

	// bad requests
	for _, args := range []string{`{"note":"x"}`, `{"in":"20s","note":"x"}`, `{"in":"100d","note":"x"}`, `{"in":"20m"}`, `{"in":"20m","at":"09:00","note":"x"}`, `{"in":"soon","note":"x"}`} {
		if r := e.call(t, a, ss, "followup_set", args); !r.IsError {
			t.Fatalf("%s accepted: %s", args, r.Content)
		}
	}
	r := e.call(t, a, ss, "followup_set", `{"in":"20m","note":"check whether CI on PR #12 passed"}`)
	if r.IsError || !strings.Contains(r.Content, "10:20") {
		t.Fatalf("set: %+v", r)
	}
	e.call(t, a, ss, "followup_set", `{"at":"09:00","note":"morning standup notes"}`) // tomorrow 09:00
	if r := e.call(t, a, ss, "followup_list", `{}`); !strings.Contains(r.Content, "check whether CI") || !strings.Contains(r.Content, "2026-11-16 09:00") {
		t.Fatalf("list: %s", r.Content)
	}

	// not yet due
	clk.add(19 * time.Minute)
	e.sched.Tick(context.Background())
	if q := a.Queue(); len(q) != 0 {
		t.Fatalf("fired early: %+v", q)
	}
	// due: the note comes back in the same conversation, once
	a.Pause()
	clk.add(2 * time.Minute)
	e.sched.Tick(context.Background())
	e.sched.Tick(context.Background())
	q := a.Queue()
	if len(q) != 1 || q[0].Session != ss.ID() || q[0].From != "followup" || !strings.Contains(q[0].Text, "check whether CI on PR #12 passed") || !strings.HasPrefix(q[0].Tag, "followup:") {
		t.Fatalf("queue: %+v", q)
	}
	// the fired job is removed; the other stays
	deadline := time.Now().Add(2 * time.Second)
	for len(e.sched.List(Owner)) != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if fs := e.s.List(a.ID()); len(fs) != 1 || !strings.Contains(fs[0].Note, "standup") {
		t.Fatalf("pending after fire: %+v", fs)
	}

	// cancel, and only one's own
	other, _ := e.agents.Create(agent.Spec{Name: "Other"})
	id := e.s.List(a.ID())[0].ID
	if r := e.call(t, other, nil, "followup_cancel", `{"id":"`+id+`"}`); !r.IsError {
		t.Fatal("another agent cancelled it")
	}
	if r := e.call(t, a, ss, "followup_cancel", `{"id":"`+id+`"}`); r.IsError {
		t.Fatalf("cancel: %s", r.Content)
	}
	if len(e.s.List(a.ID())) != 0 {
		t.Fatal("not cancelled")
	}

	// a deleted agent's follow-ups go with it
	e.call(t, other, nil, "followup_set", `{"in":"1h","note":"x"}`)
	if err := e.agents.Delete(other.ID()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.sched.List(Owner)); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
}

func TestFollowupSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	clk := &clock{t: time.Date(2026, 11, 15, 10, 0, 0, 0, time.Local)}
	e := newEnv(t, root, clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Ops"})
	ss, _ := a.Session()
	e.call(t, a, ss, "followup_set", `{"in":"1h","note":"deploy finished?"}`)
	e.h.Close()

	e2 := newEnv(t, root, clk)
	a2, _ := e2.agents.Get(a.ID())
	a2.Pause()
	clk.add(61 * time.Minute)
	e2.sched.Tick(context.Background())
	if q := a2.Queue(); len(q) != 1 || !strings.Contains(q[0].Text, "deploy finished?") {
		t.Fatalf("after restart: %+v", q)
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]time.Duration{"20m": 20 * time.Minute, "2h30m": 150 * time.Minute, "1d": 24 * time.Hour, "1d12h": 36 * time.Hour} {
		if d, err := parseIn(in); err != nil || d != want {
			t.Errorf("%s = %v %v", in, d, err)
		}
	}
	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.Local)
	if at, _ := parseAt("09:00", now); at.Day() != 16 || at.Hour() != 9 {
		t.Errorf("past time today should be tomorrow: %v", at)
	}
	if at, _ := parseAt("11:30", now); at.Day() != 15 {
		t.Errorf("later today: %v", at)
	}
}

func TestMissedFollowupStaysInOriginalSession(t *testing.T) {
	root := t.TempDir()
	clk := &clock{t: time.Now()}
	e := newEnv(t, root, clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Ops"})
	a.Pause()
	ss, _ := a.Session()
	f, err := e.s.Set(a.ID(), ss.ID(), clk.now().Add(time.Hour), "private check")
	if err != nil {
		t.Fatal(err)
	}
	if r := e.call(t, a, nil, "followup_list", "{}"); strings.Contains(r.Content, "private check") {
		t.Fatal("cross-session read")
	}
	if r := e.call(t, a, nil, "followup_cancel", `{"id":"`+f.ID+`"}`); !r.IsError {
		t.Fatal("cross-session cancellation")
	}
	clk.add(3 * time.Hour)
	e.sched.Tick(t.Context())
	fs := e.s.List(a.ID())
	if len(fs) != 1 || fs[0].Miss == nil || len(a.Queue()) != 0 {
		t.Fatal(fs)
	}
	if err := e.sched.Resolve(t.Context(), f.ID, fs[0].Miss.Token, true); err != nil {
		t.Fatal(err)
	}
	if q := a.Queue(); len(q) != 1 || q[0].Mode != agent.ModeReadOnly || q[0].Session != ss.ID() {
		t.Fatal(q)
	}
	_, err = e.s.Set(a.ID(), "missing", clk.now().Add(time.Hour), "private check")
	if err == nil {
		t.Fatal("scheduled in a missing conversation")
	}
	if _, err = e.s.Set(a.ID(), ss.ID(), clk.now().Add(time.Hour), "private check"); err != nil {
		t.Fatal(err)
	}
	if err = ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true }); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Hour)
	e.sched.Tick(t.Context())
	fs = e.s.List(a.ID())
	if len(fs) != 1 || fs[0].ScheduleError == "" || len(a.Queue()) != 1 {
		t.Fatal(fs)
	}
}

func TestDelayedFollowupChecksAudienceAfterQueueAndAtDelivery(t *testing.T) {
	clk := &clock{t: time.Now().Truncate(time.Second)}
	e := newEnv(t, t.TempDir(), clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	b, _ := e.agents.Create(agent.Spec{Name: "Jo"})
	ss, err := e.agents.Sessions().Create(session.Meta{Kind: "channel", Agents: []string{a.ID(), b.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	a.Pause()
	for i := 1; i <= 2; i++ {
		if _, err := e.s.Set(a.ID(), ss.ID(), clk.now().Add(time.Duration(i)*time.Hour), "private check"); err != nil {
			t.Fatal(err)
		}
	}
	clk.add(time.Hour)
	e.sched.Tick(t.Context())
	if len(a.Queue()) != 1 || a.Queue()[0].Scope == "" {
		t.Fatal(a.Queue())
	}
	if err := ss.UpdateMeta(func(m *session.Meta) { m.Agents = []string{a.ID()} }); err != nil {
		t.Fatal(err)
	}
	if r := e.call(t, a, ss, "followup_list", "{}"); strings.Contains(r.Content, "private check") {
		t.Fatal(r)
	}
	clk.add(time.Hour)
	e.sched.Tick(t.Context())
	if f := e.s.List(a.ID()); len(f) != 1 || f[0].ScheduleError == "" || len(a.Queue()) != 1 {
		t.Fatal(f, a.Queue())
	}
	a.Resume()
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}
	if _, ok := ss.Last(session.TypeUserMessage); ok {
		t.Fatal("queued note entered the changed conversation")
	}
	if _, ok := ss.Last(session.TypeNotice); !ok {
		t.Fatal("missing rejection notice")
	}
}

func TestMissedFollowupRejectsAgentTeamMove(t *testing.T) {
	clk := &clock{t: time.Now().Truncate(time.Second)}
	e := newEnv(t, t.TempDir(), clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Kai", Team: "private"})
	a.Pause()
	f, err := e.s.Set(a.ID(), "", clk.now().Add(time.Hour), "internal")
	if err != nil || f.Session != a.Spec().Session {
		t.Fatal(f, err)
	}
	clk.add(2 * time.Hour)
	e.sched.Tick(t.Context())
	j, _ := e.sched.Get(f.ID)
	if j.Miss == nil {
		t.Fatal(j)
	}
	if err := a.Update(func(sp *agent.Spec) { sp.Team = "public" }); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resolve(t.Context(), j.ID, j.Miss.Token, true); err == nil || len(a.Queue()) != 0 {
		t.Fatal(err, a.Queue())
	}
}

func TestFailedFollowupShowsOriginalDeadlineUntilRemoved(t *testing.T) {
	clk := &clock{t: time.Now().Truncate(time.Second)}
	e := newEnv(t, t.TempDir(), clk)
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	a.Pause()
	due := clk.now().Add(time.Hour)
	f, err := e.s.Set(a.ID(), "", due, "check status")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(sp *agent.Spec) { sp.Team = "elsewhere" }); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Hour + 20*time.Second)
	e.sched.Tick(t.Context())
	got := e.s.List(a.ID())
	if len(got) != 1 || got[0].ScheduleError == "" || got[0].Miss != nil || !got[0].Due.Equal(due) {
		t.Fatal(got)
	}
	if err := e.s.Cancel(a.ID(), f.ID); err != nil || len(e.s.List(a.ID())) != 0 || len(a.Queue()) != 0 {
		t.Fatal(err)
	}
}
