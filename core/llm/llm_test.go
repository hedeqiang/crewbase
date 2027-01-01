package llm

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/kernel"
)

func TestParseRef(t *testing.T) {
	cases := map[string]ModelRef{
		"magpie/codex/gpt-6.3-astra@ultra":      {Provider: "magpie", Model: "codex/gpt-6.3-astra", Effort: "ultra"},
		"magpie/codex/gpt-6.3-astra@persistent": {Provider: "magpie", Model: "codex/gpt-6.3-astra", Effort: "persistent"},
		"anthropic/claude-opus-5-5":             {Provider: "anthropic", Model: "claude-opus-5-5"},
		"anthropic/claude-opus-5-5@high":        {Provider: "anthropic", Model: "claude-opus-5-5", Effort: "high"},
		"magpie/cursor/grok-4.7@500k":           {Provider: "magpie", Model: "cursor/grok-4.7@500k"},
		"magpie/cursor/claude-opus-5-5@1m@low":  {Provider: "magpie", Model: "cursor/claude-opus-5-5@1m", Effort: "low"},
		"magpie/auto/claude-haiku-5-5":          {Provider: "magpie", Model: "auto/claude-haiku-5-5"},
	}
	for in, want := range cases {
		got, err := ParseRef(in)
		if err != nil || got != want {
			t.Errorf("%s: got %+v %v", in, got, err)
		}
		if got.Full() != in {
			t.Errorf("round trip %s → %s", in, got.Full())
		}
	}
	for _, bad := range []string{"", "nomodel", "/x", "p/"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

type countingAdapter struct {
	id     string
	models []ModelInfo
	calls  atomic.Int32
}

func (a *countingAdapter) ID() string   { return a.id }
func (a *countingAdapter) Kind() string { return "api" }
func (a *countingAdapter) Models(context.Context) ([]ModelInfo, error) {
	a.calls.Add(1)
	return a.models, nil
}
func (a *countingAdapter) Stream(context.Context, Request, func(Chunk) error) (Response, error) {
	return Response{}, nil
}

type stubCatalog map[string]CatalogEntry

func (c stubCatalog) Lookup(id string) (CatalogEntry, bool) {
	e, ok := c[id]
	return e, ok
}

func TestRegistryContextWindowCacheAndInvalidation(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	r := NewRegistry()
	ad := &countingAdapter{
		id: "testp",
		models: []ModelInfo{
			{ID: "m1", ContextWindow: 128000, ContextEstimated: true, Enabled: true},
			{ID: "m2", ContextWindow: 200000, Enabled: true},
		},
	}
	if err := r.Register(h.Root(), ad); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := r.ContextWindow(ctx, ad, "m1"); got != 128000 {
		t.Fatalf("m1 window = %d, want 128000", got)
	}
	// Second lookup and sibling model lookup both hit the cache.
	if got := r.ContextWindow(ctx, ad, "m1"); got != 128000 {
		t.Fatalf("m1 cached window = %d", got)
	}
	if got := r.ContextWindow(ctx, ad, "m2"); got != 200000 {
		t.Fatalf("m2 cached window = %d", got)
	}
	if calls := ad.calls.Load(); calls != 1 {
		t.Fatalf("Models() called %d times, want 1", calls)
	}

	// Installing a catalog invalidates the cache and enriches ContextEstimated windows.
	catCtx := h.Root().Fork("cat")
	r.SetCatalog(catCtx, stubCatalog{"m1": {ContextWindow: 500000}})
	if got := r.ContextWindow(ctx, ad, "m1"); got != 500000 {
		t.Fatalf("m1 enriched window = %d, want 500000", got)
	}
	if calls := ad.calls.Load(); calls != 2 {
		t.Fatalf("Models() called %d times after catalog set, want 2", calls)
	}

	// Disposing the catalog invalidates the cache again.
	catCtx.Dispose()
	if got := r.ContextWindow(ctx, ad, "m1"); got != 128000 {
		t.Fatalf("m1 window after catalog dispose = %d, want 128000", got)
	}
}

func TestEstimateToolSchemaCacheMatchesMarshal(t *testing.T) {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string", "description": "file path"},
		},
		"required": []string{"path"},
	}
	cases := []ToolSchema{
		{Name: "read_file", Description: "Read a file", Parameters: params},
		{Name: "noop_nil", Description: "Nil params", Parameters: nil},
		{Name: "noop_empty", Description: "Empty params", Parameters: map[string]any{}},
	}
	for _, ts := range cases {
		b, _ := json.Marshal(ts)
		want := EstimateTokens(string(b))
		if got := estimateToolSchema(ts); got != want {
			t.Fatalf("%s cold: got %d, want %d", ts.Name, got, want)
		}
		if got := estimateToolSchema(ts); got != want {
			t.Fatalf("%s warm: got %d, want %d", ts.Name, got, want)
		}
	}
}

func TestPromptCacheKeyAndReminders(t *testing.T) {
	if PromptCacheKey("", "s1") != "" || PromptCacheKey("a1", "") != "" {
		t.Fatal("empty id should produce empty key")
	}
	k1 := PromptCacheKey("agent-1", "sess-1")
	k2 := PromptCacheKey("agent-1", "sess-1")
	k3 := PromptCacheKey("agent-1", "sess-2")
	if len(k1) != 64 || k1 != k2 || k1 == k3 {
		t.Fatalf("unexpected cache keys: %q %q %q", k1, k2, k3)
	}

	if FormatReminders(nil) != "" || FormatReminders([]string{"", "   "}) != "" {
		t.Fatal("blank reminders should format empty")
	}
	block := FormatReminders([]string{"Task 1 open", "  ", "Goal round 2/5"})
	if block != "<system-reminder>\nTask 1 open\n\nGoal round 2/5\n</system-reminder>" {
		t.Fatalf("unexpected block: %q", block)
	}

	// Trailing user message gets an appended part without mutating original slice.
	origUser := []Message{TextMessage(RoleUser, "hi")}
	gotUser := ApplyReminders(origUser, []string{"note"})
	if len(origUser[0].Parts) != 1 {
		t.Fatal("mutated original user message parts")
	}
	if len(gotUser) != 1 || len(gotUser[0].Parts) != 2 || !strings.Contains(gotUser[0].Parts[1].Text, "<system-reminder>") {
		t.Fatalf("unexpected user reminders: %+v", gotUser)
	}

	// Trailing tool message gets a trailing RoleUser message.
	origTool := []Message{{Role: RoleTool, Parts: []Part{{Type: "tool_result", ToolResult: &ToolResult{CallID: "c1", Content: "ok"}}}}}
	gotTool := ApplyReminders(origTool, []string{"note"})
	if len(origTool) != 1 || len(gotTool) != 2 || gotTool[1].Role != RoleUser || !strings.Contains(gotTool[1].Text(), "<system-reminder>") {
		t.Fatalf("unexpected tool reminders: %+v", gotTool)
	}

	// EstimateRequest includes Reminders tokens.
	base := Request{System: "sys", Messages: origUser}
	withRem := Request{System: "sys", Messages: origUser, Reminders: []string{"extra dynamic status reminder text"}}
	if EstimateRequest(withRem) <= EstimateRequest(base) {
		t.Fatalf("EstimateRequest did not account for Reminders: %d vs %d", EstimateRequest(withRem), EstimateRequest(base))
	}
}
