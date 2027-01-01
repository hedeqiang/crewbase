package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

// Simulate a Responses turn with an intermediate update and an actual tool
// call, then inspect the input sent back with the tool result.
func TestResponsesReplaysAssistantPhase(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.set(r)
		sse(w, `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","id":"msg_1","phase":"commentary","content":[{"type":"output_text","text":"我先看一下。"}]},{"type":"function_call","id":"fc_1","call_id":"c1","name":"inspect","arguments":"{}","status":"completed"}]}}`)
	}))
	defer srv.Close()
	a := newAdapter(t, srv.URL, func(pc *ProviderConfig) { pc.Responses = ResponsesAlways; pc.Preset = "openai" })
	req := llm.Request{Model: "gpt-5.4", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "请查一下状态")}, Tools: []llm.ToolSchema{{Name: "inspect", Description: "Read status", Parameters: map[string]any{"type": "object"}}}}
	stream := func(c llm.Chunk) error { return nil }
	first, err := a.Stream(t.Context(), req, stream)
	if err != nil || first.StopReason != "tool_use" {
		t.Fatalf("first turn: %v %+v", err, first)
	}
	req.Messages = append(req.Messages, first.Message, llm.Message{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "c1", Name: "inspect", Content: "ok"}}}})
	if _, err := a.Stream(t.Context(), req, stream); err != nil {
		t.Fatal(err)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if first.Message.FinalText() != "" {
		t.Fatal("progress presented as final")
	}
	for _, item := range cap.body["input"].([]any) {
		m := item.(map[string]any)
		if m["role"] == "assistant" {
			if m["phase"] != "commentary" {
				t.Fatalf("lost phase: %v", m)
			}
			return
		}
	}
	t.Fatal("no assistant message")
}

func TestMixedPhasesStaySeparate(t *testing.T) {
	a := newAdapter(t, "http://localhost", func(pc *ProviderConfig) { pc.Responses = ResponsesAlways })
	msg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{Type: "text", Text: "Working", Meta: map[string]string{llm.MetaPhase: "commentary"}},
		{Type: "text", Text: "42", Meta: map[string]string{llm.MetaPhase: "final_answer"}},
	}}
	items := a.responsesInput(llm.Request{Model: "gpt-5.4", Messages: []llm.Message{msg}}, nil, nil)
	if len(items) != 2 || items[0].(map[string]any)["phase"] != "commentary" || items[1].(map[string]any)["phase"] != "final_answer" || msg.FinalText() != "42" {
		t.Fatal(items)
	}
}
