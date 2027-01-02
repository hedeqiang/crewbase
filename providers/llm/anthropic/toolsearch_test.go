package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestSearchesTools(t *testing.T) {
	a := New(nil, ProviderConfig{})
	for model, want := range map[string]bool{
		"claude-opus-5-5": true, "claude-sonnet-5": true, "claude-haiku-4-5-20251001": true, "claude-sonnet-4-5-20250929": true,
		"claude-opus-4-8": true, "claude-sonnet-4-6": true, "claude-fable-5-2": true, "claude-mythos-preview": true,
		"claude-opus-4-1-20250805": false, "claude-opus-4-20250514": false, "claude-sonnet-4-20250514": false,
		"claude-3-7-sonnet-latest": false, "deepseek-chat": false, "": true, // default model
	} {
		if got := a.SearchesTools(model); got != want {
			t.Errorf("%q: %v", model, got)
		}
	}
	off := false
	if New(nil, ProviderConfig{ToolSearch: &off}).SearchesTools("claude-opus-5-5") {
		t.Error("toolSearch: false is ignored")
	}
	var _ llm.ToolSearcher = a
}

// countCache counts cache_control markers anywhere in v.
func countCache(v any) int {
	n := 0
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["cache_control"]; ok {
			n++
		}
		for _, y := range x {
			n += countCache(y)
		}
	case []any:
		for _, y := range x {
			n += countCache(y)
		}
	}
	return n
}

func bodyOf(t *testing.T, a *Adapter, req llm.Request) map[string]any {
	t.Helper()
	b, err := json.Marshal(a.params(req))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDeferredToolsAndBreakpoints(t *testing.T) {
	a := New(nil, ProviderConfig{})
	obj := map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}
	req := llm.Request{Model: "claude-opus-5-5", System: "sys",
		Tools: []llm.ToolSchema{
			{Name: "bash", Parameters: obj}, {Name: "read_file", Parameters: obj},
			{Name: "notion__API_post_page", Description: "Create a page", Parameters: obj, Deferred: true},
			{Name: "github__list_pull_requests", Parameters: obj, Deferred: true},
		},
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "go"),
			{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "t1", Name: "bash", Args: json.RawMessage(`{"q":"ls"}`)}}}},
			{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "t1", Content: "a.go"}}}},
		}}
	m := bodyOf(t, a, req)
	ts := m["tools"].([]any)
	if len(ts) != 5 {
		t.Fatalf("tools = %v", ts)
	}
	get := func(i int) map[string]any { return ts[i].(map[string]any) }
	if get(0)["name"] != "bash" || get(0)["defer_loading"] != nil || get(0)["cache_control"] != nil {
		t.Fatalf("core tool = %v", get(0))
	}
	if get(1)["name"] != "read_file" || get(1)["defer_loading"] != nil {
		t.Fatalf("core tool = %v", get(1))
	}
	search := get(2)
	if search["type"] != "tool_search_tool_bm25_20251119" || search["name"] != "tool_search_tool_bm25" || search["defer_loading"] != nil ||
		search["cache_control"] == nil {
		t.Fatalf("search tool = %v", search)
	}
	for _, i := range []int{3, 4} {
		if get(i)["defer_loading"] != true || get(i)["cache_control"] != nil {
			t.Fatalf("deferred tool = %v", get(i))
		}
	}
	// system + last tool + last message: three breakpoints, at most four
	if n := countCache(m); n != 3 {
		t.Fatalf("%d breakpoints in %v", n, m)
	}
	msgs := m["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	if last[len(last)-1].(map[string]any)["cache_control"] == nil {
		t.Fatalf("last message not marked: %v", last)
	}

	// no deferred tools: no search tool; the last core tool is marked
	req.Tools = req.Tools[:2]
	m = bodyOf(t, a, req)
	ts = m["tools"].([]any)
	if len(ts) != 2 || ts[1].(map[string]any)["cache_control"] == nil || countCache(m) != 3 {
		t.Fatalf("tools = %v", ts)
	}
	// prompt cache off: no breakpoints at all
	off := false
	if n := countCache(bodyOf(t, New(nil, ProviderConfig{PromptCache: &off}), req)); n != 0 {
		t.Fatalf("%d breakpoints with promptCache off", n)
	}
	// every request stays within the limit, whatever the history ends with
	req.Messages = append(req.Messages, llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "thinking", Text: "x", Meta: map[string]string{MetaSignature: "S"}}}})
	if n := countCache(bodyOf(t, a, req)); n > MaxCacheBreakpoints {
		t.Fatalf("%d breakpoints", n)
	}
}

