package compaction

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestBackgroundBudgetsPreserveForeground(t *testing.T) {
	cfg := Config{KeepRecentRatio: .2, BackgroundKeepRecentTokens: 5000, BackgroundSummaryMaxTokens: 1200}
	if keep, summary := cfg.budgets(true, 1_000_000); keep != 5000 || summary != 1200 {
		t.Fatal("background", keep, summary)
	}
	if keep, summary := cfg.budgets(false, 1_000_000); keep != 200000 || summary != 4000 {
		t.Fatal("foreground", keep, summary)
	}
	cfg = Config{KeepRecentTokens: 1200, SummaryMaxTokens: 1100}
	if keep, summary := cfg.budgets(true, 1_000_000); keep != 1200 || summary != 1100 {
		t.Fatal("inherited", keep, summary)
	}
}

func TestForecastIncludesRewriteAndSummary(t *testing.T) {
	main := &llm.Pricing{Input: .1, Output: .5, CacheRead: .01, CacheWrite: .125}
	alt := &llm.Pricing{Input: .3, Output: 1.2, CacheRead: .006}
	for _, tc := range []struct {
		total, removed int
		want           bool
	}{{43000, 34000, false}, {85000, 75000, true}} {
		f := forecastCost(main, main, tc.total, tc.removed, tc.removed, 1100, true, true)
		if f == nil || (f.Avoided > f.Summary+f.Rewrite) != tc.want {
			t.Fatalf("warm %+v", f)
		}
		if math.Abs(f.Rewrite-float64(tc.total-tc.removed+1100)*.115/1e6) > 1e-12 {
			t.Fatal(f)
		}
		other := forecastCost(main, alt, tc.total, tc.removed, tc.removed, 1100, true, false)
		if other.Summary < other.Avoided || other.Summary < f.Summary {
			t.Fatal(other)
		}
	}
	if forecastCost(main, main, 85000, 75000, 75000, 1100, false, true) != nil || forecastCost(nil, main, 80000, 75000, 75000, 1100, true, false) != nil {
		t.Fatal("assumed warm or priced")
	}
	plain := &llm.Pricing{Input: 1, Output: 2}
	if f := forecastCost(plain, plain, 12000, 10000, 2400, 300, false, false); f == nil || f.Summary >= f.Avoided || f.Rewrite != 0 {
		t.Fatal(f)
	}
}

func TestSharedRequestRequiresIdenticalPublicPrefix(t *testing.T) {
	ref := llm.ModelRef{Provider: "gateway", Model: "m"}
	msgs := []llm.Message{llm.TextMessage(llm.RoleUser, "old"), llm.TextMessage(llm.RoleAssistant, "answer"), llm.TextMessage(llm.RoleUser, "kept")}
	q := &agentloop.RecordedRequest{ReusablePrefix: true, System: []agentloop.RecordedBlock{{Name: "sys", Text: "system"}}, Tools: []llm.ToolSchema{{Name: "read"}}, Messages: msgs}
	snap := requestSnapshot{sections: []prompt.Section{{Name: "sys", Text: "system"}}, tools: []llm.ToolSchema{{Name: "read"}}}
	build := func() *llm.Request { return sharedRequest(q, snap, msgs[:2], ref, "a", "s", 300) }
	req := build()
	if req == nil || req.System != "system" || len(req.Messages) != 3 || req.Messages[2].Text() == "kept" || msgs[2].Text() != "kept" || req.Store != nil || req.Session != "s" || req.NativeTools != nil || len(req.Tools) != 1 {
		t.Fatalf("unsafe request %+v", req)
	}
	q.ReusablePrefix = false
	if build() != nil {
		t.Fatal("hidden or restarted prefix reused")
	}
	q.ReusablePrefix = true
	q.System[0].Text = "changed"
	if build() != nil {
		t.Fatal("stale system")
	}
	q.System[0].Text = "system"
	q.Tools[0].Name = "revoked"
	if build() != nil {
		t.Fatal("stale tool")
	}
	q.Tools[0].Name = "read"
	q.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, "other"), msgs[1]}
	if build() != nil {
		t.Fatal("mismatched history")
	}
	q.Messages = msgs
	msgs[0].Parts[0].Attachment = &llm.Attachment{Name: "not-reusable"}
	if build() != nil {
		t.Fatal("attachment reused")
	}
}

