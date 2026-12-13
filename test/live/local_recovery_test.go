//go:build live

package live

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestLocalRecovery(t *testing.T) {
	e, a, obs := localAgent(t)
	now := time.Now().Truncate(time.Second)
	root := e.Host.Root()
	sc, err := schedule.New(root, t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err = root.Provide(schedule.ServiceKey, sc); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []kernel.Spec{routines.Plugin, workflows.Plugin} {
		if _, err = e.Host.Load(spec, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir()}}); err != nil {
			t.Fatal(err)
		}
	}
	svc := kernel.Use[*workflows.Service](root, workflows.ServiceKey)
	wf, err := svc.Create(workflows.Workflow{Name: "Recovery", Trigger: "every 5m", MissPolicy: schedule.Ask, Steps: []workflows.Step{
		{ID: "gate", Kind: "approval"}, {ID: "check", Kind: "agent", Agent: a.ID(), Mode: agent.ModeReadOnly, Prompt: "/no_think Return only the sum of 13 and 24 in digits."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	sc.Tick(t.Context())
	v, _ := svc.Get(wf.ID)
	if v.Miss == nil || v.Miss.Token == "" {
		t.Fatal(v)
	}
	if err = sc.Resolve(t.Context(), wf.Job, v.Miss.Token, true); err != nil {
		t.Fatal(err)
	}
	if sc.Resolve(t.Context(), wf.Job, v.Miss.Token, true) == nil {
		t.Fatal("duplicate")
	}
	approve := func(id string, allowed bool) {
		deadline := time.Now().Add(5 * time.Second)
		for len(e.Inbox.Pending()) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		obs.mu.Lock()
		n := len(obs.prompts)
		obs.mu.Unlock()
		if n != 0 {
			t.Fatal("model invoked before approval")
		}
		outcome := approval.OutcomeRejected
		if allowed {
			outcome = approval.OutcomeAllowedOnce
		}
		if !e.Inbox.Decide(id+"/gate", approval.Decision{Outcome: outcome}) {
			t.Fatal("gate missing")
		}
	}
	runs, err := svc.Runs(wf.ID)
	if err != nil || len(runs) != 1 {
		t.Fatal(runs, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	approve(runs[0].ID, false)
	if run, err := svc.Wait(ctx, runs[0].ID); err != nil || run.Status != "rejected" {
		t.Fatal(run, err)
	}
	retry, err := svc.Rerun(runs[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	approve(retry.ID, true)
	done, err := svc.Wait(ctx, retry.ID)
	if err != nil || done.Status != "completed" || !strings.Contains(done.Output, "37") {
		t.Fatal(done, err)
	}
	obs.mu.Lock()
	n := len(obs.prompts)
	obs.mu.Unlock()
	if n != 1 {
		t.Fatal(n)
	}
	t.Logf("%s, replay then reject then authorize, %d model call, result %s", a.Spec().Models[0].Model, n, done.Output)
	if err := sc.Trigger(ctx, "morning-brief", "test", nil); err != nil {
		t.Fatal(err)
	}
	rs := kernel.Use[*routines.Service](root, routines.ServiceKey)
	for len(rs.Briefs()) == 0 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if len(rs.Briefs()) != 1 {
		t.Fatal("brief stalled")
	}
}
