package agentloop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
	fslocal "github.com/hedeqiang/crewbase/providers/fs/local"
	"github.com/hedeqiang/crewbase/providers/llm/anthropic"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
	shelllocal "github.com/hedeqiang/crewbase/providers/shell/local"
)

func isSystemReminderText(s string) bool {
	return strings.HasPrefix(s, "<system-reminder>") && strings.HasSuffix(s, "</system-reminder>")
}

// extractTailReminder returns the <system-reminder> text on the final message
// of req (if any) and returns a deep-ish copy of req.Messages with that single
// transient reminder stripped so consecutive turn prefixes can be compared
// byte-for-byte.
func stripTailReminder(msgs []llm.Message) (stripped []llm.Message, reminder string) {
	if len(msgs) == 0 {
		return nil, ""
	}
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	last := out[len(out)-1]
	if last.Role == llm.RoleUser && len(last.Parts) > 0 {
		lastPart := last.Parts[len(last.Parts)-1]
		if lastPart.Type == "text" && isSystemReminderText(lastPart.Text) {
			reminder = lastPart.Text
			if len(last.Parts) == 1 {
				out = out[:len(out)-1]
			} else {
				cp := make([]llm.Part, len(last.Parts)-1)
				copy(cp, last.Parts[:len(last.Parts)-1])
				last.Parts = cp
				out[len(out)-1] = last
			}
		}
	}
	return out, reminder
}

func assertNoReminderInMessages(t *testing.T, label string, msgs []llm.Message) {
	t.Helper()
	for i, m := range msgs {
		for j, p := range m.Parts {
			if strings.Contains(p.Text, "<system-reminder>") {
				t.Fatalf("%s: unexpected <system-reminder> in msg[%d].Parts[%d]: %q", label, i, j, p.Text)
			}
		}
	}
}

func mustMarshalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}