var searchStream = [][2]string{
	{"message_start", `{"type":"message_start","message":{"id":"m2","usage":{"input_tokens":50,"output_tokens":1}}}`},
	{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_bm25","input":{}}}`},
	{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"create notion page\"}"}}`},
	{"content_block_stop", `{"type":"content_block_stop","index":0}`},
	{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"notion__API_post_page"}]}}}`},
	{"content_block_stop", `{"type":"content_block_stop","index":1}`},
	{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"notion__API_post_page","input":{}}}`},
	{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"parent\":{}}"}}`},
	{"content_block_stop", `{"type":"content_block_stop","index":2}`},
	{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`},
	{"message_stop", `{"type":"message_stop"}`},
}

func TestToolSearchBlocksRoundTrip(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.set(r)
		sse(w, searchStream...)
	}))
	defer srv.Close()
	a := newAdapter(srv.URL)
	req := llm.Request{Model: "claude-opus-5-5", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "make a page")},
		Tools: []llm.ToolSchema{{Name: "bash"}, {Name: "notion__API_post_page", Deferred: true}}}
	resp, err := a.Stream(context.Background(), req, func(llm.Chunk) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ps := resp.Message.Parts
	if len(ps) != 4 || ps[0].Type != llm.PartProviderBlock || ps[1].Type != llm.PartProviderBlock || ps[2].Type != llm.PartServerTool || ps[3].Type != "tool_call" {
		t.Fatalf("parts = %+v", ps)
	}
	if ps[2].Meta["kind"] != llm.ServerToolSearch || ps[2].Meta["tools"] != "notion__API_post_page" || !strings.Contains(ps[2].Text, "create notion page") {
		t.Fatalf("summary = %+v", ps[2])
	}
	if tc := resp.Message.ToolCalls(); len(tc) != 1 || tc[0].Name != "notion__API_post_page" || resp.StopReason != "tool_use" {
		t.Fatalf("calls = %+v", tc)
	}

	// next request: the blocks go back unchanged, before the tool_use; no
	// tool_result for the server tool; the summary is not sent
	hist := []llm.Message{req.Messages[0], {Role: llm.RoleAssistant, Parts: ps},
		{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "toolu_9", Content: "created"}}}}}
	m := bodyOf(t, a, llm.Request{Model: "claude-opus-5-5", Messages: hist, Tools: req.Tools})
	asst := m["messages"].([]any)[1].(map[string]any)["content"].([]any)
	if len(asst) != 3 {
		t.Fatalf("assistant = %v", asst)
	}
	stu, res, use := asst[0].(map[string]any), asst[1].(map[string]any), asst[2].(map[string]any)
	if stu["type"] != "server_tool_use" || stu["id"] != "srvtoolu_1" || stu["name"] != "tool_search_tool_bm25" || stu["input"].(map[string]any)["query"] != "create notion page" {
		t.Fatalf("server_tool_use = %v", stu)
	}
	refs := res["content"].(map[string]any)["tool_references"].([]any)
	if res["type"] != "tool_search_tool_result" || res["tool_use_id"] != "srvtoolu_1" || refs[0].(map[string]any)["tool_name"] != "notion__API_post_page" {
		t.Fatalf("tool_search_tool_result = %v", res)
	}
	if use["type"] != "tool_use" || use["id"] != "toolu_9" {
		t.Fatalf("tool_use = %v", use)
	}
	user := m["messages"].([]any)[2].(map[string]any)["content"].([]any)
	if len(user) != 1 || user[0].(map[string]any)["tool_use_id"] != "toolu_9" {
		t.Fatalf("results = %v", user)
	}
	// another provider's blocks are not ours to replay
	hist[1].Parts = append([]llm.Part{{Type: llm.PartProviderBlock, Meta: map[string]string{"openai:item": "{}"}}}, hist[1].Parts...)
	if c := bodyOf(t, a, llm.Request{Messages: hist}); len(c["messages"].([]any)[1].(map[string]any)["content"].([]any)) != 3 {
		t.Fatal("foreign provider block replayed")
	}
}

func TestSystemPartsMultiBlockBreakpoints(t *testing.T) {
	a := New(nil, ProviderConfig{})
	obj := map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}
	baseTools := []llm.ToolSchema{
		{Name: "bash", Parameters: obj},
		{Name: "notion__search", Parameters: obj, Deferred: true},
	}
	msgs := []llm.Message{llm.TextMessage(llm.RoleUser, "hello")}

	// Stable static parts followed by volatile memory/additions split into
	// two system blocks, each carrying cache_control; total = 4 (≤ MaxCacheBreakpoints).
	req := llm.Request{
		Model:  "claude-opus-5-6",
		System: "Base\n\nIdentity\n\nTaskGuidance\n\nMemory\n\nWorking\n\nAdditions",
		SystemParts: []llm.SystemPart{
			{Name: "base", Text: "Base"},
			{Name: "agent-identity", Text: "Identity"},
			{Name: "task-guidance", Text: "TaskGuidance"},
			{Name: "agent-memory", Text: "Memory"},
			{Name: "working-memory", Text: "Working"},
			{Name: "additions", Text: "Additions"},
		},
		Tools:    baseTools,
		Messages: msgs,
	}
	m := bodyOf(t, a, req)
	sys := m["system"].([]any)
	if len(sys) != 2 {
		t.Fatalf("expected 2 system blocks, got %d: %v", len(sys), sys)
	}
	b0, b1 := sys[0].(map[string]any), sys[1].(map[string]any)
	if b0["text"] != "Base\n\nIdentity\n\nTaskGuidance" || b0["cache_control"] == nil {
		t.Fatalf("stable prefix block = %v", b0)
	}
	if b1["text"] != "Memory\n\nWorking\n\nAdditions" || b1["cache_control"] == nil {
		t.Fatalf("volatile tail block = %v", b1)
	}
	if n := countCache(m); n != MaxCacheBreakpoints {
		t.Fatalf("expected %d breakpoints (1 tool + 2 system + 1 msg), got %d", MaxCacheBreakpoints, n)
	}

	// Only static parts: single cached system block, total = 3 ≤ 4.
	staticOnly := req
	staticOnly.System = "Base\n\nIdentity"
	staticOnly.SystemParts = []llm.SystemPart{
		{Name: "base", Text: "Base"},
		{Name: "empty", Text: "   "},
		{Name: "agent-identity", Text: "Identity"},
	}
	m = bodyOf(t, a, staticOnly)
	sys = m["system"].([]any)
	if len(sys) != 1 || sys[0].(map[string]any)["text"] != "Base\n\nIdentity" || sys[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("static-only system = %v", sys)
	}
	if n := countCache(m); n != 3 {
		t.Fatalf("static-only breakpoints = %d, want 3", n)
	}

	// Empty SystemParts falls back to single req.System block (backward compatible).
	legacy := req
	legacy.SystemParts = nil
	legacy.System = "legacy system prompt"
	m = bodyOf(t, a, legacy)
	sys = m["system"].([]any)
	if len(sys) != 1 || sys[0].(map[string]any)["text"] != "legacy system prompt" || sys[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("legacy system = %v", sys)
	}
	if n := countCache(m); n != 3 {
		t.Fatalf("legacy breakpoints = %d, want 3", n)
	}

	// All-volatile SystemParts produces one block with one breakpoint.
	volatileOnly := req
	volatileOnly.SystemParts = []llm.SystemPart{
		{Name: "agent-memory", Text: "Memory"},
		{Name: "additions", Text: "Additions"},
	}
	m = bodyOf(t, a, volatileOnly)
	sys = m["system"].([]any)
	if len(sys) != 1 || sys[0].(map[string]any)["text"] != "Memory\n\nAdditions" || sys[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("volatile-only system = %v", sys)
	}
	if n := countCache(m); n > MaxCacheBreakpoints {
		t.Fatalf("volatile-only breakpoints = %d > %d", n, MaxCacheBreakpoints)
	}

	// PromptCache disabled: blocks preserved, zero cache_control markers.
	off := false
	m = bodyOf(t, New(nil, ProviderConfig{PromptCache: &off}), req)
	if sys := m["system"].([]any); len(sys) != 2 {
		t.Fatalf("expected 2 blocks with cache off, got %v", sys)
	}
	if n := countCache(m); n != 0 {
		t.Fatalf("expected 0 breakpoints with cache off, got %d", n)
	}

	// Tight budget (e.g. if tools+messages already used 3 breakpoints): only 1
	// system breakpoint is placed on the stable prefix so total never exceeds 4.
	blocks, stableIdx := buildSystemBlocks(req)
	if placed := placeSystemBreakpoints(blocks, stableIdx, 1); placed != 1 {
		t.Fatalf("placed = %d, want 1", placed)
	}
	if blocks[0].CacheControl.Type == "" || blocks[1].CacheControl.Type != "" {
		t.Fatalf("expected only stable prefix block marked under budget=1: %+v", blocks)
	}
}

func TestPlaceMessageBreakpointSkipsSystemReminders(t *testing.T) {
	a := New(nil, ProviderConfig{})

	// 1. req.Reminders: breakpoint lands on tool_result, followed by uncached <system-reminder>.
	req := llm.Request{
		Model:  "claude-sonnet-5-6",
		System: "sys",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "run tool"),
			{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "t1", Name: "bash", Args: json.RawMessage(`{}`)}}}},
			{Role: llm.RoleTool, Parts: []llm.Part{{Type: "tool_result", ToolResult: &llm.ToolResult{CallID: "t1", Content: "done"}}}},
		},
		Reminders: []string{"Goal round 1/5"},
	}
	m := bodyOf(t, a, req)
	msgs := m["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	if len(last) != 2 {
		t.Fatalf("expected [tool_result, reminder], got %v", last)
	}
	tr, rem := last[0].(map[string]any), last[1].(map[string]any)
	if tr["type"] != "tool_result" || tr["cache_control"] == nil {
		t.Fatalf("expected cache_control on persistent tool_result: %v", tr)
	}
	if rem["type"] != "text" || rem["cache_control"] != nil || !strings.Contains(rem["text"].(string), "Goal round 1/5") {
		t.Fatalf("expected uncached <system-reminder> tail block: %v", rem)
	}

	// 2. Pre-applied reminder-only trailing user message falls back to previous persistent message.
	preApplied := llm.Request{
		Model:  "claude-sonnet-5-6",
		System: "sys",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "hi"),
			llm.TextMessage(llm.RoleAssistant, "hello"),
			llm.TextMessage(llm.RoleUser, "<system-reminder>\ntransient\n</system-reminder>"),
		},
	}
	m2 := bodyOf(t, a, preApplied)
	msgs2 := m2["messages"].([]any)
	remMsg := msgs2[2].(map[string]any)["content"].([]any)
	if remMsg[0].(map[string]any)["cache_control"] != nil {
		t.Fatalf("reminder-only trailing message must not carry cache_control: %v", remMsg)
	}
	asstMsg := msgs2[1].(map[string]any)["content"].([]any)
	if asstMsg[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("expected fallback cache_control on previous persistent assistant message: %v", asstMsg)
	}
}
