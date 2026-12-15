package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

// vLLM >= 0.10.x (and gateways that mirror it) put the same delta in both
// "reasoning" and the deprecated "reasoning_content".
func TestReasoningSentUnderBothNamesOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","reasoning":"think ","reasoning_content":"think "}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{"reasoning":"more","reasoning_content":"more"}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`,
			`[DONE]`)
	}))
	defer srv.Close()
	a := newAdapter(t, srv.URL, nil)
	var th string
	resp, err := a.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(c llm.Chunk) error {
			if c.Type == "thinking" {
				th += c.Text
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	var final string
	for _, p := range resp.Message.Parts {
		if p.Type == "thinking" {
			final += p.Text
		}
	}
	t.Logf("streamed thinking=%q final thinking=%q", th, final)
	if th != "think more" || final != "think more" {
		t.Fatalf("thinking duplicated: streamed=%q final=%q", th, final)
	}
}

// Servers that restart tool-call index at 0 in each chunk (each call sent
// whole in its own chunk, distinct ids).
func TestWholeCallsAtTheSameIndexStaySeparate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read","arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"ls","arguments":"{\"dir\":\"b\"}"}}]}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`)
	}))
	defer srv.Close()
	a := newAdapter(t, srv.URL, nil)
	resp, err := a.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(c llm.Chunk) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	for _, c := range calls {
		t.Logf("call id=%q name=%q args=%s", c.ID, c.Name, c.Args)
	}
	if len(calls) != 2 {
		t.Fatalf("want 2 calls, got %d", len(calls))
	}
}

// Calls sent without index, interleaved (id repeated on each delta).
func TestInterleavedCallsWithoutIndexReassemble(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"ls","arguments":"{\"dir\":\"b\"}"}}]}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"th\":\"a\"}"}}]}}]}`,
			`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`)
	}))
	defer srv.Close()
	a := newAdapter(t, srv.URL, nil)
	resp, err := a.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(c llm.Chunk) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 2 {
		t.Fatalf("want 2 calls, got %d: %+v", len(calls), calls)
	}
	want := map[string]string{"call_a": `{"path":"a"}`, "call_b": `{"dir":"b"}`}
	for _, c := range calls {
		if string(c.Args) != want[c.ID] {
			t.Errorf("call %s args %s, want %s", c.ID, c.Args, want[c.ID])
		}
	}
}
