package heartbeat_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/heartbeat"
)

func TestDailyNudgeBudgetHoldsForConcurrentPulses(t *testing.T) {
	env := newTestEnv(t, false)
	var mu sync.Mutex
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.Local)
	env.svc.SetClock(func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	release := make(chan struct{})
	env.mock.Script = func(req llm.Request) (llm.Response, error) {
		<-release
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "The deploy checklist has 3 open items.")}, nil
	}
	cfg := heartbeat.DefaultConfig()
	cfg.MaxNudgesPerDay = 1
	cfg.RespectQuietHours = false
	cfg.DefaultIntervalMin = 15
	var as []*agent.Agent
	for _, n := range []string{"A", "B", "C", "D", "E"} {
		a, err := env.agents.Create(agent.Spec{Name: n})
		if err != nil {
			t.Fatal(err)
		}
		as = append(as, a)
		cfg.Agents[a.ID()] = heartbeat.AgentConfig{Checklist: "watch the deploy checklist"}
	}
	if _, err := env.svc.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = now.Add(20 * time.Minute)
	mu.Unlock()
	env.svc.Tick(context.Background())
	close(release)
	for _, a := range as {
		agentloop.WaitIdle(a, 3*time.Second)
	}
	time.Sleep(100 * time.Millisecond)
	if n := env.svc.NudgesToday(); n > cfg.MaxNudgesPerDay {
		t.Errorf("maxNudgesPerDay=%d but %d nudges were created today", cfg.MaxNudgesPerDay, n)
	}
}
