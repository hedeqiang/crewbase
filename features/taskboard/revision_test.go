package taskboard

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/router"
	runner "github.com/hedeqiang/crewbase/features/subagent"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type revisionEnv struct {
	*Service
	c      *kernel.Context
	parent *session.Session
	lead   *agent.Agent
}

func revisionSetup(t *testing.T) revisionEnv {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, spec := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, llm.Plugin, mock.Plugin, router.Plugin, agent.Plugin, agentloop.Plugin, subagent.Plugin, runner.RunnerPlugin, runner.LocalPlugin, runner.ForkPlugin, runner.DelegatePlugin, Plugin} {
		var opts kernel.LoadOptions
		if spec.Name == agent.Plugin.Name {
			opts.Config = map[string]any{"root": t.TempDir(), "defaultModels": []string{"mock/default"}}
		}
		if _, err := h.Load(spec, opts); err != nil {
			t.Fatal(err)
		}
	}
	c := h.Root()
	adapter, _ := kernel.Use[*llm.Registry](c, llm.ServiceKey).Get("mock")
	adapter.(*mock.Adapter).Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "verified "+req.Agent)}, nil
	}
	agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)
	a, err := agents.Create(agent.Spec{Name: "Lead"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = agents.Create(agent.Spec{Name: "Dev"}); err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	return revisionEnv{kernel.Use[*Service](c, ServiceKey), c, ss, a}
}

func (e revisionEnv) run(t *testing.T, child, brief string) string {
	t.Helper()
	title := "same board title"
	task, err := e.Add(e.parent.ID(), Actor{Agent: e.lead.ID()}, Change{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"task_id": task.ID, "task": brief, "agent": child})
	call := tools.Call{Name: "delegate", ID: "call-" + task.ID, Args: args, Session: e.parent, Agent: e.lead.ID(), Mode: agent.ModeReadOnly}
	if res := kernel.Use[*tools.Registry](e.c, tools.ServiceKey).Run(t.Context(), e.c, call).Result; res.IsError {
		t.Fatal(res.Content)
	}
	ev, _ := e.parent.Last(subagent.TypeSpawned)
	var run subagent.SpawnedData
	if err := ev.Decode(&run); err != nil || run.Revision == nil {
		t.Fatalf("missing binding: %+v %v", run, err)
	}
	return run.ChildSession
}

func (e revisionEnv) giveBack(t *testing.T, child, note string) int64 {
	t.Helper()
	d := subagent.ReviewData{ChildSession: child, Member: "author", Name: "Same", Decision: "returned", Note: note}
	if _, err := e.review(e.parent.ID(), d); err != nil {
		t.Fatal(err)
	}
	return e.parent.LastSeq()
}

func (e revisionEnv) launch(ctx context.Context, child string, seq int64) (revisionResult, error) {
	return e.revise(ctx, e.c, e.parent.ID(), child, "author", seq, func(subagent.SpawnedData) bool { return true })
}

func (e revisionEnv) wait(t *testing.T, id string) delivery {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if d, err := e.delivery(e.parent.ID(), id, "author"); err == nil {
			return d
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("revision did not finish")
	return delivery{}
}

func TestReviewedRevisionChain(t *testing.T) {
	e := revisionSetup(t)
	brief := strings.Repeat("核实金额 ", 120) + "order-1"
	original := e.run(t, "dev", brief)
	other := e.run(t, "", "order-2")
	seq := e.giveBack(t, original, " check network ")
	if e.giveBack(t, original, "check network") != seq {
		t.Fatal("duplicate note appended")
	}
	if _, err := e.launch(t.Context(), other, seq); err == nil {
		t.Fatal("unrelated child")
	}
	if _, err := e.revise(t.Context(), e.c, e.parent.ID(), original, "other", seq, func(subagent.SpawnedData) bool { return true }); err == nil {
		t.Fatal("another member used the review")
	}
	if _, err := e.review(e.parent.ID(), subagent.ReviewData{ChildSession: original, Member: "other", Decision: "returned", Note: "other feedback"}); err != nil {
		t.Fatal(err)
	}
	competing := e.parent.LastSeq()
	next := e.giveBack(t, original, "verify receipt")
	if _, err := e.launch(t.Context(), original, seq); err == nil {
		t.Fatal("accepted stale decision")
	}
	if _, err := e.revise(t.Context(), e.c, e.parent.ID(), original, "author", next, func(subagent.SpawnedData) bool { return false }); err == nil {
		t.Fatal("access check skipped")
	}
	var wg sync.WaitGroup
	ids := make(chan string, 6)
	for range cap(ids) {
		wg.Go(func() {
			if r, err := e.launch(t.Context(), original, next); err == nil {
				ids <- r.ChildSession
			}
		})
	}
	wg.Wait()
	close(ids)
	var id string
	for got := range ids {
		if id != "" && id != got {
			t.Fatal("duplicate runs")
		}
		id = got
	}
	if id == "" {
		t.Fatal("no revision admitted")
	}
	if _, err := e.revise(t.Context(), e.c, e.parent.ID(), original, "other", competing, func(subagent.SpawnedData) bool { return true }); err != errNewRevision {
		t.Fatal("different review claimed a successor", err)
	}
	d := e.wait(t, id)
	if d.run.TaskID != "1" || d.run.Child != "dev" || d.run.Revision.Previous != original || d.run.Revision.ReviewSeq != next || d.reviewSeq != 0 {
		t.Fatal(d.run)
	}
	if _, err := e.review(e.parent.ID(), subagent.ReviewData{ChildSession: original, Member: "author", Decision: "accepted"}); err == nil {
		t.Fatal("modified historical review")
	}
	last, _ := d.child.Last(session.TypeInputQueued)
	var in agent.Input
	if err := last.Decode(&in); err != nil || in.Mode != agent.ModeReadOnly || !strings.Contains(in.Text, brief) || !strings.Contains(in.Text, "verified dev") || !strings.Contains(in.Text, "verify receipt") || strings.Contains(in.Text, "order-2") {
		t.Fatal("wrong scope or context", in.Mode, err)
	}
	duplicate, err := e.launch(t.Context(), original, next)
	if err != nil || duplicate.ChildSession != id {
		t.Fatal("failed idempotent replay", duplicate, err)
	}
	v3, err := e.launch(t.Context(), id, e.giveBack(t, id, "add timestamp"))
	if err != nil {
		t.Fatal(err)
	}
	third := e.wait(t, v3.ChildSession)
	last, _ = third.child.Last(session.TypeInputQueued)
	if last.Decode(&in) != nil || strings.Contains(in.Text, "verify receipt") || !strings.Contains(in.Text, "add timestamp") {
		t.Fatal("nested prior instructions")
	}
	if _, err = e.review(e.parent.ID(), subagent.ReviewData{ChildSession: third.child.ID(), Member: "author", Decision: "accepted"}); err != nil {
		t.Fatal(err)
	}
	board, _ := e.Get(e.parent.ID())
	if board.Tasks[0].Status != StatusTodo {
		t.Fatal("a review closed a task")
	}
}

func TestRevisionRejectsStaleScope(t *testing.T) {
	e := revisionSetup(t)
	id := e.run(t, "", "check order")
	if _, err := e.launch(t.Context(), id, e.giveBack(t, id, "   ")); err == nil {
		t.Fatal("no feedback")
	}
	if _, err := e.review(e.parent.ID(), subagent.ReviewData{ChildSession: id, Member: "author", Decision: "returned", Note: strings.Repeat("文", maxReviewNote+1)}); err == nil {
		t.Fatal("oversized note")
	}
	seq := e.giveBack(t, id, "check amount")
	if err := e.parent.UpdateMeta(func(m *session.Meta) { m.Agents = append(m.Agents, "dev") }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.launch(t.Context(), id, seq); err == nil || !strings.Contains(err.Error(), "participants") {
		t.Fatalf("changed audience: %v", err)
	}
	if err := e.parent.UpdateMeta(func(m *session.Meta) { m.Agents = []string{e.lead.ID()} }); err != nil {
		t.Fatal(err)
	}
	res, err := e.launch(t.Context(), id, seq)
	if err != nil {
		t.Fatal(err)
	}
	if !e.wait(t, res.ChildSession).run.Ephemeral {
		t.Fatal("did not re-create temporary helper")
	}
}

func TestRevisionRechecksTaskStatus(t *testing.T) {
	e := revisionSetup(t)
	id := e.run(t, "dev", "update evidence")
	seq := e.giveBack(t, id, "more detail")
	status := StatusDone
	if _, err := e.Update(e.parent.ID(), "1", Actor{Agent: e.lead.ID()}, Change{Status: &status}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.launch(t.Context(), id, seq); err == nil || !strings.Contains(err.Error(), "done") {
		t.Fatalf("revised a closed task: %v", err)
	}
}

func TestChannelRevisionsStayWithTheirOwnOrder(t *testing.T) {
	e := revisionSetup(t)
	ch, err := e.sessions.Create(session.Meta{Kind: "channel", Title: "Orders", Agents: []string{e.lead.ID(), "dev"}})
	if err != nil {
		t.Fatal(err)
	}
	e.parent = ch
	a := e.run(t, "dev", "order-A")
	b := e.run(t, "dev", "order-B")
	// A later message by the same agent must not replace a delivered answer.
	e.wait(t, a).child.MustAppend(session.TypeAssistantMessage, "dev", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "unrelated reply")})
	first := e.giveBack(t, a, "check height")
	second := e.giveBack(t, b, "check callback")
	ch.MustAppend("channel/state", "", map[string]string{"state": "archived"})
	if _, err := e.launch(t.Context(), b, second); err == nil {
		t.Fatal("started work on an archived channel")
	}
	ch.MustAppend("channel/state", "", map[string]string{"state": "active"})
	for _, tc := range []struct {
		child                              string
		seq                                int64
		order, note, otherOrder, otherNote string
	}{
		{b, second, "order-B", "check callback", "order-A", "check height"},
		{a, first, "order-A", "check height", "order-B", "check callback"},
	} {
		next, err := e.launch(t.Context(), tc.child, tc.seq)
		if err != nil {
			t.Fatal(err)
		}
		d := e.wait(t, next.ChildSession)
		last, _ := d.child.Last(session.TypeInputQueued)
		var input agent.Input
		if last.Decode(&input) != nil || !strings.Contains(input.Text, tc.order) || !strings.Contains(input.Text, tc.note) ||
			!strings.Contains(input.Text, "verified dev") || strings.Contains(input.Text, tc.otherOrder) ||
			strings.Contains(input.Text, tc.otherNote) || strings.Contains(input.Text, "unrelated reply") {
			t.Fatalf("unexpected context for %s", tc.order)
		}
	}
}

func TestRevisionRespectsRewoundAnswer(t *testing.T) {
	e := revisionSetup(t)
	id := e.run(t, "dev", "check result")
	seq := e.giveBack(t, id, "check again")
	d := e.wait(t, id)
	d.child.MustAppend(session.TypeRewind, "dev", session.RewindData{From: d.finish.Receipt.AnswerSeq})
	if _, err := e.launch(t.Context(), id, seq); err == nil {
		t.Fatal("replayed a withdrawn answer")
	}
}
