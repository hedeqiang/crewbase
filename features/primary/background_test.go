package primary

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
)

func backgroundEnv(t *testing.T, root string, run func(subagent.Request) subagent.Result) *Service {
	t.Helper()
	s := openTestPrimary(t, root)
	ss, err := s.a.Session()
	if err != nil {
		t.Fatal(err)
	}
	s.current = agent.Input{ID: "owner", Text: "research only", Agent: s.a.ID(), Session: ss.ID(), Personal: s.a.PersonalAudience("desktop", "owner")}
	s.a.SetCurrent(s.current.ID, func() {})
	s.data.Settings = Settings{Parallel: 2, Review: true}
	s.children = subagent.NewService(subagent.Limits{})
	if err := s.children.Register(s.c, &scriptedWorker{run: run}); err != nil {
		t.Fatal(err)
	}
	return s
}
func submitRead(t *testing.T, s *Service) Job {
	t.Helper()
	ss, _ := s.a.Session()
	r, err := s.coordinate(t.Context(), tools.Call{Agent: s.a.ID(), Session: ss, Mode: agent.ModeHost, Args: []byte(`{"background":true,"tasks":[{"id":"a","task":"lookup"}]}`)})
	if err != nil || r.IsError || !strings.Contains(r.Content, "queued") {
		t.Fatal(err, r)
	}
	jobs := s.snapshot().Jobs
	return jobs[len(jobs)-1]
}
func TestDetachedLifecycle(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		if r.Mode != agent.ModeReadOnly || r.OwnerConfirmed {
			t.Errorf("widened job: %+v", r)
		}
		if r.Instructions != "" {
			return subagent.Result{Output: "PASS"}
		}
		close(started)
		<-release
		return subagent.Result{Output: "done"}
	})
	first := submitRead(t, s)
	s.a.SetCurrent("", nil)
	done := make(chan struct{})
	go func() { defer close(done); s.runWork(t.Context(), first) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker failed to start")
	}
	s.current.ID = "second"
	s.a.SetCurrent("second", func() {})
	second := submitRead(t, s)
	s.a.SetCurrent("", nil)
	close(release)
	<-done
	if second.Matter == first.Matter || s.snapshot().Jobs[0].Status != "completed" {
		t.Fatal(s.snapshot().Jobs)
	}
	if err := s.stopMatter(second.Matter); err != nil {
		t.Fatal(err)
	}
	s.runWork(t.Context(), second)
	before := s.snapshot().Jobs
	s.reportWork(before)
	// Crash after the durable input but before the delivered flag.
	if len(s.a.Queue()) != 1 {
		t.Fatal(s.a.Queue())
	}
	input, ok := s.a.Claim()
	if !ok {
		t.Fatal("report missing")
	}
	s.a.SetCurrent("", nil)
	s.reportWork(before)
	if len(s.a.Queue()) != 0 || !strings.HasPrefix(input.Tag, reportTag) || s.snapshot().Jobs[1].Status != "cancelled" {
		t.Fatal(s.snapshot())
	}
}
func TestResumeOnlyUnfinishedReview(t *testing.T) {
	root := t.TempDir()
	s := backgroundEnv(t, root, func(r subagent.Request) subagent.Result { panic("should not execute") })
	j := submitRead(t, s)
	ss, _ := s.a.Session()
	ev, err := ss.Append(submitted, s.a.ID(), submission{workRef: workRef{j.ID, j.Version}, Output: "arrived"})
	if err != nil {
		t.Fatal(err)
	}
	j.Submission = ev.Seq
	j.Status = "reviewing"
	j.Attempts = 1
	if err = s.record(j); err != nil {
		t.Fatal(err)
	}
	s.a.SetCurrent("", nil)
	calls := 0
	// Reopen the disk-backed session with a fresh registry and no active turn.
	next := backgroundEnv(t, root, func(r subagent.Request) subagent.Result {
		calls++
		if !strings.Contains(r.Task, "Evaluate this submission") || !strings.Contains(r.RevisionContextText, "arrived") {
			t.Error("worker replayed or result lost")
		}
		return subagent.Result{Output: "PASS"}
	})
	next.a.SetCurrent("", nil)
	raw, err := os.ReadFile(next.path)
	if err != nil || json.Unmarshal(raw, &next.data) != nil || len(next.data.Jobs) != 1 {
		t.Fatal("missing persisted work", err)
	}
	next.runWork(t.Context(), next.data.Jobs[0])
	if calls != 1 || next.snapshot().Jobs[0].Status != "completed" {
		t.Fatal(calls, next.snapshot().Jobs)
	}
}
func TestDetachedLimits(t *testing.T) {
	for _, task := range []assignment{{Write: true}, {Agent: "other"}, {After: []string{"one"}}, {Checks: []string{"test:make test"}}} {
		if backgroundTask(task) {
			t.Fatal(task)
		}
	}
	s := &Service{}
	if !s.acquire(t.Context(), true) {
		t.Fatal("writer")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.acquire(ctx, false) {
		t.Fatal("reader overlapped writer")
	}
	s.release(true)
	jobs := make([]Job, 102)
	jobs[0].Status = "reviewing"
	jobs[1].Pending = true
	if kept := keepJobs(jobs); len(kept) != 100 || !pendingWork(kept[0]) || !kept[1].Pending {
		t.Fatal(kept)
	}
}

func TestClearRetiresBackgroundWork(t *testing.T) {
	s := backgroundEnv(t, t.TempDir(), func(subagent.Request) subagent.Result { t.Error("retired job ran"); return subagent.Result{} })
	agent.ConversationCleared.Listen(s.c, s.retire)
	j := submitRead(t, s)
	s.a.SetCurrent("", nil)
	if _, err := s.a.ClearConversation(j.Session); err != nil {
		t.Fatal(err)
	}
	s.runWork(t.Context(), j)
	if len(s.snapshot().Jobs) != 0 || len(s.a.Queue()) != 0 {
		t.Fatal("cleared work resurfaced")
	}
}

func TestCoalesceAcceptedReportsAfterTyping(t *testing.T) {
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		if r.Instructions != "" {
			return subagent.Result{Output: "PASS"}
		}
		return subagent.Result{Output: "ready"}
	})
	one := submitRead(t, s)
	s.current.ID = "next"
	s.a.SetCurrent("next", func() {})
	two := submitRead(t, s)
	s.a.SetCurrent("", nil)
	for _, j := range []Job{one, two} {
		s.runWork(t.Context(), j)
	}
	jobs := s.snapshot().Jobs
	if _, err := s.update(action{Action: "composing", Session: one.Session}); err != nil {
		t.Fatal(err)
	}
	s.reportWork(jobs)
	if len(s.a.Queue()) != 0 {
		t.Fatal("interrupted typing")
	}
	s.typingUntil.Store(0)
	s.reportWork(jobs)
	queue := s.a.Queue()
	if len(queue) != 1 || !strings.Contains(queue[0].Tag, one.ID) || !strings.Contains(queue[0].Tag, two.ID) || strings.Count(queue[0].Text, "ready") != 2 {
		t.Fatalf("should deliver together: %+v", queue)
	}
}
