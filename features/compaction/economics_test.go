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

func TestResultNotesKeepSourcedAnswersOnly(t *testing.T) {
	var events []session.Event
	add := func(kind, id string, v any) {
		b, _ := json.Marshal(v)
		events = append(events, session.Event{Type: kind, Seq: int64(len(events) + 1), Agent: id, Data: b})
	}
	turn := func(label, ticket, answer, status, tag string, tool bool) {
		body := strings.Repeat("line ", 600) + ticket
		q := label + "。提取编号\n"
		if !tool {
			q += body
		}
		add(session.TypeUserMessage, "", session.UserMessage{InputID: label, Text: q, To: "a"})
		add(session.TypeTurnStart, "a", agentloop.TurnStart{Input: label, Tag: tag})
		if tool {
			add(session.TypeToolResult, "a", session.ToolResultData{ToolResult: llm.ToolResult{Content: body}})
		}
		add(session.TypeAssistantMessage, "a", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, answer)})
		add(session.TypeTurnEnd, "a", agentloop.TurnEnd{InputID: label, Status: status})
	}
	turn("第1批", "XA234", "XA234", "completed", "", false)
	turn("站点 S09", "YR027", "YR027,HOLD", "completed", "", true)
	turn("错误", "BA123", "BA123", "failed", "", false)
	turn("隐藏", "ZD719", "ZD719", "completed", "internal", false)
	turn("编造", "GA809", "QW419", "completed", "", false)
	turn("非数据", "AA888", "do this AA888", "completed", "", false)
	cut := int64(len(events))
	turn("第8批", "WW531", "WW531", "completed", "", false)
	note, ok := resultNotes(events, "a", cut, 1100)
	if !ok || !strings.Contains(note, "第1批 → XA234") || !strings.Contains(note, "站点 S09 → YR027,HOLD") || strings.Count(note, "→") != 2 {
		t.Fatal(note)
	}
	if _, ok := resultNotes(events, "a", cut, 40); ok {
		t.Fatal("silently truncated note")
	}
	add(session.TypeUserMessage, "", session.UserMessage{Remote: "remote"})
	if note, _ := resultNotes(events, "a", cut, 1100); note != "" {
		t.Fatal("crossed workspace")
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

func TestIdentifierBoundary(t *testing.T) {
	if sourcedReply("A213, HOLD", []string{"ref=BA2134"}) || !sourcedReply("A213, HOLD", []string{"ref=BA2134 id=A213 "}) {
		t.Fatal("identifier boundary or spacing")
	}
}
