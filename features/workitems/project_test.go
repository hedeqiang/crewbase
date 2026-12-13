package workitems

import (
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestProject(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	st, _ := session.NewStore(h, "")
	ss, _ := st.Create(session.Meta{Kind: "agent", Agents: []string{"a"}})
	log := func(k string, v any) { ss.MustAppend(k, "a", v) }
	check := func(key, want string) Item {
		t.Helper()
		for _, i := range project("a", ss.ID(), ss.View()) {
			if i.ID == key {
				if i.Status != want {
					t.Fatal(i, want)
				}
				return i
			}
		}
		t.Fatal("missing", key)
		return Item{}
	}
	log(session.TypeInputQueued, agent.Input{ID: "one", Session: ss.ID(), Text: "test"})
	log(session.TypeInputClaimed, map[string]string{"id": "one"})
	msg := ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "test"})
	log(session.TypeTurnStart, agentloop.TurnStart{Input: "one"})
	log(session.TypeToolResult, llm.ToolResult{Name: "test", IsError: true})
	log(session.TypeAssistantMessage, session.AssistantMessage{Message: llm.TextMessage("assistant", "done")})
	log(session.TypeTurnEnd, agentloop.TurnEnd{Status: "completed"})
	i := check("one", "blocked")
	log(TypeReview, Review{"one", i.Seq, "accepted"})
	check("one", "blocked")
	log(TypeReview, Review{"one", i.Seq, "resolved"})
	check("one", "resolved")
	if len(i.Evidence) != 1 || !i.Evidence[0].Failed {
		t.Fatal(i)
	}
	log(session.TypeInputQueued, agent.Input{ID: "again", Session: ss.ID(), Text: "retry"})
	log(session.TypeTurnStart, agentloop.TurnStart{Input: "again"})
	log(session.TypeToolResult, llm.ToolResult{Name: "test"})
	log(session.TypeAssistantMessage, session.AssistantMessage{Message: llm.TextMessage("assistant", "done")})
	log(session.TypeTurnEnd, agentloop.TurnEnd{Status: "completed"})
	i = check("again", "review")
	log(TypeReview, Review{"again", i.Seq + 1, "accepted"})
	check("again", "review")
	log(TypeReview, Review{"again", i.Seq, "returned"})
	check("again", "returned")
	log(session.TypeRewind, session.RewindData{From: msg.Seq})
	if items := project("a", ss.ID(), ss.View()); len(items) != 0 {
		t.Fatal(items)
	}
	log(session.TypeInputQueued, agent.Input{ID: "two", Session: ss.ID(), Tag: "followup:x", Text: "reminder\n\ncheck\n\nnote"})
	log(session.TypeInputClaimed, map[string]string{"id": "two"})
	log(session.TypeTurnStart, agentloop.TurnStart{Input: "two", Tag: "followup:x"})
	log(session.TypeTurnEnd, agentloop.TurnEnd{Status: "failed", Error: "offline"})
	if i := check("followup:x", "failed"); i.Title != "check" || i.Detail != "offline" {
		t.Fatal(i)
	}
	log(taskboard.TypeTask, taskboard.Task{ID: "1", Status: "doing"})
	log(taskboard.TypeTask, taskboard.Task{ID: "1", Status: "blocked"})
	check("task:1", "blocked")
	log(subagent.TypeSpawned, subagent.SpawnedData{ParentSession: ss.ID(), Parent: "a", Child: "b", ChildSession: "child"})
	log(subagent.TypeFinished, subagent.FinishedData{Child: "b", ChildSession: "child", StopReason: "completed"})
	check("child:child", "review")
	log(subagent.TypeReviewed, subagent.ReviewData{ChildSession: "child", Decision: "accepted"})
	check("child:child", "accepted")
}