// TestHarnessMultiTurnPrefixStability verifies Invariant 1 (M5):
// Across multi-turn conversations with changing Taskboard state, incrementing
// Goal rounds & criteria, query-dependent Personal Memory recall, and Channel
// topic/focus context, req.System and all prior req.Messages remain 100%
// byte-identical across turns, dynamic state lands solely in the tail
// <system-reminder>, and ReusablePrefix stays true.
func TestHarnessMultiTurnPrefixStability(t *testing.T) {
	t.Parallel()

	t.Run("private_taskboard_goal_personal_memory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		h := kernel.NewHost(nil)
		t.Cleanup(h.Close)
		for _, item := range []struct {
			spec kernel.Spec
			cfg  map[string]any
		}{
			{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
			{prompt.Plugin, nil},
			{tools.Plugin, nil},
			{approval.Plugin, nil},
			{llm.Plugin, nil},
			{mock.Plugin, map[string]any{"ids": []string{"claude-code"}}},
			{router.Plugin, nil},
			{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"keeper/default"}}},
			{agentloop.Plugin, nil},
			{taskboard.Plugin, nil},
			{goals.Plugin, nil},
			{memory.PersonalPlugin, nil},
		} {
			if _, err := h.Load(item.spec, kernel.LoadOptions{Config: item.cfg}); err != nil {
				t.Fatalf("load %s: %v", item.spec.Name, err)
			}
		}

		llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
		m := mock.New("keeper", 200000)
		var turnSeq atomic.Int32
		m.Script = func(req llm.Request) (llm.Response, error) {
			n := turnSeq.Add(1)
			return llm.Response{
				Message:    llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("reply-%d", n)),
				StopReason: "end",
			}, nil
		}
		if err := llms.Register(h.Root(), prefixKeeper{m}); err != nil {
			t.Fatal(err)
		}

		agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
		boardSvc := kernel.Use[*taskboard.Service](h.Root(), taskboard.ServiceKey)
		goalSvc := kernel.Use[*goals.Service](h.Root(), goals.ServiceKey)
		sent := kernel.Use[agentloop.SentRequests](h.Root(), agentloop.SentRequestsKey)

		a, err := agents.Create(agent.Spec{
			Name:   "HarnessEval",
			Models: []llm.ModelRef{{Provider: "keeper", Model: "default"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		ss, err := a.Session()
		if err != nil {
			t.Fatal(err)
		}
		personalKey := a.PersonalAudience("desktop", "owner")

		// Seed personal memory preferences/facts across separate private turns.
		seed := func(text string) {
			t.Helper()
			if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: text, Personal: personalKey}); err != nil {
				t.Fatal(err)
			}
			if !agentloop.WaitIdle(a, 5*time.Second) {
				t.Fatalf("seed turn timed out: %q", text)
			}
		}
		seed("我偏好用简体中文回复。")
		seed("我们约定提现排查优先看链上哈希。")

		// Add tasks on the shared taskboard.
		strPtr := func(s string) *string { return &s }
		owner := a.ID()
		if _, err := boardSvc.Add(ss.ID(), taskboard.Actor{Agent: owner}, taskboard.Change{
			Title: strPtr("inspect-withdrawals"),
			Owner: strPtr(owner),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := boardSvc.Add(ss.ID(), taskboard.Actor{Agent: owner}, taskboard.Change{
			Title: strPtr("write-report"),
			Owner: strPtr(owner),
		}); err != nil {
			t.Fatal(err)
		}

		// Attach an authorized persistent goal (NoKickoff so we control turns).
		if _, err := goalSvc.Set(ss.ID(), goals.SetOptions{
			Objective: "audit withdrawal latency",
			MaxRounds: 4,
			Criteria:  []string{"check-onchain-hash", "publish-summary"},
			Authorize: true,
			NoKickoff: true,
			By:        "owner",
		}); err != nil {
			t.Fatal(err)
		}

		// Pause automatic goal continuation after round 1 so we observe both:
		//   - round 0 -> round 1 (automatic goal continuation inside turn A), and
		//   - a subsequent user turn with mutated taskboard + different personal query.
		startIdx := len(m.Requests())

		// Turn A: user asks about withdrawals (recalls "链上哈希"); goal runs rounds
		// until maxRounds (4) or we complete after round 2. Let's advance naturally
		// through 2 automatic goal rounds, then pause/inspect or complete.
		var reqCount int32
		m.Script = func(req llm.Request) (llm.Response, error) {
			c := atomic.AddInt32(&reqCount, 1)
			switch c {
			case 1:
				// Mutate taskboard & record checkpoint between round 0 and round 1.
				_, _ = boardSvc.Update(ss.ID(), "1", taskboard.Actor{Agent: owner}, taskboard.Change{Status: strPtr(taskboard.StatusDoing)})
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "round-0-progress"), StopReason: "end"}, nil
			case 2:
				// Advance taskboard again and pause goal so turn finishes cleanly.
				_, _ = boardSvc.Update(ss.ID(), "1", taskboard.Actor{Agent: owner}, taskboard.Change{Status: strPtr(taskboard.StatusDone)})
				_, _ = goalSvc.Pause(ss.ID(), "owner")
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "round-1-progress"), StopReason: "end"}, nil
			default:
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("reply-%d", c)), StopReason: "end"}, nil
			}
		}

		if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: "查一下提现订单", Personal: personalKey}); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("turn A timed out")
		}

		// Resume goal for Turn B with a totally different personal memory query ("帮我翻译诗歌")
		// and updated taskboard (#1 done, #2 todo).
		if _, err := goalSvc.Resume(ss.ID(), "owner"); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("resume kickoff timed out")
		}
		_, _ = goalSvc.Pause(ss.ID(), "owner")
		if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Text: "帮我翻译诗歌", Personal: personalKey}); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("turn B timed out")
		}

		reqs := m.Requests()[startIdx:]
		if len(reqs) < 3 {
			t.Fatalf("expected at least 3 post-setup requests, got %d", len(reqs))
		}

		wantSystem := reqs[0].System
		wantKey := llm.PromptCacheKey(a.ID(), ss.ID())
		if wantKey == "" {
			t.Fatal("expected non-empty PromptCacheKey")
		}

		var prevStripped []llm.Message
		var sawRound0, sawRound1, sawWithdrawRecall, sawPoemNoWithdraw bool
		var sawTask1Todo, sawTask1Done bool

		for i, req := range reqs {
			if req.System != wantSystem {
				t.Fatalf("req[%d].System mutated!\nwant:\n%s\ngot:\n%s", i, wantSystem, req.System)
			}
			if req.PromptCacheKey != wantKey {
				t.Fatalf("req[%d].PromptCacheKey = %q, want %q", i, req.PromptCacheKey, wantKey)
			}
			if len(req.Reminders) != 0 {
				t.Fatalf("req[%d].Reminders not cleared before send: %v", i, req.Reminders)
			}
			for _, forbidden := range []string{"Task board", "[Active autonomous goal]", "Current personal records", "Rounds used:", "<system-reminder>"} {
				if strings.Contains(req.System, forbidden) {
					t.Fatalf("req[%d].System polluted with dynamic token %q", i, forbidden)
				}
			}

			stripped, rem := stripTailReminder(req.Messages)
			assertNoReminderInMessages(t, fmt.Sprintf("req[%d]", i), stripped)
			if rem == "" {
				t.Fatalf("req[%d] missing tail <system-reminder>", i)
			}
			if strings.Contains(rem, "Rounds used: 0/4") {
				sawRound0 = true
			}
			if strings.Contains(rem, "Rounds used: 1/4") {
				sawRound1 = true
			}
			if strings.Contains(rem, "#1 [ready] inspect-withdrawals") {
				sawTask1Todo = true
			}
			if strings.Contains(rem, "#1 [done] inspect-withdrawals") {
				sawTask1Done = true
			}
			if strings.Contains(rem, "链上哈希") {
				sawWithdrawRecall = true
			}
			if i == len(reqs)-1 && !strings.Contains(rem, "链上哈希") && strings.Contains(rem, "简体中文") {
				sawPoemNoWithdraw = true
			}

			if i > 0 {
				if len(stripped) < len(prevStripped) {
					t.Fatalf("req[%d] message count shrank from %d to %d", i, len(prevStripped), len(stripped))
				}
				gotPrefix := mustMarshalJSON(t, stripped[:len(prevStripped)])
				wantPrefix := mustMarshalJSON(t, prevStripped)
				if gotPrefix != wantPrefix {
					t.Fatalf("req[%d] prior messages prefix diverged!\nwant:\n%s\ngot:\n%s", i, wantPrefix, gotPrefix)
				}
			}
			prevStripped = stripped
		}

		if !sawRound0 || !sawRound1 {
			t.Fatalf("expected goal round progression in tail reminders (round0=%v round1=%v)", sawRound0, sawRound1)
		}
		if !sawTask1Todo || !sawTask1Done {
			t.Fatalf("expected taskboard state transition in tail reminders (todo=%v done=%v)", sawTask1Todo, sawTask1Done)
		}
		if !sawWithdrawRecall || !sawPoemNoWithdraw {
			t.Fatalf("expected query-dependent personal memory recall in tail reminders (withdraw=%v poemNoWithdraw=%v)", sawWithdrawRecall, sawPoemNoWithdraw)
		}

		// Persisted session log must never contain transient <system-reminder>.
		for _, ev := range ss.Events() {
			if strings.Contains(string(ev.Data), "<system-reminder>") {
				t.Fatalf("transient reminder leaked into persisted session event %s", ev.Type)
			}
		}

		// ReusablePrefix must remain true so shared_prefix background compaction works.
		rec, _, ok := sent.LastSent(a.ID(), ss.ID())
		if !ok || !rec.ReusablePrefix {
			t.Fatalf("expected ReusablePrefix=true in private session with taskboard+goal+personal memory, got ok=%v rec=%+v", ok, rec)
		}
	})

	t.Run("channel_topic_and_focus", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		h := kernel.NewHost(nil)
		t.Cleanup(h.Close)
		for _, item := range []struct {
			spec kernel.Spec
			cfg  map[string]any
		}{
			{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
			{prompt.Plugin, nil},
			{tools.Plugin, nil},
			{approval.Plugin, nil},
			{llm.Plugin, nil},
			{mock.Plugin, map[string]any{"ids": []string{"claude-code"}}},
			{router.Plugin, nil},
			{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"keeper/default"}}},
			{agentloop.Plugin, nil},
			{taskboard.Plugin, nil},
			{channel.Plugin, nil},
		} {
			if _, err := h.Load(item.spec, kernel.LoadOptions{Config: item.cfg}); err != nil {
				t.Fatalf("load %s: %v", item.spec.Name, err)
			}
		}

		llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
		m := mock.New("keeper", 200000)
		if err := llms.Register(h.Root(), prefixKeeper{m}); err != nil {
			t.Fatal(err)
		}
		agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
		chSvc := kernel.Use[*channel.Service](h.Root(), channel.ServiceKey)
		boardSvc := kernel.Use[*taskboard.Service](h.Root(), taskboard.ServiceKey)
		sent := kernel.Use[agentloop.SentRequests](h.Root(), agentloop.SentRequestsKey)

		a, err := agents.Create(agent.Spec{Name: "Ada", Models: []llm.ModelRef{{Provider: "keeper", Model: "default"}}})
		if err != nil {
			t.Fatal(err)
		}
		b, err := agents.Create(agent.Spec{Name: "Bo", Models: []llm.ModelRef{{Provider: "keeper", Model: "default"}}})
		if err != nil {
			t.Fatal(err)
		}
		ch, err := chSvc.Create("harness", []string{a.ID(), b.ID()}, "", "lin")
		if err != nil {
			t.Fatal(err)
		}

		// Turn 1: main feed turn.
		if _, err := chSvc.Post(ch.ID, "@Ada start checklist", "lin"); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("channel turn 1 timed out")
		}

		// Add an open taskboard item and start a topic turn.
		title := "channel-task"
		if _, err := boardSvc.Add(ch.ID, taskboard.Actor{Agent: a.ID()}, taskboard.Change{Title: &title}); err != nil {
			t.Fatal(err)
		}
		topicRes, err := chSvc.PostTopic(ch.ID, "@Ada open topic alpha", "lin", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("channel turn 2 timed out")
		}

		// Turn 3: two joined messages in the topic trigger concurrent focus reminder.
		a.Pause()
		if _, err := chSvc.PostTopic(ch.ID, "@Ada draft outline", "lin", nil, topicRes.Thread); err != nil {
			t.Fatal(err)
		}
		if _, err := chSvc.PostTopic(ch.ID, "keep it under 3 bullets", "lin", nil, topicRes.Thread); err != nil {
			t.Fatal(err)
		}
		a.Resume()
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("channel turn 3 timed out")
		}

		reqs := m.Requests()
		if len(reqs) != 3 {
			t.Fatalf("expected 3 channel requests, got %d", len(reqs))
		}
		wantSystem := reqs[0].System
		var prevStripped []llm.Message
		for i, req := range reqs {
			if req.System != wantSystem {
				t.Fatalf("channel req[%d].System mutated!\nwant:\n%s\ngot:\n%s", i, wantSystem, req.System)
			}
			for _, forbidden := range []string{"Shared channel.", "This turn works in topic #", "Answer all messages marked for this turn", "Task board"} {
				if strings.Contains(req.System, forbidden) {
					t.Fatalf("channel req[%d].System polluted with %q", i, forbidden)
				}
			}
			stripped, rem := stripTailReminder(req.Messages)
			assertNoReminderInMessages(t, fmt.Sprintf("channel req[%d]", i), stripped)
			if !strings.Contains(rem, "Shared channel.") {
				t.Fatalf("channel req[%d] missing channel reminder: %q", i, rem)
			}
			if i == 1 && (!strings.Contains(rem, fmt.Sprintf("This turn works in topic #%d", topicRes.Thread)) || !strings.Contains(rem, "channel-task")) {
				t.Fatalf("channel req[1] missing topic/taskboard reminder: %q", rem)
			}
			if i == 2 && !strings.Contains(rem, "Answer all messages marked for this turn together") {
				t.Fatalf("channel req[2] missing concurrent focus reminder: %q", rem)
			}
			if i > 0 {
				gotPrefix := mustMarshalJSON(t, stripped[:len(prevStripped)])
				wantPrefix := mustMarshalJSON(t, prevStripped)
				if gotPrefix != wantPrefix {
					t.Fatalf("channel req[%d] prior messages prefix diverged!\nwant:\n%s\ngot:\n%s", i, wantPrefix, gotPrefix)
				}
			}
			prevStripped = stripped
		}

		rec, _, ok := sent.LastSent(a.ID(), ch.ID)
		if !ok || !rec.ReusablePrefix {
			t.Fatalf("expected ReusablePrefix=true in channel session, got ok=%v rec=%+v", ok, rec)
		}
	})
}

