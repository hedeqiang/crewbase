package taskboard_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestSyncPlanCreateUpdateReplaceAndOwnership(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(session.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	known := map[string]bool{"lead": true, "dev": true, "member:owner": true}
	s := taskboard.New(h, st, func(o string) bool { return known[o] })
	root, _ := st.Create(session.Meta{Kind: "agent", Title: "lead", Agents: []string{"lead"}})

	var emits []string
	taskboard.Changed.Listen(h.Root(), func(id string) { emits = append(emits, id) })

	// Seed a user-owned task and another agent's task to ensure replace never removes them.
	if _, err := s.Add(root.ID(), taskboard.Actor{Person: "你"}, taskboard.Change{
		Title: str("Review final output"),
		Owner: str("member:owner"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(root.ID(), taskboard.Actor{Agent: "dev"}, taskboard.Change{
		Title: str("Backend helper"),
		Owner: str("dev"),
	}); err != nil {
		t.Fatal(err)
	}
	emits = nil

	lead := taskboard.Actor{Agent: "lead"}
	b, err := s.SyncPlan(root.ID(), lead, []taskboard.PlanItem{
		{Title: "Design layout", Status: "in_progress"},
		{Title: "Build UI", Status: "pending"},
		{Title: "Write tests", Status: "todo"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(emits) != 1 || emits[0] != root.ID() {
		t.Fatalf("expected 1 emit, got %v", emits)
	}
	if len(b.Tasks) != 5 {
		t.Fatalf("expected 5 tasks (2 existing + 3 new), got %d: %+v", len(b.Tasks), b.Tasks)
	}
	if b.Tasks[2].Title != "Design layout" || b.Tasks[2].Status != taskboard.StatusDoing || b.Tasks[2].Owner != "lead" {
		t.Fatalf("unexpected task #3: %+v", b.Tasks[2])
	}
	if b.Tasks[3].Status != taskboard.StatusTodo {
		t.Fatalf("pending should normalize to todo: %+v", b.Tasks[3])
	}

	// Update in place: match #3 by title (case-insensitive), #4 by ID (rename), omit #5 so replace removes only lead's #5.
	emits = nil
	b, err = s.SyncPlan(root.ID(), lead, []taskboard.PlanItem{
		{Title: "design layout", Status: "completed"},
		{ID: "#4", Title: "Build responsive UI", Status: "blocked"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(emits) != 1 {
		t.Fatalf("expected 1 emit on update, got %v", emits)
	}
	// User task (#1) + dev task (#2) + lead #3 (done) + lead #4 (blocked); lead #5 removed.
	if len(b.Tasks) != 4 {
		t.Fatalf("expected 4 tasks after replace, got %d: %+v", len(b.Tasks), b.Tasks)
	}
	if b.Tasks[2].ID != "3" || b.Tasks[2].Status != taskboard.StatusDone {
		t.Fatalf("task #3 should be done in place: %+v", b.Tasks[2])
	}
	if b.Tasks[3].ID != "4" || b.Tasks[3].Title != "Build responsive UI" || b.Tasks[3].Status != taskboard.StatusBlocked || b.Tasks[3].Note != "blocked" {
		t.Fatalf("task #4 should be renamed & blocked with default note: %+v", b.Tasks[3])
	}

	// replace=false keeps omitted tasks and adds new ones.
	b, err = s.SyncPlan(root.ID(), lead, []taskboard.PlanItem{
		{Title: "Polish animations", Status: "doing"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Tasks) != 5 {
		t.Fatalf("replace=false should merge, got %d tasks", len(b.Tasks))
	}

	// Editing another agent's task by explicit ID is rejected without mutating board.
	if _, err := s.SyncPlan(root.ID(), lead, []taskboard.PlanItem{
		{ID: "2", Title: "Hijack", Status: "done"},
	}, true); err == nil {
		t.Fatal("expected error when editing another agent's task")
	}
}

func TestTaskPlanToolAndPromptFragment(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	dir := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": dir + "/sessions"}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{llm.Plugin, nil},
		{agent.Plugin, map[string]any{"root": dir}},
		{taskboard.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}
	pa := kernel.Use[*prompt.Assembler](h.Root(), prompt.ServiceKey)
	gotPrompt := pa.Assemble("coder")
	if !strings.Contains(gotPrompt, "task_plan") {
		t.Fatalf("expected PlanGuidance in assembled prompt, got:\n%s", gotPrompt)
	}
	for _, r := range gotPrompt {
		if r >= 0x4E00 && r <= 0x9FFF {
			t.Fatalf("assembled prompt must be English-only, found CJK rune %q", r)
		}
	}

	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)

	lead, err := agents.Create(agent.Spec{Name: "Lead"})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := lead.Session()
	if err != nil {
		t.Fatal(err)
	}

	tl, ok := reg.Get(lead.ID(), "task_plan")
	if !ok {
		t.Fatal("task_plan tool missing")
	}
	if tl.Deferred() {
		t.Fatal("task_plan should remain core")
	}
	if pp, ok := reg.Get(lead.ID(), "plan_propose"); !ok || pp.Deferred() {
		t.Fatalf("plan_propose should remain core: %+v", pp)
	}
	for _, name := range []string{"task_list", "task_add", "task_update"} {
		dt, ok := reg.Get(lead.ID(), name)
		if !ok || dt.Load != tools.LoadDeferred || dt.Group != "taskboard" {
			t.Fatalf("%s: load=%q group=%q, want deferred/taskboard", name, dt.Load, dt.Group)
		}
	}
	args, _ := json.Marshal(map[string]any{
		"tasks": []map[string]any{
			{"title": "Step 1", "status": "done"},
			{"title": "Step 2", "status": "doing"},
			{"title": "Step 3", "status": "todo"},
		},
	})
	res, err := tl.Execute(context.Background(), tools.Call{
		ID:      "c1",
		Name:    "task_plan",
		Args:    args,
		Agent:   lead.ID(),
		Session: ss,
	})
	if err != nil || res.IsError {
		t.Fatalf("task_plan failed: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "Plan updated (1/3 done)") {
		t.Fatalf("unexpected task_plan output: %s", res.Content)
	}
}
