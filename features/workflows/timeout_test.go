package workflows_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/workflows"
)

// blockTool registers the tool kai blocks in; stopped receives when the
// turn is stopped.
func blockTool(e *env) (started, stopped chan struct{}) {
	started, stopped = make(chan struct{}, 4), make(chan struct{}, 4)
	// Model a hanging read. It does not change state and is safe to retry.
	e.tools.Register(e.h.Root(), &tools.Tool{Name: "block", Category: tools.CategoryRead, Execute: func(ctx context.Context, _ tools.Call) (tools.Result, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return tools.Text("stopped"), nil
	}})
	return started, stopped
}

func TestStepTimeout(t *testing.T) {
	e := newEnv(t, t.TempDir())
	_, stopped := blockTool(e)
	wf, err := e.svc.Create(workflows.Workflow{Name: "Hangs", Steps: []workflows.Step{
		{ID: "work", Agent: "kai", Prompt: "do it", Timeout: "300ms"},
		{ID: "after", Agent: "pia", Prompt: "next"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rv, _ := e.svc.Start(wf.ID, "")
	done := e.wait(t, rv.ID)
	if done.Status != workflows.StatusFailed || !strings.Contains(done.Error, "step work: timed out after 300ms") {
		t.Fatalf("%+v", done)
	}
	if w, _ := done.Step("work"); w.Status != workflows.StatusFailed || !strings.Contains(w.Error, "timed out") {
		t.Fatalf("%+v", w)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the timed-out agent turn was not stopped")
	}
	if _, ok := done.Step("after"); ok || e.calls["pia"].Load() != 0 {
		t.Fatal("later steps ran after a timeout")
	}
	// like any failed step, it can be rerun
	if _, err := e.svc.Rerun(rv.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestParallelStepTimeoutIsTheSubStepsDefault(t *testing.T) {
	e := newEnv(t, t.TempDir())
	blockTool(e)
	wf, err := e.svc.Create(workflows.Workflow{Name: "Fan out", Steps: []workflows.Step{
		{ID: "fan", Kind: "parallel", Timeout: "300ms", Parallel: []workflows.Step{
			{ID: "fast", Agent: "ana", Prompt: "x"},
			{ID: "slow", Agent: "kai", Prompt: "y"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rv, _ := e.svc.Start(wf.ID, "")
	done := e.wait(t, rv.ID)
	if done.Status != workflows.StatusFailed || !strings.Contains(done.Error, "slow: timed out after 300ms") {
		t.Fatalf("%+v", done)
	}
	if s, _ := done.Step("slow"); s.Status != workflows.StatusFailed {
		t.Fatalf("%+v", s)
	}
}

func TestStepTimeoutValidation(t *testing.T) {
	e := newEnv(t, t.TempDir())
	for name, st := range map[string]workflows.Step{
		"garbage":  {ID: "a", Agent: "pia", Prompt: "x", Timeout: "soon"},
		"negative": {ID: "a", Agent: "pia", Prompt: "x", Timeout: "-5m"},
		"approval": {ID: "a", Kind: "approval", Timeout: "5m"},
		"parallel": {ID: "p", Timeout: "nope", Parallel: []workflows.Step{{ID: "a", Agent: "pia", Prompt: "x"}}},
	} {
		if _, err := e.svc.Create(workflows.Workflow{Name: "x", Steps: []workflows.Step{st}}); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
	// empty and "0" keep the default
	for _, v := range []string{"", "0", "2h"} {
		if _, err := e.svc.Create(workflows.Workflow{Name: "ok " + v, Steps: []workflows.Step{{ID: "a", Agent: "pia", Prompt: "x", Timeout: v}}}); err != nil {
			t.Errorf("timeout %q: %v", v, err)
		}
	}
}
