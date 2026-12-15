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
