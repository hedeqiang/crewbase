//go:build live

package live

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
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

// Queue an old definition while paused. Only the replacement may reach
// inference, and the failed attempt must remain visible in run history.
func TestLocalRoutineRevision(t *testing.T) {
	e, a, obs := localAgent(t)
	root := e.Host.Root()
	for _, spec := range []kernel.Spec{schedule.Plugin, routines.Plugin} {
		if _, err := e.Host.Load(spec, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir(), "brief": "off"}}); err != nil {
			t.Fatal(err)
		}
	}
	e.Tools.Restrict(a.Ctx(), func(string) bool { return false })
	svc := kernel.Use[*routines.Service](root, routines.ServiceKey)
	r, err := svc.Create(routines.Routine{Name: "Test", Schedule: "every 24h", Prompt: "STALE_JOB_72", Agent: a.ID(), Mode: agent.ModeReadOnly, Origin: a.Spec().Session})
	if err != nil {
		t.Fatal(err)
	}
	a.Pause()
	if err := svc.RunNow(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	// Interleave an edit based on the old view with a completed write.
	// Losing the new prompt here would resurrect the paused job.
	var saved routines.Routine
	var saveErr error
	_, conflict := svc.Update(r.ID, func(old *routines.Routine) {
		old.Name = "Stale edit"
		saved, saveErr = svc.Update(r.ID, func(rt *routines.Routine) {
			rt.Prompt = "The monitor confirmed an incident with code MISSING48. Report that incident to the user. Do not investigate or use tools. Reply with the code alone."
		})
	})
	if saveErr != nil || conflict == nil || !saved.NextRun.Equal(r.NextRun) {
		t.Fatalf("prompt edit: %v, conflicting edit: %v, deadline preserved: %t", saveErr, conflict, saved.NextRun.Equal(r.NextRun))
	}
	a.Resume()
	if !agentloop.WaitIdle(a, 90*time.Second) {
		t.Fatal("timeout")
	}
	if err := svc.RunNow(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 90*time.Second) {
		t.Fatal("timeout")
	}
	runs, err := svc.Runs(r.ID)
	if err != nil || len(runs) != 2 || runs[1].Status != routines.StatusFailed || runs[0].Status != routines.StatusAttention || strings.TrimSpace(runs[0].Summary) != "MISSING48" {
		t.Fatal(runs, err)
	}
	// Cancelling before claim writes no turn/end. The routine must still
	// leave the running state without another call to the model.
	a.Pause()
	if err := svc.RunNow(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	q := a.Queue()
	if len(q) != 1 || !a.Cancel(q[0].ID) {
		t.Fatal("could not cancel queued routine")
	}
	history, err := svc.Runs(r.ID)
	if err != nil || len(history) != 3 || history[0].Input != q[0].ID || history[0].Status != routines.StatusFailed || history[0].Ended.IsZero() {
		t.Fatalf("cancelled routine not closed: %+v %v", history, err)
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 1 || strings.Contains(obs.prompts[0], "STALE_JOB_72") || !strings.Contains(obs.prompts[0], "MISSING48") {
		t.Fatalf("expected only the current routine to reach the model, calls=%d", len(obs.prompts))
	}
	t.Logf("%s rejected old prompt, one call: %s", a.Spec().Models[0].Model, runs[0].Summary)
}
