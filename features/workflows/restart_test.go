package workflows_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/workflows"
)

// Stopping Crewbase in the middle of a run is not a person cancelling it:
// the run must say it was interrupted, and no step may stay "running".
func TestRunCutOffByShutdownIsInterruptedNotCancelled(t *testing.T) {
	e := newEnv(t, t.TempDir())
	started, _ := blockTool(e)
	wf, err := e.svc.Create(workflows.Workflow{Name: "Long", Steps: []workflows.Step{
		{ID: "first", Agent: "pia", Prompt: "plan"},
		{ID: "work", Agent: "kai", Prompt: "do it"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rv, err := e.svc.Start(wf.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the step never started")
	}
	e.h.Close()

	e2 := newEnv(t, e.root)
	got, err := e2.svc.Run(rv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != workflows.StatusFailed || !strings.Contains(got.Error, "interrupted") {
		t.Fatalf("a run stopped by a shutdown reads as %q (%q)", got.Status, got.Error)
	}
	if w, _ := got.Step("work"); w.Status != workflows.StatusFailed || !strings.Contains(w.Error, "interrupted") || w.Ended.IsZero() {
		t.Fatalf("step after a shutdown: %+v", w)
	}
	// and it can be picked up from the step that was cut off
	again, err := e2.svc.Rerun(rv.ID, "")
	if err != nil || again.FromStep != "work" {
		t.Fatal(again, err)
	}
	e2.svc.Cancel(again.ID)
	e2.wait(t, again.ID)
}

// A person's own cancel still reads as cancelled.
func TestCancelStaysCancelled(t *testing.T) {
	e := newEnv(t, t.TempDir())
	started, _ := blockTool(e)
	wf, _ := e.svc.Create(workflows.Workflow{Name: "Long", Steps: []workflows.Step{{ID: "work", Agent: "kai", Prompt: "do it"}}})
	rv, _ := e.svc.Start(wf.ID, "")
	<-started
	if err := e.svc.Cancel(rv.ID); err != nil {
		t.Fatal(err)
	}
	done := e.wait(t, rv.ID)
	if w, _ := done.Step("work"); done.Status != workflows.StatusCancelled || w.Status != workflows.StatusCancelled {
		t.Fatalf("%+v", done)
	}
}
