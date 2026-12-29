package primary

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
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
	roles := []Worker{{ID: "dev", Role: "Go engineer", Allowed: true, Score: 6}, {ID: "art", Role: "Designer", Allowed: true}}
	if got := choose("latest logo design", roles, nil); got != "art" {
		t.Fatalf("matched a partial word: %s", got)
	}
	if got := choose("修正Go代码", roles, nil); got != "dev" {
		t.Fatalf("mixed language task: %s", got)
	}
	if got := choose("translate a poem", roster, nil); got != "" {
		t.Fatal("expected temporary", got)
	}
}

func TestSettingsAndAtomicUpdate(t *testing.T) {
	s := &Service{path: filepath.Join(t.TempDir(), "state")}
	for _, v := range []Settings{{Parallel: 9}, {Parallel: 0}, {Parallel: 2, Hour: 24}, {Parallel: 2, TokenLimit: -1}} {
		if err := s.SetSettings(v); err == nil {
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
		if spec.Name == session.Plugin.Name {
			opt.Config = map[string]any{"dir": filepath.Join(root, "sessions")}
		}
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

func TestOverviewUsesSameRecentFeedbackAsDispatch(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	a, err := s.reg.Create(agent.Spec{Name: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 11 {
		job := Job{ID: session.NewID("job"), Step: strconv.Itoa(i), Agent: a.ID(), Identity: identity(a.Spec()), Status: "completed"}
		if i == 0 {
			job.Rating = -1
		}
		s.data.Jobs = append(s.data.Jobs, job)
	}
	v := s.Overview(true)
	if len(v.Workers) != 1 || v.Workers[0].Score != 10 || v.Jobs[0].Step != "10" || s.snapshot().Jobs[0].Step != "0" {
		t.Fatalf("inconsistent roster or history: %+v", v)
	}
}

type scriptedWorker struct {
	run func(subagent.Request) subagent.Result
}

func (*scriptedWorker) Name() string { return "local" }
func (w *scriptedWorker) Spawn(_ context.Context, req subagent.Request) (subagent.Result, error) {
	return w.run(req), nil
}

func TestUnacceptedWorkNeverReachesDependentSteps(t *testing.T) {
	for _, tc := range []struct {
		name           string
		write          bool
		calls          int
		status, review string
	}{
		{"write", true, 2, "blocked", "blocked"},
		{"bad verdict", false, 2, "blocked", "blocked"},
		{"retry failed", false, 3, "failed", ""},
		{"revoked during work", false, 1, "blocked", ""},
		{"revoked during review", false, 2, "blocked", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTestPrimary(t, t.TempDir())
			ss, err := s.a.Session()
			if err != nil {
				t.Fatal(err)
			}
			s.current = agent.Input{ID: "request", Agent: s.a.ID(), Session: ss.ID(), Personal: s.a.PersonalAudience("desktop", "owner")}
			s.a.SetCurrent(s.current.ID, func() {})
			defer s.a.SetCurrent("", nil)
			s.data.Settings = Settings{Parallel: 2, Review: true}
			s.children = subagent.NewService(subagent.Limits{})
			calls := 0
			allowed := true
			worker := &scriptedWorker{run: func(req subagent.Request) subagent.Result {
				calls++
				switch calls {
				case 1:
					allowed = tc.name != "revoked during work"
					return subagent.Result{Output: "unapproved content", ChildSession: "first", Handoff: &subagent.Handoff{Evidence: []string{"tool#1"}}}
				case 2:
					verdict := "REVISE correct the total"
					if tc.name == "bad verdict" {
						verdict = "REVISED accidentally"
					}
					if tc.name == "revoked during review" {
						allowed = false
						verdict = "PASS"
					}
					return subagent.Result{Output: verdict}
				default:
					return subagent.Result{StopReason: subagent.StopFailed, Diagnostic: "retry failed"}
				}
			}}
			if err := s.children.Register(s.c, worker); err != nil {
				t.Fatal(err)
			}
			args, _ := json.Marshal(map[string]any{"tasks": []assignment{{ID: "a", Task: "sum", Write: tc.write}, {ID: "b", Task: "format", After: []string{"a"}}}})
			result, err := s.coordinate(t.Context(), tools.Call{Agent: s.a.ID(), Session: ss, Args: args, CheckAccess: func() bool { return allowed }})
			jobs := s.snapshot().Jobs
			if err != nil || !result.IsError || calls != tc.calls || strings.Contains(result.Content, "unapproved content") || len(jobs) != 2 || jobs[1].Attempts != 0 || jobs[1].Status != "blocked" || jobs[0].Status != tc.status || jobs[0].ReviewOutcome != tc.review {
				t.Fatalf("calls %d: %+v, %+v, %v", calls, jobs, result, err)
			}
			if tc.name == "retry failed" && (len(jobs[0].Evidence) > 0 || jobs[0].ChildSession != "" || jobs[0].Reviewed) {
				t.Fatalf("stale evidence after failed retry: %+v", jobs[0])
			}
		})
	}
}

func newTestPrimaryHost(t *testing.T, root string) *Service {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, spec := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, llm.Plugin, agent.Plugin, subagent.Plugin, Plugin} {
		var opt kernel.LoadOptions
		if spec.Name == session.Plugin.Name {
			opt.Config = map[string]any{"dir": filepath.Join(root, "sessions")}
		}
		if spec.Name == agent.Plugin.Name {
			opt.Config = map[string]any{"root": root}
		}
		if _, err := h.Load(spec, opt); err != nil {
			t.Fatal(err)
		}
	}
	return kernel.Use[*Service](h.Root(), Key)
}

func TestPrimaryDefaultsToHostAndMigratesLegacyAssistant(t *testing.T) {
	newHost := func(root string) *Service { return newTestPrimaryHost(t, root) }
	// 1. Fresh installation defaults to ModeHost, AllTeams=true, Review=false, and preloads delegate + crewbase.
	freshRoot := t.TempDir()
	fresh := newHost(freshRoot)
	if fresh.Assistant().Mode() != agent.ModeHost {
		t.Fatalf("expected fresh primary in ModeHost, got %s", fresh.Assistant().Mode())
	}
	st := fresh.CurrentSettings()
	if st.Review || !st.AllTeams || st.Parallel != 4 {
		t.Fatalf("unexpected fresh settings: %+v", st)
	}
	// Cross-team worker is immediately allowed without manual per-agent grant.
	cross, err := fresh.reg.Create(agent.Spec{Name: "OpsBot", Team: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.allowed(cross.Spec(), fresh.snapshot()) {
		t.Fatal("expected cross-team specialist to be allowed by default")
	}

	// 2. Legacy sandboxed primary retains its grants, review and parallelism.
	legacyRoot := t.TempDir()
	{
		h := kernel.NewHost(nil)
		for _, spec := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, llm.Plugin, agent.Plugin} {
			var opt kernel.LoadOptions
			if spec.Name == session.Plugin.Name {
				opt.Config = map[string]any{"dir": filepath.Join(legacyRoot, "sessions")}
			}
			if spec.Name == agent.Plugin.Name {
				opt.Config = map[string]any{"root": legacyRoot}
			}
			if _, err := h.Load(spec, opt); err != nil {
				t.Fatal(err)
			}
		}
		reg := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
		if _, err := reg.Create(agent.Spec{
			Name: "搭档", IDHint: "primary", Primary: true, Owner: "owner",
			Role: legacyPrimaryRole, Mode: agent.ModeSandbox, AlwaysLoad: []string{"coordinate", "primary_overview"},
			Instructions: legacyPrimaryInstructions,
		}); err != nil {
			t.Fatal(err)
		}
		h.Close()
	}

	if fresh.Assistant().Spec().Role != defaultPrimaryRole {
		t.Fatalf("unexpected fresh primary role: %q", fresh.Assistant().Spec().Role)
	}
	upgraded := newHost(legacyRoot)
	if upgraded.Assistant().Spec().Role != defaultPrimaryRole {
		t.Fatalf("legacy primary role was not upgraded: %q", upgraded.Assistant().Spec().Role)
	}
	if upgraded.Assistant().Mode() != agent.ModeSandbox || upgraded.CurrentSettings().AllTeams || !upgraded.CurrentSettings().Review || !upgraded.CurrentSettings().RestrictPrivateDM {
		t.Fatalf("legacy policy changed: %s %+v", upgraded.Assistant().Mode(), upgraded.CurrentSettings())
	}
	if strings.Contains(upgraded.Assistant().Instructions(), "Ask before any action requiring permission") {
		t.Fatalf("legacy conservative instructions were not upgraded: %s", upgraded.Assistant().Instructions())
	}
	st.AllTeams = false
	if err := fresh.SetSettings(st); err != nil {
		t.Fatal(err)
	}
	if again := newHost(freshRoot); again.CurrentSettings().AllTeams {
		t.Fatal("allTeams was re-enabled after restart")
	}
	if err := upgraded.Assistant().Update(func(sp *agent.Spec) { sp.Mode = agent.ModeSandbox }); err != nil {
		t.Fatal(err)
	}
	restarted := newHost(legacyRoot)
	if restarted.Assistant().Mode() != agent.ModeSandbox {
		t.Fatalf("manual sandbox choice overwritten after migration: %s", restarted.Assistant().Mode())
	}
}

func TestPrivateDMTurnAndDetachedAuthorization(t *testing.T) {
	s := newTestPrimaryHost(t, t.TempDir())
	a := s.Assistant()
	ss, err := s.reg.Sessions().Create(session.Meta{Kind: "im", Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := s.issueCode("lark", "scope")
	if !s.PairPrivate("lark", "scope", "chat", "user", code) {
		t.Fatal("pair failed")
	}
	key := a.PersonalAudience("dm", "lark", "chat", "user", "scope")
	in := agent.Input{ID: "input", Tag: "im:lark", Agent: a.ID(), Session: ss.ID(), SenderID: "user", Personal: key}
	a.SetCurrent(in.ID, func() {})
	defer a.SetCurrent("", nil)
	agentloop.TurnStarted.Emit(s.c, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: in})
	if s.OwnerControlMode(a.ID(), ss.ID()) != agent.ModeHost {
		t.Fatal("paired DM lost default host access")
	}
	st := s.CurrentSettings()
	st.RestrictPrivateDM = true
	if err := s.SetSettings(st); err != nil {
		t.Fatal(err)
	}
	got, err := agentloop.PreStep.Run(s.c, t.Context(), &in, func(_ context.Context, in *agent.Input) (*agent.Input, error) { return in, nil })
	if err != nil || got.Mode != agent.ModeReadOnly || s.OwnerControlMode(a.ID(), ss.ID()) != "" {
		t.Fatal("restricted DM can still change data", got, err)
	}
	agentloop.TurnEnded.Emit(s.c, agentloop.TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in})
	st.RestrictPrivateDM = false
	if err := s.SetSettings(st); err != nil {
		t.Fatal(err)
	}
	j := Job{ID: "detached", Background: true, Write: true, Status: "running", Session: ss.ID(), Scope: a.VerificationScope(ss.ID()), Expires: time.Now().Add(time.Hour), LinkID: s.snapshot().Links[key].ID}
	if err := s.install([]Job{j}); err != nil {
		t.Fatal(err)
	}
	cs, err := s.reg.Sessions().Create(session.Meta{Kind: "subagent", Parent: ss.ID(), Agents: []string{"child"}})
	if err != nil {
		t.Fatal(err)
	}
	s.assignments.Store(cs.ID(), liveAssignment{privateDM: true, check: func() bool { return s.allowedWork(j) }})
	if !s.authorized(cs.ID()) || s.restrictedRoot(cs) != "" {
		t.Fatal("valid detached DM work blocked")
	}
	if _, err := s.update(action{Action: "unlink", ID: j.LinkID}); err != nil {
		t.Fatal(err)
	}
	if s.authorized(cs.ID()) || s.restrictedRoot(cs) == "" {
		t.Fatal("old task kept access after unlink")
	}
}

func TestContinuationTurnsPreserveOwnerModeBounds(t *testing.T) {
	s := newTestPrimaryHost(t, t.TempDir())
	a := s.Assistant()
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	// Record an originating host-mode owner turn in the session log.
	orig := agent.Input{ID: "orig-host", Agent: a.ID(), Session: ss.ID(), Text: "check clash in background", Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true}
	if _, err := ss.Append(session.TypeInputQueued, a.ID(), orig); err != nil {
		t.Fatal(err)
	}
	cont := agent.Input{ID: "cont-job", Agent: a.ID(), Session: ss.ID(), Tag: "job:job1", Text: "[Background command finished]"}
	a.SetCurrent(cont.ID, func() {})
	agentloop.TurnStarted.Emit(s.c, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: cont})
	if got := s.OwnerControlMode(a.ID(), ss.ID()); got != agent.ModeHost {
		t.Fatalf("expected ModeHost on continuation of owner host turn, got %q", got)
	}
	agentloop.TurnEnded.Emit(s.c, agentloop.TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: cont})
	a.SetCurrent("", nil)

	// If the latest user turn was tightened to read-only, continuation must NOT widen back to host.
	ro := agent.Input{ID: "orig-ro", Agent: a.ID(), Session: ss.ID(), Mode: agent.ModeReadOnly, Text: "inspect only", Personal: a.PersonalAudience("desktop", "owner")}
	if _, err := ss.Append(session.TypeInputQueued, a.ID(), ro); err != nil {
		t.Fatal(err)
	}
	cont2 := agent.Input{ID: "cont-approval", Agent: a.ID(), Session: ss.ID(), Tag: "approval:c1", Text: "approved"}
	a.SetCurrent(cont2.ID, func() {})
	defer a.SetCurrent("", nil)
	agentloop.TurnStarted.Emit(s.c, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: cont2})
	if got := s.OwnerControlMode(a.ID(), ss.ID()); got != agent.ModeReadOnly {
		t.Fatalf("expected ModeReadOnly clamp on continuation of read-only turn, got %q", got)
	}
}
