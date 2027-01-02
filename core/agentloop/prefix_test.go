package agentloop_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// prefixKeeper is a mock that wants append-only history.
type prefixKeeper struct{ *mock.Adapter }

func (prefixKeeper) KeepsPrefix(string) bool { return true }

// A provider that keeps the prefix gets the system prompt's parts and a
// store kept with the session; others get neither.
func TestPrefixKeeperGetsStoreAndParts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	m := mock.New("keeper", 200000)
	if err := e.llms.Register(e.h.Root(), prefixKeeper{m}); err != nil {
		t.Fatal(err)
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Keeper", Models: []llm.ModelRef{{Provider: "keeper", Model: "default"}}})
	ss, _ := a.Session()
	send(t, a, "hello")
	agentloop.WaitIdle(a, 5*time.Second)
	reqs := m.Requests()
	if len(reqs) == 0 {
		t.Fatal("no request")
	}
	req := reqs[0]
	if req.Store == nil || len(req.SystemParts) == 0 {
		t.Fatalf("store %v parts %v", req.Store, req.SystemParts)
	}
	var joined string
	for i, p := range req.SystemParts {
		if i > 0 {
			joined += "\n\n"
		}
		joined += p.Text
	}
	if joined != req.System || req.SystemParts[0].Name != "base" {
		t.Fatalf("parts %+v do not make the system prompt", req.SystemParts)
	}
	if err := req.Store.Save("k", []byte(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}
	if b, ok := req.Store.Load("k"); !ok || string(b) != `{"x":1}` {
		t.Fatalf("load %s %v", b, ok)
	}
	if _, err := os.Stat(filepath.Join(ss.Dir(), "llm-state.json")); err != nil {
		t.Fatalf("not kept with the session: %v", err)
	}

	// the default mock: gets SystemParts for prompt-cache splitting, but no Store
	b, _ := e.agents.Create(agent.Spec{Name: "Plain", Models: []llm.ModelRef{{Provider: "codex", Model: "default"}}})
	send(t, b, "hello")
	agentloop.WaitIdle(b, 5*time.Second)
	cm, _ := e.llms.Get("codex")
	rs := cm.(*mock.Adapter).Requests()
	if r := rs[len(rs)-1]; r.Store != nil || len(r.SystemParts) == 0 {
		t.Fatalf("plain provider: store=%v parts=%d", r.Store, len(r.SystemParts))
	}
}

func TestPrefixKeeperReusablePrefixAndPromptCacheKey(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	stateless := mock.New("anthropic-like", 200000)
	stateful := mock.New("openai-like", 200000)
	stateful.Script = func(req llm.Request) (llm.Response, error) {
		if req.Store != nil {
			_ = req.Store.Save("openai:base", []byte(`{"id":"b1"}`))
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: "end"}, nil
	}
	if err := e.llms.Register(e.h.Root(), prefixKeeper{stateless}); err != nil {
		t.Fatal(err)
	}
	if err := e.llms.Register(e.h.Root(), prefixKeeper{stateful}); err != nil {
		t.Fatal(err)
	}
	sent := kernel.Use[agentloop.SentRequests](e.h.Root(), agentloop.SentRequestsKey)

	// Anthropic-style PrefixKeeper does not write req.Store -> ReusablePrefix stays true.
	a, _ := e.agents.Create(agent.Spec{Name: "Claude", Models: []llm.ModelRef{{Provider: "anthropic-like", Model: "default"}}})
	ss, _ := a.Session()
	send(t, a, "hello")
	agentloop.WaitIdle(a, 5*time.Second)
	reqs := stateless.Requests()
	if len(reqs) != 1 || reqs[0].PromptCacheKey != llm.PromptCacheKey(a.ID(), ss.ID()) {
		t.Fatalf("unexpected PromptCacheKey: %q vs want %q", reqs[0].PromptCacheKey, llm.PromptCacheKey(a.ID(), ss.ID()))
	}
	rec, _, ok := sent.LastSent(a.ID(), ss.ID())
	if !ok || !rec.ReusablePrefix {
		t.Fatalf("stateless PrefixKeeper should keep ReusablePrefix=true, got ok=%v rec=%+v", ok, rec)
	}

	// OpenAI-style PrefixKeeper writes req.Store -> ReusablePrefix flips false.
	b, _ := e.agents.Create(agent.Spec{Name: "GPT", Models: []llm.ModelRef{{Provider: "openai-like", Model: "default"}}})
	bs, _ := b.Session()
	send(t, b, "hello")
	agentloop.WaitIdle(b, 5*time.Second)
	recB, _, ok := sent.LastSent(b.ID(), bs.ID())
	if !ok || recB.ReusablePrefix {
		t.Fatalf("store-bound PrefixKeeper should have ReusablePrefix=false, got ok=%v rec=%+v", ok, recB)
	}
}

func TestRequestRemindersInjectedWithoutPollutingSystemOrLog(t *testing.T) {
	t.Parallel()
	e := newEnv(t, t.TempDir())
	agentloop.Request.Use(e.h.Root(), func(ctx context.Context, args agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
		args.Request.Reminders = append(args.Request.Reminders, "Taskboard: 1 open task")
		return next(ctx, args)
	})
	ad, _ := e.llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	m.Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "all clear"), StopReason: "end"}, nil
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Reminded"})
	ss, _ := a.Session()
	send(t, a, "status?")
	agentloop.WaitIdle(a, 5*time.Second)

	reqs := m.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	req := reqs[0]
	if strings.Contains(req.System, "Taskboard") || strings.Contains(req.System, "system-reminder") {
		t.Fatalf("reminder polluted req.System: %s", req.System)
	}
	if got := llm.FormatReminders(req.Reminders); !strings.Contains(got, "<system-reminder>\nTaskboard: 1 open task\n</system-reminder>") {
		t.Fatalf("req.Reminders missing reminder for adapter: %+v", req.Reminders)
	}
	lastMsg := req.Messages[len(req.Messages)-1]
	if strings.Contains(lastMsg.Text(), "system-reminder") || strings.Contains(lastMsg.Text(), "Taskboard") {
		t.Fatalf("req.Messages should remain pure before adapter serialization: %+v", lastMsg)
	}
	// Persisted session log must NOT contain the transient reminder.
	for _, ev := range ss.Events() {
		if strings.Contains(string(ev.Data), "Taskboard: 1 open task") || strings.Contains(string(ev.Data), "system-reminder") {
			t.Fatalf("reminder leaked into persisted session event %s: %s", ev.Type, string(ev.Data))
		}
	}
	// Recorded snapshot keeps ReusablePrefix=true since req.System was untouched.
	sent := kernel.Use[agentloop.SentRequests](e.h.Root(), agentloop.SentRequestsKey)
	rec, _, ok := sent.LastSent(a.ID(), ss.ID())
	if !ok || !rec.ReusablePrefix {
		t.Fatalf("reminder broke ReusablePrefix: ok=%v rec=%+v", ok, rec)
	}
	if len(rec.Messages) > 0 && strings.Contains(rec.Messages[len(rec.Messages)-1].Text(), "system-reminder") {
		t.Fatalf("reminder leaked into sent snapshot: %+v", rec.Messages)
	}
	_ = session.TypeUserMessage
}
