package goals_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// goals.onTurnEnd continues a goal in a new round when "the loop's step cap
// ended the turn" (status completed + error), but the loop reports the step
// cap as status failed, so the goal is blocked instead.
func TestGoalStepCapStartsNextRound(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{approval.Plugin, nil}, {approval.DesktopPlugin, nil}, {llm.Plugin, nil}, {mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, map[string]any{"maxSteps": 2}}, {goals.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	m := ad.(*mock.Adapter)
	gs := kernel.Use[*goals.Service](r, goals.ServiceKey)
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{Name: "ping", Category: "none",
		Execute: func(_ context.Context, c tools.Call) (tools.Result, error) {
			return tools.Text("pong " + string(c.Args)), nil
		}})
	var n atomic.Int32
	m.Script = func(llm.Request) (llm.Response, error) {
		i := n.Add(1)
		if i > 2 {
			return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "progress")}, nil
		}
		return callResp(fmt.Sprintf("c%d", i), "ping", fmt.Sprintf(`{"n":%d}`, i))
	}
	var ends []agentloop.TurnEndEvent
	agentloop.TurnEnded.Listen(r, func(e agentloop.TurnEndEvent) { ends = append(ends, e) })
	a, _ := agents.Create(agent.Spec{Name: "Gus"})
	ss, _ := a.Session()
	if _, err := gs.Set(ss.ID(), goals.SetOptions{Objective: "long job", MaxRounds: 5, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	agentloop.WaitIdle(a, 3*time.Second)
	g, _ := gs.Get(ss.ID())
	if len(ends) > 0 {
		t.Logf("first turn end: status=%q error=%q", ends[0].Status, ends[0].Error)
	}
	t.Logf("goal: status=%s blocked=%s detail=%q rounds=%d", g.Status, g.BlockedReason, g.BlockedDetail, g.Rounds)
	if g.Status == goals.StatusBlocked && g.Rounds == 0 {
		t.Fatalf("BUG: step cap blocked the goal (%s) instead of continuing in a new round", g.BlockedReason)
	}
}

func TestGoalTextOnMaxStepsCountsSingleRoundNoOrphanInject(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, map[string]any{"maxSteps": 1}},
		{goals.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	m := ad.(*mock.Adapter)
	gs := kernel.Use[*goals.Service](r, goals.ServiceKey)
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)

	var calls atomic.Int32
	m.Script = func(llm.Request) (llm.Response, error) {
		n := calls.Add(1)
		if n == 1 {
			return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "round 1 progress")}, nil
		}
		return callResp("c_done", "goal_complete", `{"summary":"finished on round 2"}`)
	}

	a, _ := agents.Create(agent.Spec{Name: "SingleRound"})
	ss, _ := a.Session()
	// With MaxRounds=2 and MaxSteps=1, round 1 hitting MaxSteps on text reply must
	// consume only 1 round (not 2!), leaving round 2 to complete cleanly.
	if _, err := gs.Set(ss.ID(), goals.SetOptions{Objective: "two-round task", MaxRounds: 2, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		g, _ := gs.Get(ss.ID())
		if g != nil && (g.Status == goals.StatusComplete || g.Status == goals.StatusBlocked) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goal did not settle: %+v", g)
		}
		time.Sleep(10 * time.Millisecond)
	}
	agentloop.WaitIdle(a, 3*time.Second)

	g, _ := gs.Get(ss.ID())
	if g.Status != goals.StatusComplete || g.Rounds != 1 {
		t.Fatalf("expected completion with 1 continuation round, got status=%s rounds=%d blocked=%s", g.Status, g.Rounds, g.BlockedReason)
	}
	// Ensure no orphan goal inject was written on step == MaxSteps.
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeInject {
			var inj session.InjectData
			if ev.Decode(&inj) == nil && inj.Source == "goal" {
				t.Fatalf("unexpected orphan goal inject event when step == MaxSteps: %+v", inj)
			}
		}
	}
}

func TestGoalStagnationUsesOwnAgentLastMessageInChannel(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil},
		{goals.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	m := ad.(*mock.Adapter)
	gs := kernel.Use[*goals.Service](r, goals.ServiceKey)
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)

	a1, _ := agents.Create(agent.Spec{Name: "Worker"})
	a2, _ := agents.Create(agent.Spec{Name: "Peer"})
	ss, err := agents.Sessions().Create(session.Meta{Kind: "channel", Title: "chan", Agents: []string{a1.ID(), a2.ID()}})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	m.Script = func(llm.Request) (llm.Response, error) {
		n := calls.Add(1)
		// Interleave another agent's assistant message in the channel after each reply
		// so ss.Last(TypeAssistantMessage) belongs to a2 while a1 makes real progress.
		if n <= 3 {
			go func(step int32) {
				time.Sleep(1 * time.Millisecond)
				_, _ = ss.Append(session.TypeAssistantMessage, a2.ID(), session.AssistantMessage{
					Message: llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("peer note %d", step)),
				})
			}(n)
			return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("distinct progress %d", n))}, nil
		}
		return callResp("c_done", "goal_complete", `{"summary":"all done"}`)
	}

	if _, err := gs.Set(ss.ID(), goals.SetOptions{Agent: a1.ID(), Objective: "multi-agent progress", MaxRounds: 5, Authorize: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		g, _ := gs.Get(ss.ID())
		if g != nil && (g.Status == goals.StatusComplete || g.Status == goals.StatusBlocked) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goal did not settle: %+v", g)
		}
		time.Sleep(10 * time.Millisecond)
	}
	agentloop.WaitIdle(a1, 3*time.Second)

	g, _ := gs.Get(ss.ID())
	if g.Status != goals.StatusComplete {
		t.Fatalf("distinct replies with interleaved peer messages should not trigger false CodeNoProgress: status=%s blocked=%s detail=%q", g.Status, g.BlockedReason, g.BlockedDetail)
	}
}
