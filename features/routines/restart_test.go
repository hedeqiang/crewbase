package routines_test

import (
	"context"
	"strings"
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
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func restartHost(t *testing.T, root string) *kernel.Host {
	t.Helper()
	h := kernel.NewHost(nil)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}}, {prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil}, {approval.DesktopPlugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil}, {router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil}, {notify.Plugin, nil}, {schedule.Plugin, map[string]any{"dir": root}},
		{routines.Plugin, map[string]any{"dir": root, "brief": "off"}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// A check cut off by a restart is not picked up again (the agent only
// resumes conversations), so its run must not stay "running" for ever.
func TestRunCutOffByRestartIsClosed(t *testing.T) {
	root := t.TempDir()
	h := restartHost(t, root)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	started, release := make(chan struct{}, 1), make(chan struct{})
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		started <- struct{}{}
		<-release
		return llm.Response{}, context.Canceled
	}
	otto, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := svc.Create(routines.Routine{Name: "probe", Agent: otto.ID(), Prompt: "Check.", Schedule: "daily 09:00"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RunNow(t.Context(), rt.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the check never started")
	}
	closed := make(chan struct{})
	go func() { h.Close(); close(closed) }()
	for !h.Closing() {
		time.Sleep(time.Millisecond)
	}
	close(release)
	<-closed

	h = restartHost(t, root)
	t.Cleanup(h.Close)
	svc = kernel.Use[*routines.Service](h.Root(), routines.ServiceKey)
	runs, err := svc.Runs(rt.ID)
	if err != nil || len(runs) != 1 {
		t.Fatal(runs, err)
	}
	if runs[0].Status != routines.StatusFailed || !strings.Contains(runs[0].Summary, "interrupted") || runs[0].Ended.IsZero() {
		t.Fatalf("a run cut off by a restart is still open: %+v", runs[0])
	}
	// it needs a person: the check did not happen
	if b := svc.ComposeBrief(); len(b.Attention) != 1 {
		t.Fatalf("brief does not mention the interrupted check: %+v", b)
	}
}

// A check that was only waiting in the queue when Crewbase stopped is
// delivered after the restart: it must not be closed as interrupted.
func TestQueuedRunSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	h := restartHost(t, root)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	otto, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Otto"})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := svc.Create(routines.Routine{Name: "probe", Agent: otto.ID(), Prompt: "Check.", Schedule: "daily 09:00"})
	if err != nil {
		t.Fatal(err)
	}
	otto.Pause()
	if err := svc.RunNow(t.Context(), rt.ID); err != nil {
		t.Fatal(err)
	}
	h.Close()

	h = restartHost(t, root)
	t.Cleanup(h.Close)
	r = h.Root()
	svc = kernel.Use[*routines.Service](r, routines.ServiceKey)
	if runs, err := svc.Runs(rt.ID); err != nil || len(runs) != 1 || runs[0].Status != routines.StatusRunning {
		t.Fatalf("a queued check was closed by the restart: %+v %v", runs, err)
	}
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NO_ISSUES")}, nil
	}
	otto, _ = kernel.Use[*agent.Registry](r, agent.ServiceKey).Get(otto.ID())
	otto.Resume()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runs, _ := svc.Runs(rt.ID)
		if len(runs) == 1 && runs[0].Status == routines.StatusQuiet {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the queued check did not run after the restart: %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
