package primary

import (
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/git"
	"github.com/hedeqiang/crewbase/features/library"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/gitcli"
)

func TestDayUsesOnlyFinalVisibleOwnerReplies(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, _ := s.a.Session()
	a := s.a
	owner := a.PersonalAudience("desktop", "owner")
	w := dayWindow{time.Now().Add(-time.Hour), time.Now().Add(time.Hour)}
	add := func(kind string, data any) int64 {
		ev, err := ss.Append(kind, a.ID(), data)
		if err != nil {
			t.Fatal(err)
		}
		return ev.Seq
	}
	turn := func(id, audience, text, status string) int64 {
		add(session.TypeInputQueued, agent.Input{ID: id, Personal: audience, Session: ss.ID()})
		add(session.TypeTurnStart, agentloop.TurnStart{Input: id})
		add(session.TypeToolResult, session.ToolResultData{})
		seq := add(session.TypeAssistantMessage, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, text)})
		add(session.TypeTurnEnd, agentloop.TurnEnd{InputID: id, Status: status})
		return seq
	}
	query := func() []dayEntry { return s.day(t.Context(), w, a.Spec().TeamID(), "").Entries }
	turn("private", "another", "another user", "completed")
	turn("draft", owner, "partial", "failed")
	turn("start", owner, "queued", "completed")
	report := turn("report", "", "three checks passed", "completed")
	j := Job{Session: ss.ID(), ID: "work1", Matter: "m", Input: "start", Version: 1, Background: true, Report: "delivered", Status: "completed", ReportInput: "report", ReplySeq: report, Scope: a.VerificationScope(ss.ID())}
	j2 := j
	j2.ID, j2.Matter = "work2", "n"
	s.data.Jobs = []Job{j, j2}
	if got := query(); len(got) != 1 || got[0].Seq != report {
		t.Fatalf("merged report: %+v", got)
	}
	s.data.Jobs[0].Scope = "other-workspace"
	s.data.Jobs[1].ReplySeq++
	if rows := query(); len(rows) != 0 {
		t.Fatal("stale report", rows)
	}
	const release = "https://github.com/org/repo/releases/tag/v1.2.3"
	seq := turn("main", owner, "已发布 [v1.2.3]("+release+")", "completed")
	if got := query(); len(got) != 1 || got[0].Release != release || got[0].Seq != seq {
		t.Fatal(got)
	}
	if got := s.day(t.Context(), w, a.Spec().TeamID(), "unpaired"); len(got.Entries) != 0 {
		t.Fatal("device not scoped")
	}
	add(session.TypeRewind, session.RewindData{From: seq})
	if got := query(); len(got) != 0 {
		t.Fatal("withdrawn reply", got)
	}
	if w.includes(w.until) || !w.includes(w.from) {
		t.Fatal("wrong midnight boundary")
	}
	req := &gateway.Request{HTTP: httptest.NewRequest("GET", "/api/primary?from=invalid", nil)}
	if _, err := s.today(t.Context(), req); err == nil {
		t.Fatal("invalid date accepted")
	}
}

