package goals_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestChildStopsAtParentGoalBudget(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	parent, _ := e.agents.Create(agent.Spec{Name: "Lead"})
	writer, _ := e.agents.Create(agent.Spec{Name: "Writer"})
	ss, _ := parent.Session()
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{
		Objective: "stay within a shared cap", Authorize: true, NoKickoff: true, Budget: goals.Budget{MaxTokens: 150},
	}); err != nil {
		t.Fatal(err)
	}
	child, err := e.agents.Sessions().Create(session.Meta{Kind: "subagent", Parent: ss.ID(), Agents: []string{writer.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(subagent.TypeSpawned, parent.ID(), subagent.SpawnedData{
		Parent: parent.ID(), ParentSession: ss.ID(), Child: writer.ID(), ChildSession: child.ID(),
	})
	request := func(ss *session.Session) error {
		args := agentloop.RequestArgs{Agent: writer, Session: ss, Request: &llm.Request{}}
		_, err := agentloop.Request.Run(kernel.For(e.h.Root(), writer.ID()), context.Background(), args,
			func(_ context.Context, a agentloop.RequestArgs) (*llm.Request, error) { return a.Request, nil })
		return err
	}
	if err := request(child); err != nil {
		t.Fatal(err)
	}
	child.MustAppend(session.TypeAssistantMessage, writer.ID(), session.AssistantMessage{Usage: llm.Usage{InputTokens: 150}})
	for range 2 {
		if err := request(child); err == nil || !strings.Contains(err.Error(), goals.CodeBudgetTokens) {
			t.Fatalf("expected shared budget guard, got %v", err)
		}
	}
	independent, _ := writer.Session()
	if err := request(independent); err != nil {
		t.Fatalf("budget leaked into unrelated session: %v", err)
	}
}

func TestGoalCountsLiveDelegationAndTurnChargesOnlyOnce(t *testing.T) {
	e := start(t, t.TempDir())
	t.Cleanup(e.h.Close)
	a, _ := e.agents.Create(agent.Spec{Name: "Lead"})
	ss, _ := a.Session()
	// A child from a different goal may finish during the current one.
	ss.MustAppend(subagent.TypeSpawned, a.ID(), subagent.SpawnedData{Parent: a.ID(), ParentSession: ss.ID(), Child: "other", ChildSession: "old"})
	if _, err := e.goals.Set(ss.ID(), goals.SetOptions{Objective: "account for all child calls", Authorize: true, NoKickoff: true}); err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(subagent.TypeFinished, a.ID(), subagent.FinishedData{Child: "other", ChildSession: "old", Receipt: &subagent.Receipt{Tokens: 900}})
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "in"})
	charge := llm.ExtraCall{ID: "one", Purpose: "compaction", Agent: a.ID(), Session: ss.ID(), Usage: llm.Usage{InputTokens: 15, OutputTokens: 5}}
	llm.ExtraCallEnded.Emit(e.h.Root(), charge)
	llm.ExtraCallEnded.Emit(e.h.Root(), charge)
	charge.ID = "two"
	charge.Purpose = "suggest"
	llm.ExtraCallEnded.Emit(e.h.Root(), charge)
	charge.ID = "three"
	charge.Purpose = "attempt"
	charge.InputID = "wrong"
	llm.ExtraCallEnded.Emit(e.h.Root(), charge)
	ss.MustAppend(session.TypeAssistantMessage, "writer", session.AssistantMessage{Usage: llm.Usage{InputTokens: 999}})
	c, err := e.agents.Sessions().Fork(ss, ss.LastSeq(), session.Meta{Kind: "subagent", Agents: []string{"writer"}})
	if err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(subagent.TypeSpawned, a.ID(), subagent.SpawnedData{Parent: a.ID(), ParentSession: ss.ID(), Child: "writer", ChildSession: c.ID()})
	c.MustAppend(session.TypeInputQueued, "writer", agent.Input{ID: "child", Session: c.ID(), Agent: "writer"})
	c.MustAppend(session.TypeAssistantMessage, "writer", session.AssistantMessage{Usage: llm.Usage{InputTokens: 240, OutputTokens: 20}})
	c.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Usage: llm.Usage{InputTokens: 999}})
	check := func(want int, cost float64) {
		t.Helper()
		g, err := e.goals.Get(ss.ID())
		if err != nil || g.SpentTokens != want || g.SpentUSD != cost {
			t.Fatalf("spent %d/$%f, want %d/$%f err=%v", g.SpentTokens, g.SpentUSD, want, cost, err)
		}
	}
	check(280, 0)
	done := subagent.FinishedData{Child: "writer", ChildSession: c.ID(), Receipt: &subagent.Receipt{Tokens: 260, USD: 0.5, NestedTokens: 10, NestedUSD: 0.25}}
	ss.MustAppend(subagent.TypeFinished, a.ID(), done)
	ss.MustAppend(subagent.TypeFinished, a.ID(), done)
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{InputID: "in", Status: "completed"})
	charge.ID = "four"
	charge.InputID = "in"
	llm.ExtraCallEnded.Emit(e.h.Root(), charge)
	check(290, 0.75)
}
