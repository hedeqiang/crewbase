package subagent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
	fslocal "github.com/hedeqiang/crewbase/providers/fs/local"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
	shelllocal "github.com/hedeqiang/crewbase/providers/shell/local"
)

// Only the model is scripted. The actual coordinator, independent reviewer,
// file tool, verification, usage accounting and child sessions all run.
func TestPrimaryReviewedDelivery(t *testing.T) {
	e := newEnv(t, nil, sandboxnone.Plugin, fslocal.Plugin, shelllocal.Plugin, toolsbasic.Plugin, primary.Plugin)
	p := kernel.Use[*primary.Service](e.h.Root(), primary.Key)
	lead := p.Assistant()
	for _, name := range []string{"east", "west", "writer"} {
		if _, err := e.agents.Create(agent.Spec{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	const plan = `{"tasks":[
		{"id":"a","task":"count east","agent":"east"},
		{"id":"b","task":"count west","agent":"west"},
		{"id":"c","task":"save total","agent":"writer","write":true,"after":["a","b"],"checks":["file:total.txt"]}
	]}`
	tool := func(name, args string) llm.Response {
		call := &llm.ToolCall{ID: name, Name: name, Args: json.RawMessage(args)}
		return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: call}}}}
	}
	answer := func(text string) llm.Response {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, text), StopReason: "end"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// A barrier verifies the two independent tasks really overlap.
	east, west := make(chan struct{}), make(chan struct{})
	e.mock.Script = func(r llm.Request) (llm.Response, error) {
		last := r.Messages[len(r.Messages)-1]
		var prompt string
		for _, msg := range r.Messages {
			if msg.Role == llm.RoleUser {
				prompt += msg.Text()
			}
		}
		switch r.Agent {
		case lead.ID():
			if last.Role == llm.RoleTool {
				return answer("done"), nil
			}
			return tool("coordinate", plan), nil
		case "east":
			if strings.Contains(prompt, "Revise the previous response") {
				if !strings.Contains(prompt, "old-answer") || !strings.Contains(prompt, "check east") {
					return llm.Response{}, fmt.Errorf("revision missing context")
				}
				return answer("east=12"), nil
			}
			close(east)
			select {
			case <-west:
				return answer("old-answer"), nil
			case <-ctx.Done():
				return llm.Response{}, ctx.Err()
			}
		case "west":
			close(west)
			select {
			case <-east:
				return answer("west=30"), nil
			case <-ctx.Done():
				return llm.Response{}, ctx.Err()
			}
		case "writer":
			if !strings.Contains(prompt, "east=12") || !strings.Contains(prompt, "west=30") || strings.Contains(prompt, "old-answer") {
				return llm.Response{}, fmt.Errorf("wrong dependency results")
			}
			if last.Role == llm.RoleTool {
				return answer("saved"), nil
			}
			return tool("write_file", `{"path":"total.txt","content":"42"}`), nil
		default:
			if !strings.Contains(prompt, "Evaluate this submission") || len(r.Tools)+len(r.NativeTools) != 0 {
				return llm.Response{}, fmt.Errorf("unexpected reviewer request")
			}
			if strings.Contains(prompt, "old-answer") {
				return answer("REVISE check east"), nil
			}
			return answer("PASS"), nil
		}
	}
	end, err := agentloop.RunInput(ctx, e.h.Root(), lead, agent.Input{Text: "prepare total", Personal: lead.PersonalAudience("desktop", "owner")}, nil)
	v := p.Overview(true)
	if err != nil || end.Status != "completed" || len(v.Jobs) != 3 || v.Usage.Calls != 11 {
		t.Fatalf("turn %v, error %v, jobs %+v, usage %+v", end.TurnEnd, err, v.Jobs, v.Usage)
	}
	for _, j := range v.Jobs {
		want, attempts := "passed", 1
		if j.Step == "a" {
			want, attempts = "revised", 2
		}
		if j.Status != "completed" || j.ChildSession == "" || !j.Reviewed || j.Attempts != attempts || j.ReviewOutcome != want || j.DurationMS <= 0 {
			t.Fatalf("step %+v", j)
		}
	}
	if len(v.Jobs[0].Evidence) != 1 || !strings.HasPrefix(v.Jobs[0].Evidence[0], "write_file#") {
		t.Fatal(v.Jobs[0])
	}
	writer, _ := e.agents.Get("writer")
	if b, err := os.ReadFile(filepath.Join(writer.Workspace(), "total.txt")); err != nil || string(b) != "42" {
		t.Fatalf("file %q: %v", b, err)
	}
}
