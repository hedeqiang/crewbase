package taskboard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func setupPlanEnv(t *testing.T) (*kernel.Host, *Service, *tools.Registry, *approval.Inbox, *session.Session) {
	t.Helper()
	dir := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, entry := range []struct {
		s kernel.Spec
		c map[string]any
	}{
		{session.Plugin, map[string]any{"dir": dir + "/sessions"}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{agent.Plugin, map[string]any{"root": dir}},
		{Plugin, nil},
	} {
		if _, err := h.Load(entry.s, kernel.LoadOptions{Config: entry.c}); err != nil {
			t.Fatal(err)
		}
	}
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	svc := kernel.Use[*Service](h.Root(), ServiceKey)
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	inbox := kernel.Use[*approval.Inbox](h.Root(), approval.InboxKey)
	return h, svc, reg, inbox, ss
}

func TestResolvePlanUse(t *testing.T) {
	r := &agentloop.UseRequest{Text: "/plan Refactor auth middleware"}
	resolvePlanUse(r)
	if r.Text != "Refactor auth middleware" {
		t.Fatalf("expected stripped text, got %q", r.Text)
	}
	if len(r.Use) != 1 || r.Use[0].Kind != session.InvokePlan {
		t.Fatalf("expected InvokePlan in Use, got %+v", r.Use)
	}
}

func TestPlanProposeApproveSyncsTaskboard(t *testing.T) {
	h, svc, reg, inbox, ss := setupPlanEnv(t)

	args, _ := json.Marshal(map[string]any{
		"title":   "Add rate limiter",
		"summary": "Token bucket per IP in gateway middleware.",
		"files":   []string{"features/gateway/rate.go", "features/gateway/gateway.go"},
		"steps":   []string{"Implement token bucket", "Wire into gateway", "Add unit tests"},
		"risks":   []string{"Ensure loopback health checks are exempt"},
	})

	done := make(chan tools.Execution, 1)
	go func() {
		done <- reg.Run(context.Background(), h.Root(), tools.Call{
			ID:      "p1",
			Name:    "plan_propose",
			Args:    args,
			Agent:   "dev",
			Session: ss,
		})
	}()

	var req approval.Request
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ps := inbox.Pending(); len(ps) > 0 {
			req = ps[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if req.CallID != "p1~plan" || req.Category != CategoryPlan || req.Elicit == nil || req.Elicit.Mode != "plan" || req.Elicit.Plan == nil {
		t.Fatalf("unexpected approval request: %+v", req)
	}
	if len(req.Elicit.Plan.Steps) != 3 || len(req.Elicit.Plan.Files) != 2 {
		t.Fatalf("unexpected plan payload: %+v", req.Elicit.Plan)
	}

	if !inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce, By: "owner"}) {
		t.Fatal("decide returned false")
	}

	exe := <-done
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "Plan approved") {
		t.Fatalf("unexpected result: %+v", exe.Result)
	}

	board, err := svc.Get(ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Tasks) != 3 || board.Tasks[0].Status != StatusDoing || board.Tasks[1].Status != StatusTodo {
		t.Fatalf("expected 3 synced tasks with first doing, got %+v", board.Tasks)
	}
}

func TestPlanProposeReviseAndCancel(t *testing.T) {
	h, _, reg, inbox, ss := setupPlanEnv(t)

	args, _ := json.Marshal(map[string]any{
		"title": "Rewrite parser",
		"steps": []string{"Step A", "Step B"},
	})

	done := make(chan tools.Execution, 1)
	go func() {
		done <- reg.Run(context.Background(), h.Root(), tools.Call{
			ID:      "p2",
			Name:    "plan_propose",
			Args:    args,
			Agent:   "dev",
			Session: ss,
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(inbox.Pending()) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	inbox.Decide("p2~plan", approval.Decision{Outcome: approval.OutcomeRejected, Message: "Keep existing API compatibility"})

	exe := <-done
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "Keep existing API compatibility") {
		t.Fatalf("expected revision message in result, got %+v", exe.Result)
	}
}
