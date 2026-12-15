package workflows_test

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/workflows"
)

func TestIncompleteAgentHaltsWorkflow(t *testing.T) {
	for _, tc := range []struct{ stop, text string }{{"max_tokens", "half"}, {"end", ""}, {llm.StopRefusal, "declined"}} {
		t.Run(tc.stop, func(t *testing.T) {
			e := newEnv(t, t.TempDir())
			e.mock.Script = func(req llm.Request) (llm.Response, error) {
				if len(e.mock.Requests()) == 1 {
					return llm.Response{StopReason: tc.stop, Message: llm.TextMessage(llm.RoleAssistant, tc.text)}, nil
				}
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "ok")}, nil
			}
			wf, err := e.svc.Create(workflows.Workflow{Name: "Test", Steps: []workflows.Step{{ID: "a", Kind: "agent", Agent: "pia", Prompt: "plan {{input}}"}, {ID: "b", Kind: "agent", Agent: "ana", Prompt: "review {{prev}}"}}})
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.svc.Start(wf.ID, "q")
			if err != nil {
				t.Fatal(err)
			}
			r := e.wait(t, run.ID)
			if r.Status != workflows.StatusFailed || len(e.mock.Requests()) != 1 {
				t.Errorf("status=%v, second step received=%q, requests=%d", r.Status, userTexts(t, e, run.ID, "ana"), len(e.mock.Requests()))
			}
		})
	}
}
