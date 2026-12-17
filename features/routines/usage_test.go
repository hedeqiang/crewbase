package routines_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// "Run now" while the last check is still going does not start anything:
// it must say so instead of answering as if a run had started.
func TestRunNowWhileRunningIsRefused(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	started, release := make(chan struct{}, 4), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free) // before the host closes: it waits for the turn
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		started <- struct{}{}
		<-release
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NO_ISSUES")}, nil
	}
	otto, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	rt, err := svc.Create(routines.Routine{Name: "probe", Agent: otto.ID(), Prompt: "Check.", Schedule: "daily 09:00"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RunNow(t.Context(), rt.ID); err != nil {
		t.Fatal(err)
	}
	<-started
	before, _ := svc.Get(rt.ID)
	err = svc.RunNow(t.Context(), rt.ID)
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("a second run now while the first is going: %v", err)
	}
	if after, _ := svc.Get(rt.ID); !after.LastRun.Equal(before.LastRun) {
		t.Fatal("a refused run moved the last-run time")
	}
	free()
	if !agentloop.WaitIdle(otto, 3*time.Second) {
		t.Fatal("timed out")
	}
	if runs, _ := svc.Runs(rt.ID); len(runs) != 1 || runs[0].Status != routines.StatusQuiet {
		t.Fatalf("%+v", runs)
	}
	// once it is over, run now works again
	if err := svc.RunNow(t.Context(), rt.ID); err != nil {
		t.Fatal(err)
	}
	agentloop.WaitIdle(otto, 3*time.Second)
}

func TestScheduleThatNeverRunsIsRefused(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	otto, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	_, err := svc.Create(routines.Routine{Name: "late", Agent: otto.ID(), Prompt: "Check.", Schedule: "at 2020-01-01T00:00:00Z"})
	if err == nil || !strings.Contains(err.Error(), "already passed") {
		t.Fatalf("a one-time routine in the past was saved: %v", err)
	}
	if l := svc.List(); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	rt, err := svc.Create(routines.Routine{Name: "soon", Agent: otto.ID(), Prompt: "Check.", Schedule: "at " + time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if err != nil || rt.NextRun.IsZero() {
		t.Fatal(rt, err)
	}
	if _, err := svc.Update(rt.ID, func(x *routines.Routine) { x.Schedule = "at 2020-01-01T00:00:00Z" }); err == nil || !strings.Contains(err.Error(), "already passed") {
		t.Fatalf("moved into the past: %v", err)
	}
	// other edits of a routine keep working
	if _, err := svc.Update(rt.ID, func(x *routines.Routine) { x.Name = "renamed" }); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownModeIsNamed(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	otto, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	_, err := svc.Create(routines.Routine{Name: "x", Agent: otto.ID(), Prompt: "p", Schedule: "daily 09:00", Mode: "bogus"})
	if err == nil || strings.Contains(err.Error(), "host") || !strings.Contains(err.Error(), `"bogus"`) {
		t.Fatalf("unknown mode: %v", err)
	}
	if _, err := svc.Create(routines.Routine{Name: "x", Agent: otto.ID(), Prompt: "p", Schedule: "daily 09:00", Mode: agent.ModeHost}); err == nil || !strings.Contains(err.Error(), "host mode") {
		t.Fatalf("host mode: %v", err)
	}
	rt, err := svc.Create(routines.Routine{Name: "x", Agent: otto.ID(), Prompt: "p", Schedule: "daily 09:00", Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(rt.ID, func(x *routines.Routine) { x.Mode = "bogus" }); err == nil || strings.Contains(err.Error(), "host") {
		t.Fatalf("unknown mode on edit: %v", err)
	}
}

// A model override that does not exist used to be saved; the run then
// quietly used the agent's own model while the person believed theirs ran.
func TestUnknownModelIsRefused(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	otto, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	_, err := svc.Create(routines.Routine{Name: "x", Agent: otto.ID(), Prompt: "p", Schedule: "daily 09:00", Model: "mock/nope"})
	if err == nil || !strings.Contains(err.Error(), `"mock/nope"`) {
		t.Fatalf("unknown model on create: %v", err)
	}
	rt, err := svc.Create(routines.Routine{Name: "x", Agent: otto.ID(), Prompt: "p", Schedule: "daily 09:00", Model: "mock/default@low"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(rt.ID, func(x *routines.Routine) { x.Model = "mock/nope" }); err == nil || !strings.Contains(err.Error(), `"mock/nope"`) {
		t.Fatalf("unknown model on edit: %v", err)
	}
	if got, _ := svc.Get(rt.ID); got.Model != "mock/default@low" {
		t.Fatalf("model changed to %q", got.Model)
	}
	if _, err := svc.Update(rt.ID, func(x *routines.Routine) { x.Name = "renamed" }); err != nil {
		t.Fatal(err)
	}
}
