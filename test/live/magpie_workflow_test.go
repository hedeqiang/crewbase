//go:build live

package live

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/internal/ids"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

func TestMagpieWorkflowQueue(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Reporter", "report the supplied code", toolModel)
	s := kernel.Use[*workflows.Service](e.h.Root(), workflows.ServiceKey)
	w, err := s.Create(workflows.Workflow{Name: "Queue check", Steps: []workflows.Step{
		{ID: "report", Agent: a.ID(), Mode: agent.ModeReadOnly, Prompt: "Reply with only OLD72."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.Pause()
	queue := func() agent.Input {
		t.Helper()
		run, err := s.Start(w.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
			for _, in := range a.Queue() {
				if in.Session == run.ID {
					return in
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("step never queued")
		return agent.Input{}
	}
	cancelled := queue()
	if !a.Cancel(cancelled.ID) {
		t.Fatal("could not remove waiting input")
	}
	wait, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if done, err := s.Wait(wait, cancelled.Session); err != nil || done.Status != workflows.StatusCancelled {
		t.Errorf("removing the queued input left the workflow in %q: %v", done.Status, err)
		_ = s.Cancel(cancelled.Session)
	}
	stale := queue()
	w.Steps[0].Prompt = "Reply with only NEW93."
	if _, err := s.Update(w.ID, w.Workflow); err != nil {
		t.Fatal(err)
	}
	a.Resume()
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	defer stop()
	if done, err := s.Wait(ctx, stale.Session); err != nil || done.Status != workflows.StatusFailed || !strings.Contains(done.Error, "workflow changed") {
		t.Errorf("stale step: status %q output %q err %s %v", done.Status, done.Output, done.Error, err)
	}
	for _, in := range []agent.Input{cancelled, stale} {
		ss, err := e.agents.Sessions().Get(in.Session)
		if err != nil || count(ss, session.TypeTurnStart) != 0 || count(ss, session.TypeAssistantMessage) != 0 {
			t.Errorf("removed or superseded input started: %s (%v)", in.ID, err)
		}
	}
	run, err := s.Start(w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	verifyWorkflowReply(t, e, s, run.ID, "NEW93")
}

// Change the trigger, make the next schedule write fail, then confirm the
// saved definition and the existing hook can still drive a real turn.
func TestMagpieWorkflowEdit(t *testing.T) {
	e, check := startWeb(t)
	a := e.newAgent(t, "Editor", "echo incident codes", toolModel)
	s := kernel.Use[*workflows.Service](e.h.Root(), workflows.ServiceKey)
	sc := kernel.Use[*schedule.Service](e.h.Root(), schedule.ServiceKey)
	w, err := s.Create(workflows.Workflow{Name: "Scheduled", Trigger: "every 24h", Steps: []workflows.Step{
		{ID: "report", Name: "Code", Agent: a.ID(), Mode: agent.ModeReadOnly, Prompt: "Return exactly the incident code in this input, with no other text or formatting: {{input}}",
			AcceptanceCriteria: []string{"answer:INC-"}, Deliverables: []string{"answer:-OK"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	before, ok := sc.Get(w.Job)
	if !ok {
		t.Fatal("missing timed job")
	}
	w.Trigger = workflows.TriggerWebhook
	w, err = s.Update(w.ID, w.Workflow)
	if err != nil || w.Secret == "" {
		t.Fatal("conversion did not return the new secret", err)
	}
	if after, ok := sc.Get(w.Job); !ok || !after.Created.Equal(before.Created) {
		t.Error("trigger edit replaced the job")
	}
	path := filepath.Join(e.root, "schedule.json")
	if err := os.Rename(path, path+".save"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	edit := w.Workflow
	edit.Name = "Uncommitted"
	if _, err := s.Update(w.ID, edit); err == nil {
		t.Fatal("failed write accepted")
	}
	if err := s.Delete(w.ID); err == nil {
		t.Fatal("failed removal accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".save", path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.root, "workflows", w.ID+".json"))
	var disk workflows.Workflow
	view, ok := s.Get(w.ID)
	if err != nil || json.Unmarshal(b, &disk) != nil || !ok || view.Name != w.Name || disk.Name != w.Name ||
		!view.Updated.Equal(w.Updated) || !disk.Updated.Equal(w.Updated) || view.Secret != "" || !sc.CheckSecret(w.Job, w.Secret) {
		t.Fatalf("failed edit became visible: memory=%q disk=%q err=%v", view.Name, disk.Name, err)
	}
	code := ids.New("INC-", 4) + "-OK"
	check("magpie-workflow.mjs", map[string]any{"workflow": w, "code": code})
	runs, err := s.Runs(w.ID)
	if err != nil || len(runs) != 1 || runs[0].Trigger != workflows.TriggerWebhook {
		t.Fatal("expected one webhook run", err)
	}
	ss := verifyWorkflowReply(t, e, s, runs[0].ID, code)
	ev, ok := ss.Last(session.TypeTurnEnd)
	var end agentloop.TurnEnd
	if !ok || ev.Decode(&end) != nil || end.Verification == nil || !end.Verification.Passed || len(end.Verification.Evidence) != 2 {
		t.Fatal("expected live evidence for both the acceptance criterion and deliverable")
	}
}

func verifyWorkflowReply(t *testing.T, e *env, s *workflows.Service, id, want string) *session.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	done, err := s.Wait(ctx, id)
	if err != nil || done.Status != workflows.StatusCompleted || strings.TrimSpace(done.Output) != want {
		t.Fatalf("workflow: status %q output %q err %s %v", done.Status, done.Output, done.Error, err)
	}
	ss, err := e.agents.Sessions().Get(id)
	if err != nil {
		t.Fatal(err)
	}
	ev, ok := ss.Last(session.TypeAssistantMessage)
	var msg session.AssistantMessage
	if !ok || ev.Decode(&msg) != nil || msg.Model.Provider != magpie.ProviderID || msg.Message.Text() != done.Output {
		t.Fatal("workflow result does not match the recorded Magpie reply")
	}
	t.Logf("%s result %s at #%d", msg.Model.Full(), want, ev.Seq)
	return ss
}
