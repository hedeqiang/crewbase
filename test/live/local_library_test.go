//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/library"
	"github.com/hedeqiang/crewbase/kernel"
)

// Supply the tool call explicitly so even models without function calling
// can be checked for reading the actual result and citing its document.
func TestLocalLibrary(t *testing.T) {
	e, a, ad := localAgent(t)
	root := e.Host.Root()
	if _, err := e.Host.Load(library.Plugin, kernel.LoadOptions{Config: map[string]any{"root": t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	s := kernel.Use[*library.Service](root, library.ServiceKey)
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var prev library.Reference
	for i, label := range []string{"MAPLE37", "BIRCH86"} {
		it, err := s.Add(ctx, library.AddRequest{Name: "notes.md", Data: []byte("# Handoff\nProject label: " + label), Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string]any{"id": it.ID})
		call := tools.Call{ID: session.NewID("call"), Name: "library_read", Args: args, Agent: a.ID(), Session: ss, Mode: agent.ModeReadOnly}
		ch := make(chan tools.Execution, 1)
		go func() { ch <- e.Tools.Run(ctx, root, call) }()
		pending := e.WaitPending(1)[0]
		if pending.CallID != call.ID || pending.Category != tools.CategoryRead || !e.Inbox.Decide(call.ID, approval.Decision{Outcome: approval.OutcomeAllowedOnce}) {
			t.Fatal(pending)
		}
		if r := imtest.Recv(t, ch); r.Result.IsError {
			t.Fatal(r)
		}
		ev, ok := ss.Last(session.TypeToolResult)
		var log struct {
			llm.ToolResult
			Data library.Reference
		}
		if !ok || ev.Decode(&log) != nil || log.Data.ID != it.ID || !strings.Contains(log.Content, label) {
			t.Fatal(log)
		}
		proof, err := s.Evidence(library.Viewer{Agent: a.ID()}, log.Data)
		if err != nil || proof.Archived || !strings.Contains(proof.Text, label) {
			t.Fatal(proof, err)
		}
		if i > 0 {
			old, err := s.Evidence(library.Viewer{Agent: a.ID()}, prev)
			if err != nil || !old.Archived || strings.Contains(log.Content, "MAPLE37") {
				t.Fatal(old, err)
			}
		}
		prev = log.Data
		model := a.Spec().Models[0].Model
		resp, err := ad.Stream(ctx, llm.Request{Model: model, MaxTokens: 1024, Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "/no_think What is the project label? Reply with the label followed by the document number in square brackets."),
			{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: &llm.ToolCall{ID: call.ID, Name: call.Name, Args: args}}}},
			{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &log.ToolResult}}},
		}}, func(llm.Chunk) error { return nil })
		answer := resp.Message.Text()
		t.Logf("%s %.12s stop=%s usage=%+v answer=%q", model, proof.SHA256, resp.StopReason, resp.Usage, answer)
		if err != nil || resp.StopReason == "max_tokens" || !strings.Contains(answer, label) || !strings.Contains(answer, fmt.Sprintf("[%d]", it.ID)) {
			t.Fatal(answer, err)
		}
	}
}
