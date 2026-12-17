package primary

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestMatchRespectsAccessSkillLoadAndHistory(t *testing.T) {
	roster := []Worker{
		{ID: "denied", Role: "data", Score: 20},
		{ID: "busy", Role: "data", Allowed: true, Busy: true, Score: 20},
		{ID: "paused", Role: "data", Allowed: true, Paused: true, Score: 20},
		{ID: "analyst", Role: "数据", Allowed: true},
		{ID: "preferred", Role: "统计", Allowed: true, Score: 4},
		{ID: "expert", Skills: []string{"sheet-helper"}, Allowed: true},
	}
	if got := choose("分析数据", roster, nil); got != "preferred" {
		t.Fatal(got)
	}
	if got := choose("分析数据", roster, map[string]bool{"preferred": true}); got != "analyst" {
		t.Fatal(got)
	}
	if got := choose("use sheet-helper", roster, nil); got != "expert" {
		t.Fatal(got)
	}
	if got := choose("translate a poem", roster, nil); got != "" {
		t.Fatal("expected temporary", got)
	}
}

func TestSettingsAndAtomicUpdate(t *testing.T) {
	s := &Service{path: filepath.Join(t.TempDir(), "state")}
	for _, v := range []Settings{{Parallel: 4}, {Parallel: 0}, {Parallel: 2, Hour: 24}, {Parallel: 2, TokenLimit: -1}} {
		if _, err := s.update(action{Action: "settings", Settings: v}); err == nil {
			t.Fatal("accepted invalid settings", v)
		}
	}
	if err := s.change(func(d *state) error {
		d.Settings = Settings{Parallel: 1, TokenLimit: 42}
		d.Usage.Tokens = 42
		d.Grants["a"] = "old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !exhausted(s.snapshot()) {
		t.Fatal("limit not enforced")
	}
	_ = s.change(func(d *state) error { d.Grants["a"] = "new"; return errors.New("cancel") })
	if s.snapshot().Grants["a"] != "old" {
		t.Fatal("failed write became visible")
	}
	s.data.Usage.Day = "yesterday"
	if exhausted(s.snapshot()) {
		t.Fatal("no daily reset")
	}
	if err := s.record(Job{ID: "one", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(action{Action: "rate", ID: "one", Rating: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.record(Job{ID: "one", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	if s.snapshot().Jobs[0].Rating != 1 {
		t.Fatal("update clobbered owner feedback")
	}
}

func TestGroupChecksAndOverview(t *testing.T) {
	if !groupTask(assignment{Checks: []string{"answer:hello", "json:field"}}) || groupTask(assignment{Write: true}) {
		t.Fatal("wrong group policy")
	}
	for _, bad := range []string{"tool:x", "file:secret", "test:echo hello", "answer", " unknown"} {
		if groupTask(assignment{Checks: []string{"answer:ok", bad}}) {
			t.Fatal(bad)
		}
	}
	s := &Service{data: state{Jobs: []Job{{Session: "a", Title: "private", Step: "alpha", Status: "completed"}, {Session: "b", Step: "beta"}}}}
	if got := s.groupDigest("a"); got != `[{"step":"alpha","status":"completed","reviewed":false}]` {
		t.Fatal(got)
	}
	if got := s.groupDigest("c"); got != "[]" {
		t.Fatal(got)
	}
}

func openTestPrimary(t *testing.T, root string) *Service {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, spec := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, llm.Plugin, agent.Plugin} {
		var opt kernel.LoadOptions
		if spec.Name == agent.Plugin.Name {
			opt.Config = map[string]any{"root": root}
		}
		if _, err := h.Load(spec, opt); err != nil {
			t.Fatal(err)
		}
	}
	reg := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	owner, ok := reg.Get("lead")
	if !ok {
		var err error
		owner, err = reg.Create(agent.Spec{Name: "Lead", Primary: true, Owner: "owner"})
		if err != nil {
			t.Fatal(err)
		}
	}
	return &Service{c: h.Root(), reg: reg, a: owner, path: filepath.Join(root, "primary.json")}
}

func TestCoordinateValidatesEntirePlanBeforeDispatch(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, err := s.reg.Sessions().Get(s.a.Spec().Session)
	if err != nil {
		t.Fatal(err)
	}
	s.current = agent.Input{ID: "request", Agent: s.a.ID(), Session: ss.ID(), Personal: s.a.PersonalAudience("desktop", "owner")}
	s.a.SetCurrent(s.current.ID, func() {})
	defer s.a.SetCurrent("", nil)
	for _, check := range []string{"unknown:foo", "test: ", "file:../outside"} {
		call := tools.Call{Agent: s.a.ID(), Session: ss, Args: []byte(`{"tasks":[
			{"id":"first","task":"create report","write":true},
			{"id":"second","task":"verify report","after":["first"],"checks":["` + check + `"]}
		]}`)}
		result, err := s.coordinate(t.Context(), call)
		if err != nil || !result.IsError || !strings.Contains(result.Content, "task 2") || len(s.snapshot().Jobs) != 0 {
			t.Fatalf("invalid check %q should reject the whole plan before recording or running work: %+v, %v", check, result, err)
		}
	}
}

func TestTeamRoundTripRequiresFreshGrant(t *testing.T) {
	root := t.TempDir()
	s := openTestPrimary(t, root)
	a, err := s.reg.Create(agent.Spec{Name: "Worker", Team: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	grant := action{Action: "grant", ID: a.ID(), Enabled: true}
	if _, err := s.update(grant); err != nil {
		t.Fatal(err)
	}
	original := s.snapshot()
	if !s.allowed(a.Spec(), original) {
		t.Fatal("missing initial grant")
	}
	for _, team := range []string{"ops", "billing"} {
		if err := a.Update(func(sp *agent.Spec) { sp.Team = team }); err != nil {
			t.Fatal(err)
		}
		if s.allowed(a.Spec(), original) {
			t.Fatalf("stale grant in %s", team)
		}
	}
	reloaded := openTestPrimary(t, root)
	w, ok := reloaded.reg.Get(a.ID())
	if !ok || reloaded.allowed(w.Spec(), original) {
		t.Fatal("stale grant after restart")
	}
	if _, err := reloaded.update(grant); err != nil || !reloaded.allowed(w.Spec(), reloaded.snapshot()) {
		t.Fatal("re-authorization failed", err)
	}
}
