package primary

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestDigestKeepsBlockersAndCountsOverflow(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	s.data.Jobs = []Job{
		{ID: "blocked", Status: "blocked", Evidence: []string{"private evidence"}},
		{ID: "live", Status: "running"},
		{ID: "lost", Status: "completed", Background: true, Report: "failed", ReportInput: "private input"},
		{ID: "waiting", Status: "completed", Background: true, Report: "queued"},
	}
	for i := range 12 {
		s.data.Jobs = append(s.data.Jobs, Job{ID: fmt.Sprintf("done-%d", i), Status: "completed"})
	}
	var got struct {
		Jobs         []Job
		OmittedSteps map[string]int
	}
	raw := overviewPage(s.Overview(false), 1).text()
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range got.Jobs {
		ids = append(ids, j.ID)
	}
	if len(ids) != 10 || !slices.Equal(ids[:5], []string{"lost", "blocked", "waiting", "live", "done-11"}) || got.OmittedSteps["completed"] != 6 {
		t.Fatalf("digest jobs %v, omitted %v", ids, got.OmittedSteps)
	}
	if strings.Contains(raw, "private") {
		t.Fatal("exposed internal references")
	}
	if all := s.Overview(true).Jobs; len(all) != 16 || all[0].ID != "done-11" || len(all[15].Evidence) != 1 {
		t.Fatal("digest changed the full overview")
	}
}

func TestDigestCurrentRevisionPerSession(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	s.data.Jobs = []Job{
		{ID: "old", Session: "a", Matter: "report", Version: 1, Status: "blocked"},
		{ID: "other", Session: "b", Matter: "report", Version: 1, Status: "interrupted"},
		{ID: "fixed", Session: "a", Matter: "report", Version: 2, Status: "completed"},
		{ID: "second", Session: "a", Matter: "report", Version: 2, Status: "completed"},
		{ID: "cancelled", Session: "a", Matter: "stopped", Version: 2, Status: "cancelled"},
		{ID: "late", Session: "a", Matter: "stopped", Version: 1, Status: "failed"},
	}
	var v Overview
	if err := json.Unmarshal([]byte(overviewPage(s.Overview(false), 1).text()), &v); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range v.Jobs {
		ids = append(ids, j.ID)
	}
	if !slices.Equal(ids, []string{"other", "second", "fixed", "cancelled"}) {
		t.Fatalf("digest jobs %v", ids)
	}
	key := briefKey(s.Overview(false))
	s.data.Jobs[0].Status = "failed"
	if briefKey(s.Overview(false)) != key {
		t.Fatal("superseded result triggered a brief")
	}
}

func TestBriefNoticesFailedDelivery(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	s.data.Settings.AutoBrief = true
	s.data.Jobs = []Job{{ID: "work", Status: "completed", Background: true, Report: "waiting"}}
	s.data.BriefKey = briefKey(s.Overview(false))
	s.data.Jobs[0].Report = "queued"
	s.tick(time.Now())
	if len(s.a.Queue()) != 0 {
		t.Fatal("queue progress alone triggered a brief")
	}
	s.data.Jobs[0].Report = "failed"
	s.tick(time.Now())
	if len(s.a.Queue()) != 1 {
		t.Fatal("missed failed delivery after successful execution")
	}
}

func TestDigestOverflowByStage(t *testing.T) {
	jobs := []Job{
		{Status: "completed", Background: true, Report: "delivered", ReplySeq: 9},
		{Status: "completed", Background: true, Report: "delivered"},
		{Status: "reviewing"},
		{Status: "cancelled", Report: "failed"},
	}
	for i := range 11 {
		jobs = append(jobs, Job{ID: fmt.Sprint(i), Status: "failed"})
	}
	shown, omitted := jobPage(jobs, 1)
	if len(shown) != 10 || shown[0].ID != "0" || shown[9].ID != "9" ||
		omitted["needsFollowUp"] != 1 || omitted["inProgress"] != 2 ||
		omitted["completed"] != 1 || omitted["cancelled"] != 1 {
		t.Fatalf("shown %d, omitted %v", len(shown), omitted)
	}
}

