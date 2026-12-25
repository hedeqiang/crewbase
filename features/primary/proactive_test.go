package primary

import (
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

func TestBriefNeedsChangesAndBudget(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	s.data.Settings = Settings{Parallel: 1, AutoBrief: true, TokenLimit: 100}
	now := time.Now()
	s.tick(now)
	if len(s.a.Queue()) != 0 {
		t.Fatal("empty brief")
	}
	s.data.Jobs = []Job{{ID: "a", Status: "running"}}
	s.data.Usage = Usage{Day: today(), Tokens: 81}
	s.tick(now)
	if len(s.a.Queue()) != 0 {
		t.Fatal("low budget")
	}
	s.data.Usage.Tokens = 35
	s.tick(now)
	if len(s.a.Queue()) != 1 {
		t.Fatal("missing brief")
	}
	id := s.a.Queue()[0].ID
	s.a.Cancel(id)
	ss, _ := s.a.Session()
	ss.MustAppend(session.TypeTurnStart, s.a.ID(), agentloop.TurnStart{Tag: briefTag, Input: id})
	if _, err := s.prepareBrief(ss, id); err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(session.TypeAssistantMessage, s.a.ID(), session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "update")})
	ss.MustAppend(session.TypeTurnEnd, s.a.ID(), agentloop.TurnEnd{InputID: id, Status: "completed"})
	s.data.Usage.Tokens = 36
	s.tick(now.AddDate(0, 0, 1))
	if len(s.a.Queue()) != 0 {
		t.Fatal("sent unchanged brief")
	}
	s.data.Jobs[0].Status = "blocked"
	s.tick(now.AddDate(0, 0, 1))
	if len(s.a.Queue()) != 1 {
		t.Fatal("missed blocker")
	}
}
func TestRepeatedManualWork(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, _ := s.a.Session()
	add := func(kind string, data any) {
		t.Helper()
		if _, err := ss.Append(kind, s.a.ID(), data); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(id, tag, category, status string) {
		add(session.TypeInputQueued, agent.Input{Session: ss.ID(), ID: id, Tag: tag, Personal: s.a.PersonalAudience("desktop", "owner")})
		add(session.TypeUserMessage, session.UserMessage{InputID: id, To: s.a.ID(), Text: "请检查昨日回调失败的统计报告"})
		add(session.TypeToolResult, session.ToolResultData{Category: category, ToolResult: llm.ToolResult{Name: "read_file"}})
		add(session.TypeAssistantMessage, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "ok")})
		add(session.TypeTurnEnd, agentloop.TurnEnd{InputID: id, Status: status})
	}
	turn("a", "", tools.CategoryRead, "completed")
	turn("b", "", tools.CategoryRead, "failed")
	turn("c", "job:foo", tools.CategoryRead, "completed")
	turn("d", "", tools.CategoryPublish, "completed")
	if s.Overview(true).Suggestion != nil {
		t.Fatal("counted unattended or unsafe work")
	}
	turn("e", "", tools.CategoryRead, "completed")
	v := s.Overview(true).Suggestion
	if v == nil || v.Count != 2 || v.Upto != ss.LastSeq()-1 || s.Overview(false).Suggestion != nil {
		t.Fatalf("wrong anchor or audience: %+v", v)
	}
	if _, err := s.update(action{Action: "snooze", ID: v.ID}); err != nil {
		t.Fatal(err)
	}
	if s.Overview(true).Suggestion != nil || s.suggest(s.snapshot(), time.Now().Add(31*24*time.Hour)) == nil {
		t.Fatal("cooldown")
	}
	s.data.Dismissed = nil
	if err := s.hideSuggestion(v.ID, true); err != nil {
		t.Fatal(err)
	}
	if s.suggest(s.snapshot(), time.Now().AddDate(2, 0, 0)) != nil {
		t.Fatal("ignored dismissal")
	}
}
