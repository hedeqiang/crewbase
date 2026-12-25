package primary

import (
	"strings"
	"sync"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestMeetingOnlyOpensOnce(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	b := action{Action: "introduce", Session: s.a.Spec().Session, Language: "en"}
	reg := kernel.Use[*llm.Registry](s.c, llm.ServiceKey)
	if err := reg.Register(s.c, mock.New("test-adapter", 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.a.Update(func(sp *agent.Spec) {
		sp.Models = []llm.ModelRef{{Provider: "test-adapter", Model: "default"}}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(b); err != nil || !s.a.Idle() {
		t.Fatal("legacy assistant greeted", err)
	}
	if err := s.a.Update(func(sp *agent.Spec) { sp.Introducing = true }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := s.update(b); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	q := s.a.Queue()
	if len(q) != 1 || q[0].Tag != agentloop.GreetingTag || q[0].Mode != agent.ModeReadOnly || !strings.Contains(q[0].Text, "English") {
		t.Fatalf("expected one opening, got %+v", q)
	}
	s.a.Cancel(q[0].ID)
	if _, err := s.update(b); err != nil || !s.a.Idle() {
		t.Fatal("auto-retried a cancelled opening", err)
	}
	b.Retry = true
	if _, err := s.update(b); err != nil || len(s.a.Queue()) != 1 {
		t.Fatal("explicit retry failed", err)
	}
	s.a.Cancel(s.a.Queue()[0].ID)
	in, err := s.a.Enqueue(agent.Input{Text: "work first"})
	if err != nil {
		t.Fatal(err)
	}
	s.a.Cancel(in.ID)
	if _, err := s.update(b); err != nil || !s.a.Idle() {
		t.Fatal("greeted over user activity", err)
	}
	b.Action = "meet"
	if _, err := s.update(b); err != nil || len(s.a.Queue()) != 1 || !strings.Contains(s.a.Queue()[0].Text, "Lead") {
		t.Fatal("explicit introduction should preserve the current name", err)
	}
}

func TestMeetingNeedsModelAndAllowsSkipping(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	a := s.a
	if err := a.Update(func(sp *agent.Spec) {
		sp.Introducing = true
		sp.Models = []llm.ModelRef{{Provider: "mock", Model: "default"}}
	}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*llm.Registry](s.c, llm.ServiceKey)
	if err := reg.Register(s.c, mock.New("mock", 0)); err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	if _, err := s.update(action{Action: "introduce", Session: ss.ID()}); err == nil || !a.Idle() {
		t.Fatal("greeted without a real model")
	}
	s.current = agent.Input{ID: "skip", Agent: a.ID(), Session: ss.ID(), Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true}
	a.SetCurrent(s.current.ID, func() {})
	defer a.SetCurrent("", nil)
	tool := s.personalizeTool()
	if !tool.OfferTo(a.ID()) || tool.OfferTo("other") {
		t.Fatal("wrong tool audience")
	}
	res, err := tool.Execute(t.Context(), tools.Call{Agent: a.ID(), Session: ss, Args: []byte(`{"skip":true}`)})
	if err != nil || res.IsError || a.Spec().Introducing || a.Spec().Name != "Lead" {
		t.Fatal("could not skip without renaming", err)
	}
}

func TestMeetingIdentityRestrictedToOwner(t *testing.T) {
	root := t.TempDir()
	s := openTestPrimary(t, root)
	a := s.a
	ss, _ := a.Session()
	if err := a.Update(func(sp *agent.Spec) { sp.Introducing = true }); err != nil {
		t.Fatal(err)
	}
	args := `{"assistant_name":"青杏","shape":"cat","color":"#12ab23","face":"smile","mode":"host","team":"elsewhere"}`
	in := agent.Input{ID: "in", Agent: a.ID(), Session: ss.ID(), Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true}
	a.SetCurrent(in.ID, func() {})
	defer a.SetCurrent("", nil)
	run := func(input agent.Input, body string) bool {
		s.current = input
		res, err := s.personalize(t.Context(), tools.Call{Agent: a.ID(), Session: ss, Args: []byte(body)})
		return err == nil && !res.IsError
	}
	for _, modify := range []func(*agent.Input){
		func(i *agent.Input) { i.OwnerConfirmed = false },
		func(i *agent.Input) { i.Personal = "" },
		func(i *agent.Input) { i.Tag = "im:x" },
		func(i *agent.Input) { i.ID = "stale" },
		func(i *agent.Input) { i.Logged = true },
		func(i *agent.Input) { i.Session = "other" },
	} {
		bad := in
		modify(&bad)
		if run(bad, args) {
			t.Fatal("accepted unauthorized change")
		}
	}
	for _, bad := range []string{`{"assistant_name":"A\nB"}`, `{"shape":"anything"}`, `{"color":"#fff;url"}`, `{"face":"custom"}`} {
		if run(in, bad) {
			t.Fatal("accepted", bad)
		}
	}
	if a.Spec().Name != "Lead" || !run(in, args) {
		t.Fatal("owner update failed")
	}
	sp := openTestPrimary(t, root).a.Spec()
	if sp.Name != "青杏" || sp.Shape != "cat" || sp.Color != "#12ab23" || sp.Face != "smile" || sp.Introducing || !sp.Primary || sp.Mode != agent.ModeSandbox || sp.Team != "" || sp.Session != ss.ID() {
		t.Fatal("identity or authority changed unexpectedly", sp)
	}
	if !run(in, `{"shape":"planet","face":"stars","color":"#8653ec"}`) {
		t.Fatal("owner could not use a new avatar")
	}
	sp = openTestPrimary(t, root).a.Spec()
	if sp.Shape != "planet" || sp.Face != "stars" || sp.Color != "#8653ec" || sp.Name != "青杏" || sp.Mode != agent.ModeSandbox {
		t.Fatal("avatar update was not isolated or persisted", sp)
	}
}
