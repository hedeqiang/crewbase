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
				if req.Agent == "pia" {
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
			wantReqs := 1
			if tc.stop == "max_tokens" && tc.text != "" {
				wantReqs = 3 // initial truncated reply + 2 auto-continuations
			}
			if r.Status != workflows.StatusFailed || len(userTexts(t, e, run.ID, "ana")) != 0 || len(e.mock.Requests()) != wantReqs {
				t.Errorf("status=%v, second step received=%q, requests=%d (want %d)", r.Status, userTexts(t, e, run.ID, "ana"), len(e.mock.Requests()), wantReqs)
			}
		})
	}
}