func countCacheControl(v any) int {
	switch x := v.(type) {
	case map[string]any:
		n := 0
		if _, ok := x["cache_control"]; ok {
			n++
		}
		for _, child := range x {
			n += countCacheControl(child)
		}
		return n
	case []any:
		n := 0
		for _, item := range x {
			n += countCacheControl(item)
		}
		return n
	default:
		return 0
	}
}

// TestHarnessToolSearchAndAnthropicCacheBreakpoints verifies Invariant 2 (M5):
//   - On Generic Tool Search, UI keywords promote deferred preview tools on demand.
//   - On Native Tool Search (Anthropic Claude 5.6), UI keywords keep preview tools
//     non-deferred while leaving non-UI deferred tools deferred behind BM25 tool search.
//   - Total Anthropic cache_control breakpoints across tools + multi-block SystemParts
//   - messages never exceed anthropic.MaxCacheBreakpoints (4).
func TestHarnessToolSearchAndAnthropicCacheBreakpoints(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	e.register(coreTools(2)...)
	e.register(fixture(t)...)

	uiTools := coreTools(3)
	uiTools[0].Name, uiTools[0].Group, uiTools[0].Load = "preview_open", "preview", tools.LoadDeferred
	uiTools[1].Name, uiTools[1].Group, uiTools[1].Load = "show_page", "preview", tools.LoadDeferred
	uiTools[2].Name, uiTools[2].Group, uiTools[2].Load = "browser_open", "browser", tools.LoadDeferred
	e.register(uiTools...)

	// Register a volatile prompt section so Anthropic builds dual system blocks
	// (stable prefix + trailing volatile block) alongside tools & message breakpoints.
	pa := kernel.Use[*prompt.Assembler](e.h.Root(), prompt.ServiceKey)
	pa.Register(e.h.Root(), prompt.Static("agent-memory", 90, "## Agent Memory\nremembered preference"))

	// 1. Generic Tool Search: UI keyword promotes preview_open & show_page.
	genericAd, _ := e.llms.Get("claude-code")
	planner := kernel.Use[agentloop.ToolPlanner](e.h.Root(), agentloop.ToolPlannerKey)
	aGeneric, err := e.agents.Create(agent.Spec{Name: "GenericUI"})
	if err != nil {
		t.Fatal(err)
	}
	ssGen, _ := aGeneric.Session()
	ssGen.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: aGeneric.ID(), Text: "你好"})
	plainTools := planner.PlannedTools(aGeneric, ssGen, genericAd, "default", 128000)
	if has(plainTools, "preview_open") || has(plainTools, "show_page") {
		t.Fatalf("generic search should keep preview tools deferred on plain greeting: %v", names(plainTools))
	}
	ssGen.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: aGeneric.ID(), Text: "帮我做一个交互页面预览 dashboard"})
	uiPlanned := planner.PlannedTools(aGeneric, ssGen, genericAd, "default", 128000)
	if !has(uiPlanned, "preview_open") || !has(uiPlanned, "show_page") || has(uiPlanned, "browser_open") {
		t.Fatalf("generic search UI promotion mismatch: got %v", names(uiPlanned))
	}

	// 2. Native Tool Search via real Anthropic adapter against a local httptest server.
	var (
		mu       sync.Mutex
		captured map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		captured = body
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_eval\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5-6\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":100,\"output_tokens\":0}}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"done\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		} {
			_, _ = io.WriteString(w, ev)
		}
	}))
	defer srv.Close()

	anthAd := anthropic.New(nil, anthropic.ProviderConfig{
		ID:      "anthropic-eval",
		BaseURL: srv.URL,
		APIKey:  "sk-ant-eval-test",
	})
	if err := e.llms.Register(e.h.Root(), anthAd); err != nil {
		t.Fatal(err)
	}
	// Inject a transient reminder to verify Anthropic places its message
	// cache breakpoint on the persistent block, never on <system-reminder>.
	agentloop.Request.Use(e.h.Root(), func(ctx context.Context, args agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
		args.Request.Reminders = append(args.Request.Reminders, "Task board: #1 [ready] build dashboard")
		return next(ctx, args)
	})

	aNative, err := e.agents.Create(agent.Spec{
		Name:   "NativeUI",
		Models: []llm.ModelRef{{Provider: "anthropic-eval", Model: "claude-opus-5-6"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	end, err := agentloop.RunInput(t.Context(), e.h.Root(), aNative, agent.Input{
		Text: "帮我做一个交互页面预览 dashboard",
	}, nil)
	if err != nil || end.Status != "completed" {
		t.Fatalf("native Anthropic run failed: end=%+v err=%v", end, err)
	}

	mu.Lock()
	body := captured
	mu.Unlock()
	if body == nil {
		t.Fatal("Anthropic server received no request")
	}

	// Verify tool search entry, promoted non-deferred UI tools, and deferred non-UI tools.
	rawTools, _ := body["tools"].([]any)
	var sawSearch, sawPreviewOpen, sawShowPage, sawDeferredBrowser bool
	for _, entry := range rawTools {
		m, _ := entry.(map[string]any)
		if m["type"] == "tool_search_tool_bm25_20251119" {
			sawSearch = true
			continue
		}
		name, _ := m["name"].(string)
		deferred, _ := m["defer_loading"].(bool)
		if deferred && m["cache_control"] != nil {
			t.Fatalf("deferred tool %q must not carry cache_control", name)
		}
		switch name {
		case "preview_open":
			if deferred {
				t.Fatalf("preview_open should be non-deferred when UI keyword hits")
			}
			sawPreviewOpen = true
		case "show_page":
			if deferred {
				t.Fatalf("show_page should be non-deferred when UI keyword hits")
			}
			sawShowPage = true
		case "browser_open":
			if !deferred {
				t.Fatalf("browser_open should remain deferred when only preview keyword hits")
			}
			sawDeferredBrowser = true
		}
	}
	if !sawSearch || !sawPreviewOpen || !sawShowPage || !sawDeferredBrowser {
		t.Fatalf("native tool search assertion failed: search=%v preview_open=%v show_page=%v deferred_browser=%v",
			sawSearch, sawPreviewOpen, sawShowPage, sawDeferredBrowser)
	}

	// Verify dual system blocks, uncached tail <system-reminder>, persistent
	// message breakpoint, and total cache_control breakpoints <= 4.
	sysBlocks, _ := body["system"].([]any)
	if len(sysBlocks) != 2 {
		t.Fatalf("expected 2 Anthropic system blocks (stable prefix + volatile memory), got %d", len(sysBlocks))
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("Anthropic request missing messages")
	}
	lastContent, _ := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	if len(lastContent) < 2 {
		t.Fatalf("expected persistent block + uncached reminder block, got %v", lastContent)
	}
	tailBlock := lastContent[len(lastContent)-1].(map[string]any)
	if txt, _ := tailBlock["text"].(string); !isSystemReminderText(txt) {
		t.Fatalf("expected trailing <system-reminder> block, got %v", tailBlock)
	}
	if tailBlock["cache_control"] != nil {
		t.Fatalf("transient <system-reminder> block must NOT carry cache_control: %v", tailBlock)
	}
	prevBlock := lastContent[len(lastContent)-2].(map[string]any)
	if prevBlock["cache_control"] == nil {
		t.Fatalf("persistent block before <system-reminder> should carry cache_control: %v", prevBlock)
	}
	totalCC := countCacheControl(body)
	if totalCC == 0 || totalCC > anthropic.MaxCacheBreakpoints {
		t.Fatalf("Anthropic cache_control count = %d, want in [1, %d]", totalCC, anthropic.MaxCacheBreakpoints)
	}

	// Non-Claude-5.6 model must also receive dual system blocks (B-15).
	aSonnet55, err := e.agents.Create(agent.Spec{
		Name:   "Sonnet55",
		Models: []llm.ModelRef{{Provider: "anthropic-eval", Model: "claude-sonnet-5-5"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	end, err = agentloop.RunInput(t.Context(), e.h.Root(), aSonnet55, agent.Input{Text: "hello"}, nil)
	if err != nil || end.Status != "completed" {
		t.Fatalf("claude-sonnet-5-5 run failed: end=%+v err=%v", end, err)
	}
	mu.Lock()
	body55 := captured
	mu.Unlock()
	if sys55, _ := body55["system"].([]any); len(sys55) != 2 {
		t.Fatalf("claude-sonnet-5-5 should also get 2 Anthropic system blocks, got %d", len(sys55))
	}
}

// TestHarnessThresholdSkipAndOverflowCompactionRecovery verifies Invariant 3 (M5):
// When threshold compaction is attempted and skipped (didCompact=false), a
// subsequent ErrContextOverflow from the LLM still triggers emergency "overflow"
// compaction, commits the compaction event, and recovers cleanly.
func TestHarnessThresholdSkipAndOverflowCompactionRecovery(t *testing.T) {
	t.Parallel()
	e := configuredEnv(t, t.TempDir(), map[string]any{
		"compactThreshold": 0.0001,
		"defaultWindow":    100,
	})
	comp := &stubCompactor{commit: func(reason string) bool {
		// Threshold compaction skips; emergency overflow compaction commits.
		return reason == "overflow"
	}}
	e.h.Root().MustProvide(agentloop.CompactionKey, comp)

	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	var attempts atomic.Int32
	m.Script = func(req llm.Request) (llm.Response, error) {
		if attempts.Add(1) == 1 {
			return llm.Response{}, &llm.Error{
				Kind:     llm.ErrContextOverflow,
				Provider: "claude-code",
				Message:  "prompt exceeds context window",
			}
		}
		// Verify emergency compaction summary is present on the retry request.
		joined := mustMarshalJSON(t, req.Messages)
		if !strings.Contains(joined, "compacted:overflow") {
			return llm.Response{}, fmt.Errorf("retry request missing overflow compaction summary: %s", joined)
		}
		return llm.Response{
			Message:    llm.TextMessage(llm.RoleAssistant, "overflow-recovered"),
			StopReason: "end",
		}, nil
	}

	a, err := e.agents.Create(agent.Spec{Name: "OverflowGuard"})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	end, err := agentloop.RunInput(t.Context(), e.h.Root(), a, agent.Input{
		Session: ss.ID(),
		Text:    strings.Repeat("large context payload ", 40),
	}, nil)
	if err != nil || end.Status != "completed" || end.Text != "overflow-recovered" {
		t.Fatalf("expected recovery after skipped threshold + overflow compaction, got end=%+v err=%v", end, err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("model attempts = %d, want 2", attempts.Load())
	}
	comp.mu.Lock()
	gotReasons := append([]string(nil), comp.reasons...)
	comp.mu.Unlock()
	if !reflect.DeepEqual(gotReasons, []string{"threshold", "overflow"}) {
		t.Fatalf("compaction reasons = %v, want [threshold overflow]", gotReasons)
	}
	// Verify compaction event was persisted to the session log.
	var sawCompaction bool
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeCompaction {
			sawCompaction = true
		}
	}
	if !sawCompaction {
		t.Fatal("expected committed session.TypeCompaction event after overflow recovery")
	}
}

// TestHarnessLargeToolOutputSafeSpill verifies Invariant 4 (M5):
// A >32KiB tool output containing a PEM private key and secret token straddling
// the head/tail truncation boundary is redacted BEFORE head+tail truncation:
//   - tail error diagnostic is preserved in the returned output,
//   - neither the truncated output nor the spilled file contains any plaintext secret,
//   - the spilled file has restricted permissions and is readable via sandbox read_file
//     within the same session (and read-only against write_file).
func TestHarnessLargeToolOutputSafeSpill(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, item := range []struct {
		spec kernel.Spec
		cfg  map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{llm.Plugin, nil},
		{mock.Plugin, map[string]any{"ids": []string{"claude-code"}}},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default"}}},
		{sandboxnone.Plugin, nil},
		{shelllocal.Plugin, nil},
		{fslocal.Plugin, nil},
		{toolsbasic.Plugin, nil},
		{agentloop.Plugin, nil},
	} {
		if _, err := h.Load(item.spec, kernel.LoadOptions{Config: item.cfg}); err != nil {
			t.Fatalf("load %s: %v", item.spec.Name, err)
		}
	}

	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	a, err := agents.Create(agent.Spec{Name: "SpillGuard"})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}

	const (
		pemMarker   = "MIIEpAIBAAKCAQEA7BOUNDARYSECRETKEYBODYFRAGMENT9876543210"
		extraSecret = "super-sensitive-db-password-9988776655"
		tailError   = "FATAL: database migration 042 failed: syntax error at line 99"
	)
	// Place the PEM private key right across the head truncation boundary
	// (DefaultMaxResultBytes = 32 KiB; head budget is 35% ≈ 11,468 bytes).
	headPad := strings.Repeat("INFO processing batch row ok\n", 386) // ~11,194 bytes
	pemKey := "-----BEGIN RSA PRIVATE KEY-----\n" +
		strings.Repeat(pemMarker+"\n", 40) +
		"-----END RSA PRIVATE KEY-----\n"
	middlePad := strings.Repeat("DEBUG intermediate diagnostic trace line\n", 800) // ~32 KiB
	rawOutput := headPad + pemKey + "AUTH_PASS=" + extraSecret + "\n" + middlePad + tailError + "\n"
	if len(rawOutput) <= toolsbasic.DefaultMaxResultBytes {
		t.Fatalf("test fixture must exceed %d bytes, got %d", toolsbasic.DefaultMaxResultBytes, len(rawOutput))
	}

	var spilledPath string
	reg.Register(h.Root(), &tools.Tool{
		Name:        "emit_large_log",
		Category:    tools.CategoryRead,
		Description: "emits a large log output for spill testing",
		Params:      tools.Schema(map[string]any{}),
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			out, sp, trunc := toolsbasic.ClipOutputContext(ctx, call, "emit_large_log", rawOutput, toolsbasic.DefaultMaxResultBytes, extraSecret)
			if !trunc || sp == "" {
				return tools.Errorf("expected truncation and spill, trunc=%v spill=%q", trunc, sp), nil
			}
			spilledPath = sp
			return tools.Text(out), nil
		},
	})

	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("claude-code")
	m := ad.(*mock.Adapter)
	var step atomic.Int32
	m.Script = func(req llm.Request) (llm.Response, error) {
		if step.Add(1) == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{
					Role: llm.RoleAssistant,
					Parts: []llm.Part{{
						Type:     "tool_call",
						ToolCall: &llm.ToolCall{ID: "call_spill_1", Name: "emit_large_log", Args: json.RawMessage(`{}`)},
					}},
				},
			}, nil
		}
		return llm.Response{
			StopReason: "end",
			Message:    llm.TextMessage(llm.RoleAssistant, "inspected spill"),
		}, nil
	}

	end, err := agentloop.RunInput(t.Context(), h.Root(), a, agent.Input{
		Session: ss.ID(),
		Text:    "run emit_large_log",
	}, nil)
	if err != nil || end.Status != "completed" {
		t.Fatalf("spill run failed: end=%+v err=%v", end, err)
	}
	if spilledPath == "" {
		t.Fatal("expected spill file path to be created")
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(spilledPath)) })

	// 1. Inspect the tool result seen by the model on step 2.
	reqs := m.Requests()
	if len(reqs) < 2 {
		t.Fatalf("expected 2 model requests, got %d", len(reqs))
	}
	toolResultJSON := mustMarshalJSON(t, reqs[1].Messages)
	if !strings.Contains(toolResultJSON, tailError) {
		t.Fatalf("tail error lost during head+tail truncation: %s", toolResultJSON)
	}
	if !strings.Contains(toolResultJSON, "[redacted]") {
		t.Fatalf("expected [redacted] marker in truncated tool result")
	}
	if strings.Contains(toolResultJSON, pemMarker) || strings.Contains(toolResultJSON, extraSecret) {
		t.Fatalf("plaintext secret leaked into truncated tool output")
	}

	// 2. Inspect the spilled file on disk: no plaintext secrets, tail error intact, 0600 perms.
	spilledBytes, err := os.ReadFile(spilledPath)
	if err != nil {
		t.Fatalf("read spill file: %v", err)
	}
	spilledText := string(spilledBytes)
	if strings.Contains(spilledText, pemMarker) || strings.Contains(spilledText, extraSecret) {
		t.Fatal("plaintext secret leaked into spilled file on disk")
	}
	if !strings.Contains(spilledText, "[redacted]") || !strings.Contains(spilledText, tailError) {
		t.Fatal("spilled file missing expected redacted marker or tail error")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(spilledPath)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("spill file permissions = %o, want 0600", fi.Mode().Perm())
		}
	}

	// 3. Same session can read the spilled file in sandbox mode, but cannot tamper with it.
	readExe := reg.Run(t.Context(), h.Root(), tools.Call{
		ID:        "call_read_spill",
		Name:      "read_file",
		Args:      []byte(fmt.Sprintf(`{"path":%q,"offset":1,"limit":5}`, spilledPath)),
		Agent:     a.ID(),
		Mode:      agent.ModeSandbox,
		Workspace: a.Workspace(),
		Session:   ss,
	})
	if readExe.Denied || readExe.Result.IsError {
		t.Fatalf("same-session read_file on spill file failed: %+v", readExe)
	}
	writeExe := reg.Run(t.Context(), h.Root(), tools.Call{
		ID:        "call_write_spill",
		Name:      "write_file",
		Args:      []byte(fmt.Sprintf(`{"path":%q,"content":"tamper"}`, spilledPath)),
		Agent:     a.ID(),
		Mode:      agent.ModeSandbox,
		Workspace: a.Workspace(),
		Session:   ss,
	})
	if !writeExe.Denied && !writeExe.Result.IsError {
		t.Fatalf("write_file on read-only spill file should be rejected: %+v", writeExe)
	}
}

