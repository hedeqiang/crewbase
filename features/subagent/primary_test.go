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
	st := p.CurrentSettings()
	st.Review = true
	if err := p.SetSettings(st); err != nil {
		t.Fatal(err)
	}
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

// Emulate a small deployment whose child limit is below the coordinator's
// parallelism. Waiting steps must run, and host writes must reach the actual FS.
func TestPrimaryTemporaryWriteAndQueuedSteps(t *testing.T) {
	e := newEnv(t, map[string]any{"maxConcurrent": 1}, sandboxnone.Plugin, fslocal.Plugin, shelllocal.Plugin, toolsbasic.Plugin, primary.Plugin)
	p := kernel.Use[*primary.Service](e.h.Root(), primary.Key)
	a := p.Assistant()
	out := filepath.Join(t.TempDir(), "outside.txt")
	plan := json.RawMessage(`{"tasks":[{"id":"save","agent":"temporary","task":"write fixture","write":true},{"id":"check","agent":"temporary","task":"review"},{"id":"count","agent":"temporary","task":"count"},{"id":"read","agent":"temporary","task":"read"}]}`)
	e.mock.SetDelay(25 * time.Millisecond)
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		tool := func(name string, args json.RawMessage) (llm.Response, error) {
			tc := &llm.ToolCall{ID: name, Name: name, Args: args}
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: tc}}}}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != llm.RoleTool {
			if req.Agent == a.ID() {
				return tool("coordinate", plan)
			}
			if strings.Contains(last.Text(), "write fixture") {
				if req.Mode != agent.ModeHost {
					return llm.Response{}, fmt.Errorf("write worker mode %q", req.Mode)
				}
				args, _ := json.Marshal(map[string]string{"path": out, "content": "delegated"})
				return tool("write_file", args)
			}
			if req.Mode != agent.ModeReadOnly {
				return llm.Response{}, fmt.Errorf("reader unexpectedly got %q", req.Mode)
			}
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "execute", Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true}, nil)
	jobs := p.Overview(true).Jobs
	if err != nil || len(jobs) != 4 {
		t.Fatalf("jobs %+v: %v", jobs, err)
	}
	for _, j := range jobs {
		if j.Status != "completed" {
			t.Fatalf("step failed: %+v", j)
		}
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "delegated" {
		t.Fatalf("delegated write %q: %v", b, err)
	}
}

func TestPrimaryDetachedBackgroundNamedSpecialistWrite(t *testing.T) {
	e := newEnv(t, nil, sandboxnone.Plugin, fslocal.Plugin, shelllocal.Plugin, toolsbasic.Plugin, primary.Plugin)
	p := kernel.Use[*primary.Service](e.h.Root(), primary.Key)
	lead := p.Assistant()
	writer, err := e.agents.Create(agent.Spec{Name: "writer", Team: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	_ = writer.Update(func(sp *agent.Spec) { sp.Mode = agent.ModeHost })

	var toolErr string
	targetFile := filepath.Join(t.TempDir(), "bg-specialist.txt")
	plan := json.RawMessage(`{"background":true,"tasks":[{"id":"bg","agent":"writer","write":true,"task":"write background output"}]}`)
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		tool := func(name string, args json.RawMessage) (llm.Response, error) {
			tc := &llm.ToolCall{ID: name, Name: name, Args: args}
			return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: tc}}}}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		switch req.Agent {
		case lead.ID():
			if last.Role == llm.RoleTool {
				if len(last.Parts) > 0 && last.Parts[0].ToolResult != nil && last.Parts[0].ToolResult.IsError {
					toolErr = "lead: " + last.Parts[0].ToolResult.Content
				}
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "queued in background")}, nil
			}
			// Automatic report delivery turn is text-only (no tools offered).
			if len(req.Tools) == 0 {
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "background fix delivered")}, nil
			}
			return tool("coordinate", plan)
		case writer.ID():
			if req.Mode != agent.ModeHost {
				return llm.Response{}, fmt.Errorf("expected ModeHost for detached writer, got %q", req.Mode)
			}
			if last.Role == llm.RoleTool {
				if len(last.Parts) > 0 && last.Parts[0].ToolResult != nil && last.Parts[0].ToolResult.IsError {
					toolErr = fmt.Sprintf("writer(mode=%s): %s", req.Mode, last.Parts[0].ToolResult.Content)
					return llm.Response{}, fmt.Errorf("%s", toolErr)
				}
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "wrote "+targetFile)}, nil
			}
			args, _ := json.Marshal(map[string]string{"path": targetFile, "content": "fixed-by-specialist"})
			return tool("write_file", args)
		default:
			return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "PASS")}, nil
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	end, err := agentloop.RunInput(ctx, e.h.Root(), lead, agent.Input{
		Text: "run writer in background", Personal: lead.PersonalAudience("desktop", "owner"), OwnerConfirmed: true,
	}, nil)
	if err != nil || end.Status != "completed" {
		t.Fatalf("foreground queue turn failed: %+v %v", end, err)
	}

	// Wait for the detached background worker (which runs AFTER lead's foreground turn ended!) to complete.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, rerr := os.ReadFile(targetFile)
		jobs := p.Overview(true).Jobs
		if rerr == nil && string(b) == "fixed-by-specialist" && len(jobs) == 1 && jobs[0].Status == "completed" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("detached specialist background job did not complete (toolErr=%q): jobs=%+v", toolErr, p.Overview(true).Jobs)
}