func TestDayLibraryAndRoutine(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	if _, err := s.c.Host().Load(library.Plugin, kernel.LoadOptions{Config: map[string]any{"root": t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	l := kernel.Use[*library.Service](s.c, library.ServiceKey)
	ss, _ := s.a.Session()
	team := s.a.Spec().TeamID()
	for _, item := range []struct{ team, source, name string }{{team, library.SourceGenerated, "chart.txt"}, {team, library.SourceUpload, "input.txt"}, {"another", library.SourceAgent, "other.txt"}} {
		_, err := l.Add(t.Context(), library.AddRequest{Team: item.team, Agent: s.a.ID(), Session: ss.ID(), Name: item.name, Source: item.source, Data: []byte(item.name)})
		if err != nil {
			t.Fatal(err)
		}
	}
	w := dayWindow{time.Now().Add(-time.Hour), time.Now().Add(time.Hour)}
	day := s.day(t.Context(), w, team, "")
	if len(day.Entries) != 1 || day.Entries[0].Title != "chart.txt" || day.Entries[0].File == 0 {
		t.Fatalf("documents %+v", day)
	}
	rt := routines.Routine{Session: ss.ID(), ID: "routine", Name: "monitor", Agent: s.a.ID()}
	for _, status := range []string{"quiet", "failed", "attention", "incomplete"} {
		ss.Append(session.TypeTurnStart, rt.Agent, agentloop.TurnStart{Input: status})
		ss.Append(session.TypeAssistantMessage, rt.Agent, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, status)})
		ss.Append(session.TypeTurnEnd, rt.Agent, agentloop.TurnEnd{InputID: status, Status: "completed"})
		ss.Append(routines.TypeRun, rt.Agent, routines.Run{Routine: rt.ID, Input: status, Ended: time.Now(), Status: status, Summary: "output " + status})
	}
	day.collectRoutine(w, rt, ss)
	if len(day.Entries) != 5 || day.Entries[4].Summary != "output incomplete" || day.Entries[1].Status != "quiet" || day.Entries[2].Summary != "" || !strings.Contains(day.Entries[3].Summary, "attention") || day.Entries[3].Seq == 0 {
		t.Fatal(day)
	}
}

func TestDayCarriesOnlyOutstandingWorkAcrossMidnight(t *testing.T) {
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := dayWindow{midnight, midnight.AddDate(0, 0, 1)}
	events := []session.Event{
		{Time: midnight.Add(-time.Hour), Agent: "a", Type: session.TypeInputQueued, Data: []byte(`{"id":"old"}`)},
		{Time: midnight.Add(-time.Minute), Agent: "a", Type: session.TypeInputQueued, Data: []byte(`{"id":"task"}`)},
		{Time: midnight.Add(-time.Second), Agent: "a", Type: session.TypeTurnStart, Data: []byte(`{"input":"task"}`)},
		{Time: midnight, Agent: "a", Type: session.TypeTurnEnd, Data: []byte(`{"input":"task","status":"completed"}`)},
	}
	if got := w.recent(events, "a"); len(got) != 3 || got[0].Time != events[1].Time {
		t.Fatal(got)
	}
	if got := w.recent(events[:3], "a"); len(got) != 0 {
		t.Fatal("no current activity", got)
	}
	for _, bad := range []string{"https://github.com.evil/a/b/releases/tag/v1", "https://github.com/a/b/releases/tag/v1/../../other", "https://github.com/a/b/releases/download/v1/item", "https://github.com/a/b/releases/tag/v1%20test"} {
		if got := releaseURL(bad); got != "" {
			t.Fatal(got)
		}
	}
}

func TestDayReviewFollowsCurrentRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s := openTestPrimary(t, t.TempDir())
	for _, sp := range []kernel.Spec{gitcli.Plugin, git.Plugin} {
		if _, err := s.c.Host().Load(sp, kernel.LoadOptions{Config: map[string]any{"root": t.TempDir()}}); err != nil {
			t.Fatal(err)
		}
	}
	g := kernel.Use[*git.Service](s.c, git.ServiceKey)
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"checkout", "-B", "main"}, {"commit", "--allow-empty", "-m", "initial"}, {"checkout", "-b", "topic"}, {"commit", "--allow-empty", "-m", "feature"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	if err := s.a.SetProjectDir(dir); err != nil {
		t.Fatal(err)
	}
	review, err := g.Open(t.Context(), git.OpenRequest{Author: "agent:" + s.a.ID(), Session: s.a.Spec().Session, Dir: dir, Source: "topic", Target: "main", Title: "new changes", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	w := dayWindow{time.Now().Add(-time.Hour), time.Now().Add(time.Hour)}
	day := s.day(t.Context(), w, s.a.Spec().TeamID(), "")
	if len(day.Entries) != 1 || day.Entries[0].Review != review.ID || day.Entries[0].Session != s.a.Spec().Session {
		t.Fatal(day)
	}
	if err := s.a.SetProjectDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if len(s.day(t.Context(), w, s.a.Spec().TeamID(), "").Entries) != 0 {
		t.Fatal("showed review from former repository")
	}
}
