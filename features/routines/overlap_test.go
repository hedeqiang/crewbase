package routines_test

import (
	"context"
	"sync"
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

type rclock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *rclock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *rclock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func TestSlowRoutineDoesNotStackRuns(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	clk := &rclock{t: time.Now()}
	var sched *schedule.Service
	fakeSched := kernel.Spec{Name: "@review/schedule", Apply: func(c *kernel.Context) error {
		s, err := schedule.New(c, "", clk.now)
		if err != nil {
			return err
		}
		sched = s
		return c.Provide(schedule.ServiceKey, s)
	}}
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil}, {approval.DesktopPlugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil}, {router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil}, {notify.Plugin, nil}, {fakeSched, nil},
		{routines.Plugin, map[string]any{"dir": root, "brief": "off"}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	m := ad.(*mock.Adapter)
	m.AddModel(llm.ModelInfo{ID: "probe", Enabled: true})
	release := make(chan struct{})
	m.Script = func(req llm.Request) (llm.Response, error) {
		<-release // a slow check: longer than the interval
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NO_ISSUES")}, nil
	}
	otto, _ := agents.Create(agent.Spec{Name: "Otto"})
	rt, err := svc.Create(routines.Routine{Name: "probe", Agent: otto.ID(), Prompt: "Check.", Schedule: "every 1m", Model: "mock/probe@low"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		clk.add(61 * time.Second)
		sched.Tick(context.Background())
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := svc.Runs(rt.ID)
	running := 0
	for _, run := range runs {
		if run.Status == routines.StatusRunning {
			running++
		}
	}
	t.Logf("runs=%d running=%d queued=%d", len(runs), running, len(otto.Queue()))
	close(release)
	if !agentloop.WaitIdle(otto, 3*time.Second) {
		t.Fatal("routine still running")
	}
	if got := m.Requests(); len(got) != 1 || got[0].Model != "probe" || got[0].Effort != "low" {
		t.Fatalf("expected one scheduled request to probe@low, got %+v", got)
	}
	if running > 1 {
		t.Errorf("%d runs of one routine pending at once (queue %d); a slow check stacks a new run every interval", running, len(otto.Queue()))
	}
}
