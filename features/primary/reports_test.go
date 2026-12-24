package primary

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestReportRetryAndReceipt(t *testing.T) {
	calls := 0
	text := strings.Repeat("测", 2000) + "尾部例外"
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		calls++
		if r.Instructions == "" {
			return subagent.Result{Output: text}
		}
		var v struct{ Result string }
		if err := json.Unmarshal([]byte(r.RevisionContextText), &v); err != nil || v.Result != text {
			t.Fatal("reviewer received partial output", err)
		}
		return subagent.Result{Output: "PASS"}
	})
	j := submitRead(t, s)
	current := func() Job { return s.snapshot().Jobs[0] }
	s.a.SetCurrent("", nil)
	s.runWork(t.Context(), j)
	if !current().Pending || current().Report != "waiting" || current().ReplySeq != 0 {
		t.Fatal(current())
	}
	s.reportWork(s.snapshot().Jobs)
	in, ok := s.a.Claim()
	if !ok || !s.validReport(in) || current().Report != "queued" || current().ReplySeq != 0 {
		t.Fatal(current())
	}
	s.finishReport(agentloop.TurnEndEvent{Agent: s.a.ID(), Session: j.Session, Input: in, TurnEnd: agentloop.TurnEnd{Status: "failed"}})
	s.a.SetCurrent("", nil)
	if current().Report != "failed" || current().Status != "completed" {
		t.Fatal(current())
	}
	v, err := s.update(action{ID: j.ID, Version: j.Version, Action: "result"})
	if err != nil || v.(map[string]any)["text"] != text {
		t.Fatal("missing original result", err)
	}
	if _, err := s.update(action{ID: j.ID, Version: j.Version + 1, Action: "report"}); err == nil {
		t.Fatal("wrong version")
	}
	again := action{ID: j.ID, Version: j.Version, Action: "report"}
	if _, err := s.update(again); err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(again); err == nil {
		t.Fatal("double retry")
	}
	s.reportWork(s.snapshot().Jobs)
	second, ok := s.a.Claim()
	if !ok || s.validReport(in) || !s.validReport(second) || second.ID == in.ID || calls != 2 {
		t.Fatal("retry reran work or trusted stale receipt", current())
	}
	ss, _ := s.a.Session()
	ss.Append(session.TypeTurnStart, s.a.ID(), agentloop.TurnStart{Input: second.ID, Tag: second.Tag})
	msg, err := ss.Append(session.TypeAssistantMessage, s.a.ID(), session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "final")})
	if err != nil {
		t.Fatal(err)
	}
	ss.Append(session.TypeTurnEnd, s.a.ID(), agentloop.TurnEnd{InputID: second.ID, Status: "completed"})
	s.a.SetCurrent("", nil)
	// A crash after the message commit but before TurnEnded must recover it.
	if err := s.restoreReports(true); err != nil {
		t.Fatal(err)
	}
	if current().Report != "delivered" || current().ReplySeq != msg.Seq || len(s.a.Queue()) != 0 {
		t.Fatal(current())
	}
	if _, err := s.update(again); err == nil {
		t.Fatal("already delivered")
	}
}

func TestReviewCoverage(t *testing.T) {
	for _, rv := range []string{"REVISE fix it", "REVISE: fix it", "REVISE：缺少明细"} {
		if !reviseVerdict.MatchString(rv) {
			t.Fatal(rv)
		}
	}
	for _, rv := range []string{"REVISED", "REVISE", "PASS", "maybe REVISE x"} {
		if reviseVerdict.MatchString(rv) {
			t.Fatal(rv)
		}
	}
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		if r.Instructions != "" {
			t.Fatal("oversized submission reached reviewer")
		}
		return subagent.Result{Output: strings.Repeat("x", reviewBytes+1)}
	})
	j := submitRead(t, s)
	s.a.SetCurrent("", nil)
	s.runWork(t.Context(), j)
	if got := s.snapshot().Jobs[0]; got.Issue != "coverage" || got.Status != "blocked" || got.Reviewed {
		t.Fatal(got)
	}
}

func TestStopQueuedReport(t *testing.T) {
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		if r.Instructions != "" {
			return subagent.Result{Output: "PASS"}
		}
		return subagent.Result{Output: "ok"}
	})
	j := submitRead(t, s)
	s.a.SetCurrent("", nil)
	s.runWork(t.Context(), j)
	s.reportWork(s.snapshot().Jobs)
	in, ok := s.a.Claim()
	if !ok || !s.validReport(in) {
		t.Fatal("no active report")
	}
	if err := s.stopMatter(j.Matter); err != nil {
		t.Fatal(err)
	}
	if s.validReport(in) || pendingWork(s.snapshot().Jobs[0]) {
		t.Fatal("cancelled report remained active")
	}
}
