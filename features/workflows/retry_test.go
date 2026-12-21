package workflows_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/workflows"
)

func TestPartialParallelRetryPreservesSuccessfulSibling(t *testing.T) {
	e := newEnv(t, t.TempDir())
	wf, err := e.svc.Create(workflows.Workflow{Name: "parallel", Steps: []workflows.Step{
		{ID: "research", Kind: "parallel", Parallel: []workflows.Step{{ID: "a", Agent: "ana", Prompt: "first"}, {ID: "b", Agent: "wes", Prompt: "second"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	var once sync.Once
	session.OnEvent.Listen(e.h.Root(), func(ap session.Appended) {
		if ap.Event.Type != workflows.TypeStep {
			return
		}
		var d workflows.StepEvent
		if ap.Event.Decode(&d) == nil && d.Step == "a" && d.Status == workflows.StatusCompleted {
			once.Do(func() { close(ready) })
		}
	})
	script := e.mock.Script
	var failed atomic.Bool
	e.mock.Script = func(r llm.Request) (llm.Response, error) {
		if r.Agent == "wes" && !failed.Swap(true) {
			select {
			case <-ready:
			case <-time.After(4 * time.Second):
				return llm.Response{}, errors.New("timeout waiting for sibling")
			}
			return llm.Response{}, errors.New("failed once")
		}
		return script(r)
	}
	first, err := e.svc.Start(wf.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	rv := e.wait(t, first.ID)
	if rv.Status != workflows.StatusFailed || !strings.Contains(rv.Error, "failed once") {
		t.Fatalf("first run %+v", rv)
	}
	re, err := e.svc.Rerun(first.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	final := e.wait(t, re.ID)
	left, _ := final.Step("a")
	if !left.Reused || e.calls["ana"].Load() != 1 || final.Status != workflows.StatusCompleted || !strings.Contains(final.Output, "FACTS-A") || !strings.Contains(final.Output, "REPORT") {
		t.Fatalf("retry %+v", final)
	}
}

func TestImplicitWorkflowRetryRejectsPossiblePreviousWrite(t *testing.T) {
	e := newEnv(t, t.TempDir())
	wf, err := e.svc.Create(workflows.Workflow{Name: "write", Steps: []workflows.Step{{ID: "write", Agent: "ana", Prompt: "write"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, category := range []string{tools.CategoryPublish, tools.CategoryNone, ""} {
		t.Run("category="+category, func(t *testing.T) {
			ss, err := e.agents.Sessions().Create(session.Meta{Kind: workflows.SessionKind, Agents: []string{"ana"}})
			if err != nil {
				t.Fatal(err)
			}
			ss.MustAppend(workflows.TypeRun, "", workflows.RunEvent{Workflow: wf.ID, Run: ss.ID(), Definition: &wf.Workflow, Status: workflows.StatusRunning})
			ss.MustAppend(workflows.TypeStep, "", workflows.StepEvent{Step: "write", Agent: "ana", Input: "in", Kind: workflows.KindAgent, Status: workflows.StatusRunning})
			ss.MustAppend(session.TypeTurnStart, "ana", agentloop.TurnStart{Input: "in"})
			ss.MustAppend(session.TypeToolCall, "ana", session.ToolCallData{Call: llm.ToolCall{ID: "call", Name: "send"}})
			ss.MustAppend(session.TypeToolResult, "ana", session.ToolResultData{ToolResult: llm.ToolResult{CallID: "call", Name: "send"}, Category: category})
			ss.MustAppend(workflows.TypeStep, "", workflows.StepEvent{Step: "write", Agent: "ana", Kind: workflows.KindAgent, Status: workflows.StatusFailed})
			ss.MustAppend(workflows.TypeRun, "", workflows.RunEvent{Workflow: wf.ID, Run: ss.ID(), Status: workflows.StatusFailed})
			if _, err = e.svc.Rerun(ss.ID(), ""); err == nil || !strings.Contains(err.Error(), "external state") {
				t.Fatalf("write silently replayed: %v", err)
			}
		})
	}
}