// TestHarnessLayeredRedactionPolicy verifies the end-to-end layered redaction
// invariant across agentloop, redact, credentials, and toolsbasic:
//   - On cloud models, assistant replies keep code examples (example sk-proj-...
//     and example PEM) intact while 100% scrubbing real Vault secrets, and large
//     tool outputs redact BOTH boundary-straddling PEM/tokens and Vault secrets
//     before slicing/spilling.
//   - On pure local models (adapter Kind() == "local"), large tool outputs skip
//     broad regex patterns while still 100% scrubbing real Vault secrets before
//     slicing/spilling.
func TestHarnessLayeredRedactionPolicy(t *testing.T) {
	t.Parallel()

	const (
		vaultSecret = "harness-real-vault-secret-776655"
		exampleKey  = "sk-proj-harnessexample1234567890"
		pemMarker   = "MIIEpAIBAAKCAQEAHARNESSPEMMARKER999999"
	)

	runHarness := func(t *testing.T, localModel bool) (streamed, savedReply, toolResultSeen, spilledText string) {
		t.Helper()
		root := t.TempDir()
		h := kernel.NewHost(nil)
		t.Cleanup(h.Close)
		providerID := "cloud-eval"
		if localModel {
			providerID = "ollama-eval"
		}
		for _, item := range []struct {
			spec kernel.Spec
			cfg  map[string]any
		}{
			{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
			{prompt.Plugin, nil},
			{tools.Plugin, nil},
			{approval.Plugin, nil},
			{credentials.Plugin, map[string]any{"root": root}},
			{redact.Plugin, nil},
			{llm.Plugin, nil},
			{mock.Plugin, map[string]any{"ids": []string{providerID}}},
			{router.Plugin, nil},
			{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{providerID + "/default"}}},
			{sandboxnone.Plugin, nil},
			{shelllocal.Plugin, nil},
			{fslocal.Plugin, nil},
			{toolsbasic.Plugin, nil},
			{agentloop.Plugin, nil},
		} {
			if _, err := h.Load(item.spec, kernel.LoadOptions{Config: item.cfg}); err != nil {
				t.Fatalf("load %s: %v", item.spec.Name, err)
			}
		}

		r := h.Root()
		creds := kernel.Use[*credentials.Service](r, credentials.ServiceKey)
		if err := creds.Set("vault:crewbase/harness_key", vaultSecret); err != nil {
			t.Fatal(err)
		}
		ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get(providerID)
		m := ad.(*mock.Adapter)
		if localModel {
			m.SetKind("local")
		}

		headPad := strings.Repeat("INFO batch line ok\n", 560)
		pemKey := "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat(pemMarker+"\n", 40) + "-----END RSA PRIVATE KEY-----\n"
		tailPad := strings.Repeat("DEBUG trace line\n", 1400)
		rawToolOut := headPad + pemKey + "VAULT=" + vaultSecret + "\nENV=" + exampleKey + "\n" + tailPad + "END_OK\n"

		var spilledPath string
		kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{
			Name:     "dump_big",
			Category: tools.CategoryRead,
			Params:   tools.Schema(map[string]any{}),
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				out, sp, trunc := toolsbasic.ClipOutputContext(ctx, call, "dump_big", rawToolOut, toolsbasic.DefaultMaxResultBytes)
				if !trunc || sp == "" {
					return tools.Errorf("expected spill, trunc=%v sp=%q", trunc, sp), nil
				}
				spilledPath = sp
				return tools.Text(out), nil
			},
		})

		var step atomic.Int32
		m.Script = func(req llm.Request) (llm.Response, error) {
			if step.Add(1) == 1 {
				return llm.Response{
					StopReason: "tool_use",
					Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{
						Type:     "tool_call",
						ToolCall: &llm.ToolCall{ID: "call_1", Name: "dump_big", Args: json.RawMessage(`{}`)},
					}}},
				}, nil
			}
			for _, msg := range req.Messages {
				for _, p := range msg.Parts {
					if p.ToolResult != nil {
						toolResultSeen = p.ToolResult.Content
					}
				}
			}
			return llm.Response{
				StopReason: "end",
				Message: llm.TextMessage(
					llm.RoleAssistant,
					"Example: "+exampleKey+" Vault: "+vaultSecret,
				),
			}, nil
		}

		var sb strings.Builder
		agentloop.Stream.Listen(r, func(e agentloop.StreamEvent) {
			if e.Chunk.Type == "text" {
				sb.WriteString(e.Chunk.Text)
			}
		})

		a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "RedactEval"})
		if err != nil {
			t.Fatal(err)
		}
		ss, _ := a.Session()
		end, err := agentloop.RunInput(t.Context(), r, a, agent.Input{Session: ss.ID(), Text: "run"}, nil)
		if err != nil || end.Status != "completed" {
			t.Fatalf("run failed: end=%+v err=%v", end, err)
		}
		if spilledPath == "" {
			t.Fatal("missing spill file")
		}
		t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(spilledPath)) })
		spBytes, err := os.ReadFile(spilledPath)
		if err != nil {
			t.Fatal(err)
		}
		return sb.String(), end.Text, toolResultSeen, string(spBytes)
	}

	t.Run("cloud_model", func(t *testing.T) {
		t.Parallel()
		streamed, savedReply, toolOut, spilled := runHarness(t, false)
		wantReply := "Example: " + exampleKey + " Vault: [redacted]"
		if streamed != wantReply || savedReply != wantReply {
			t.Fatalf("cloud reply mismatch: streamed=%q saved=%q want=%q", streamed, savedReply, wantReply)
		}
		for label, s := range map[string]string{"toolOut": toolOut, "spilled": spilled} {
			if strings.Contains(s, vaultSecret) || strings.Contains(s, pemMarker) || strings.Contains(s, exampleKey) {
				t.Fatalf("cloud %s leaked secret or pattern", label)
			}
			if !strings.Contains(s, "[redacted]") {
				t.Fatalf("cloud %s missing [redacted] marker", label)
			}
		}
	})

	t.Run("pure_local_model", func(t *testing.T) {
		t.Parallel()
		streamed, savedReply, toolOut, spilled := runHarness(t, true)
		wantReply := "Example: " + exampleKey + " Vault: [redacted]"
		if streamed != wantReply || savedReply != wantReply {
			t.Fatalf("local reply mismatch: streamed=%q saved=%q want=%q", streamed, savedReply, wantReply)
		}
		for label, s := range map[string]string{"toolOut": toolOut, "spilled": spilled} {
			if strings.Contains(s, vaultSecret) {
				t.Fatalf("local %s leaked known vault secret", label)
			}
		}
		if !strings.Contains(spilled, pemMarker) || !strings.Contains(spilled, exampleKey) {
			t.Fatalf("pure local model should preserve non-vault PEM/token in spilled file")
		}
	})
}