func TestUsageAnchorDoesNotCrossSessionChanges(t *testing.T) {
	ref := llm.ModelRef{Provider: "gateway", Model: "m"}
	raw, _ := json.Marshal(session.AssistantMessage{Model: ref, Usage: llm.Usage{InputTokens: 10000, CacheRead: 9000}})
	ev := session.Event{Seq: 7, Type: session.TypeAssistantMessage, Data: raw, Agent: "a", Time: time.Now()}
	if u, seq, warm := latestUsage([]session.Event{ev}, "a", ref); !warm || seq != 7 || u.InputTokens != 10000 {
		t.Fatal("not anchored")
	}
	for _, kind := range []string{session.TypeCompaction, session.TypeModelChosen} {
		if _, _, warm := latestUsage([]session.Event{ev, {Type: kind, Agent: "a"}}, "a", ref); warm {
			t.Fatal("crossed", kind)
		}
	}
	if _, _, warm := latestUsage([]session.Event{ev}, "a", llm.ModelRef{Provider: "other", Model: "m"}); warm {
		t.Fatal("changed route")
	}
	ev.Time = ev.Time.Add(-time.Hour)
	if _, _, warm := latestUsage([]session.Event{ev}, "a", ref); warm {
		t.Fatal("expired cache")
	}
}

func TestSharedRequestAllowsDeferredToolsAndSetsCacheKey(t *testing.T) {
	ref := llm.ModelRef{Provider: "anthropic", Model: "claude-sonnet-5-6"}
	msgs := []llm.Message{llm.TextMessage(llm.RoleUser, "old"), llm.TextMessage(llm.RoleAssistant, "answer"), llm.TextMessage(llm.RoleUser, "kept")}
	tools := []llm.ToolSchema{{Name: "read"}, {Name: "mcp__search", Deferred: true, Group: "mcp"}}
	q := &agentloop.RecordedRequest{
		ReusablePrefix: true,
		System:         []agentloop.RecordedBlock{{Name: "base", Text: "system"}},
		Tools:          tools,
		Messages:       msgs,
	}
	snap := requestSnapshot{
		sections: []prompt.Section{{Name: "base", Text: "system"}},
		tools:    tools,
	}
	req := sharedRequest(q, snap, msgs[:2], ref, "agent-1", "sess-1", 300)
	if req == nil {
		t.Fatal("sharedRequest rejected matching deferred tools")
	}
	if req.PromptCacheKey != llm.PromptCacheKey("agent-1", "sess-1") {
		t.Fatalf("PromptCacheKey = %q, want %q", req.PromptCacheKey, llm.PromptCacheKey("agent-1", "sess-1"))
	}
	if len(req.SystemParts) != 1 || req.SystemParts[0].Name != "base" || req.SystemParts[0].Text != "system" {
		t.Fatalf("SystemParts = %+v", req.SystemParts)
	}
	if len(req.Tools) != 2 || !req.Tools[1].Deferred {
		t.Fatalf("Tools = %+v", req.Tools)
	}
}

func TestShortCorrectionsSurviveRepeatedLongRequests(t *testing.T) {
	var events []session.Event
	add := func(s string) {
		b, _ := json.Marshal(session.UserMessage{Text: s})
		events = append(events, session.Event{Seq: int64(len(events) + 1), Type: session.TypeUserMessage, Data: b})
	}
	add("初始回滚点 LIME41")
	add("最新版本改为 MICA42，撤销发布许可。")
	for range 15 {
		add("保留到交接 " + strings.Repeat("probe=pass ", 800))
	}
	b, _ := json.Marshal(agentloop.TurnEnd{Status: "completed"})
	events = append(events, session.Event{Type: session.TypeTurnEnd, Agent: "a", Seq: int64(len(events) + 1), Data: b})
	got := preserve("Done.", events, "a", "agent", int64(len(events)), 760, true)
	if !strings.Contains(got, "LIME41") || !strings.Contains(got, "最新版本改为 MICA42，撤销发布许可。") || llm.EstimateTokens(got) > 760 {
		t.Fatal(got)
	}
}

func TestFailedCheckpointBackoff(t *testing.T) {
	for _, reason := range []string{"model_failed", "incomplete_summary", "no_savings", "cancelled", "session_changed"} {
		b, _ := json.Marshal(End{Status: "skipped", SkipReason: reason, TokensAfter: 9000})
		events := []session.Event{{Type: TypeEnd, Agent: "a", Data: b}}
		want := reason != "cancelled" && reason != "session_changed"
		if retryTooSoon(events, "a", 9090, 7500) != want || retryTooSoon(events, "a", 16500, 7500) || retryTooSoon(events, "other", 9090, 7500) {
			t.Fatal(reason)
		}
		events = append(events, session.Event{Type: session.TypeCompaction, Agent: "a"})
		if retryTooSoon(events, "a", 9090, 7500) {
			t.Fatal("prior failure crossed a cut")
		}
	}
}

func TestPromptsEmphasizeItemizedPreservation(t *testing.T) {
	for name, promptText := range map[string]string{"summary": summarySystem, "background": backgroundSystem} {
		if !strings.Contains(promptText, "itemized identifiers") || !strings.Contains(promptText, "numeric/value tables") {
			t.Errorf("%s prompt missing itemized preservation guidance: %s", name, promptText)
		}
	}
}