func TestBriefReceiptRequiresVisibleSuccess(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, _ := s.a.Session()
	id := s.a.ID()
	s.data.Jobs = []Job{{ID: "j", Status: "blocked"}}
	add := func(input, status, reply string) int64 {
		start := ss.MustAppend(session.TypeTurnStart, id, agentloop.TurnStart{Input: input, Tag: briefTag})
		if _, err := s.prepareBrief(ss, input); err != nil {
			t.Fatal(err)
		}
		ss.MustAppend(session.TypeAssistantMessage, id, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, reply)})
		ss.MustAppend(session.TypeTurnEnd, id, agentloop.TurnEnd{InputID: input, Status: status})
		return start.Seq
	}
	add("a", "failed", "partial")
	add("b", "completed", " ")
	if len(briefHistory(ss, id).Steps) > 0 {
		t.Fatal("partial receipt")
	}
	from := add("c", "completed", "ok")
	if len(changes(s.Overview(false), briefHistory(ss, id))) != 0 {
		t.Fatal("missing receipt")
	}
	ss.MustAppend(session.TypeRewind, id, session.RewindData{From: from})
	if len(briefHistory(ss, id).Steps) > 0 {
		t.Fatal("rewound receipt")
	}
}

func TestBriefNeverReplaysStalePage(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, _ := s.a.Session()
	id := s.a.ID()
	for i := range 11 {
		code := fmt.Sprintf("JOB-%02d", i)
		s.data.Jobs = append(s.data.Jobs, Job{ID: code, Title: code, Status: "blocked"})
	}
	page := overviewPage(s.Overview(false), 1)
	next := overviewPage(s.Overview(false), page.NextPage)
	if page.NextPage != 2 || len(page.Jobs) != 10 || next.NextPage != 0 || len(next.Jobs) != 1 || next.Jobs[0].ID != "JOB-00" {
		t.Fatal("pagination")
	}
	for i := range 2 {
		input := fmt.Sprint(i)
		s.current = agent.Input{Session: ss.ID(), ID: input, Tag: briefTag}
		ss.MustAppend(session.TypeTurnStart, id, agentloop.TurnStart{Tag: briefTag, Input: input})
		req, err := s.request(t.Context(), agentloop.RequestArgs{Agent: s.a, Session: ss, Request: &llm.Request{System: "stale", Messages: []llm.Message{llm.TextMessage(llm.RoleAssistant, "stale JOB-10")}}}, func(_ context.Context, x agentloop.RequestArgs) (*llm.Request, error) { return x.Request, nil })
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Messages) != 1 || strings.Contains(req.System+req.Messages[0].Text(), "stale") || strings.Contains(req.Messages[0].Text(), "JOB-00") != (i == 1) || strings.Contains(req.Messages[0].Text(), "JOB-10") != (i == 0) {
			t.Fatalf("wrong page %d", i)
		}
		ss.MustAppend(session.TypeAssistantMessage, id, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "ok")})
		ss.MustAppend(session.TypeTurnEnd, id, agentloop.TurnEnd{InputID: input, Status: "completed"})
	}
}

func TestBriefSurfacesUnseenBlockersBeforeRepeatChanges(t *testing.T) {
	seen := briefPlan{Steps: map[string]string{}}
	var v Overview
	for i := range pageSize {
		j := Job{ID: fmt.Sprint(i), Status: "blocked"}
		seen.Steps[j.ID] = stepKey(j)
		j.Status = "failed"
		v.Jobs = append(v.Jobs, j)
	}
	v.Jobs = append(v.Jobs, Job{ID: "done", Status: "completed"},
		Job{ID: "delivery", Status: "completed", Background: true, Report: "failed"},
		Job{ID: "cancel", Status: "cancelled", Matter: "m", Version: 2},
		Job{ID: "old", Status: "failed", Matter: "m", Version: 1})
	v.Jobs = changes(v, seen)
	first := overviewPage(v, 1)
	if len(v.Jobs) != 12 || len(first.Jobs) != pageSize || first.Jobs[0].ID != "delivery" || first.Jobs[9].ID != "8" || first.OmittedSteps["needsFollowUp"] != 1 || first.OmittedSteps["completed"] != 1 {
		t.Fatalf("priority lost %+v", first)
	}
}

func TestBriefGroupsByExecutionAndDeliveryWithoutInternalFields(t *testing.T) {
	page := overviewPage(Overview{
		Signals: []Signal{{Session: "hidden", Kind: "goal", Title: "launch", Status: "active"}},
		Jobs: []Job{
			{ID: "hidden", Title: "A", Status: "completed", Background: true, Report: "failed", Input: "hidden", ChildSession: "hidden"},
			{Title: "B", Status: "failed", Issue: "failed validation", Attempts: 12},
			{Title: "C", Status: "failed"},
		},
	}, 1)
	v := page.briefText()
	for _, want := range []string{"launch", `"execution":"completed","delivery":"failed","count":1`, `"execution":"failed","count":2`, "failed validation"} {
		if !strings.Contains(v, want) {
			t.Fatalf("missing %s in %s", want, v)
		}
	}
	if strings.Contains(v, "hidden") || strings.Contains(v, "attempts") {
		t.Fatalf("leaked metadata %s", v)
	}
}
