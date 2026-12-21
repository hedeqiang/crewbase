package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func receiptsFixture(t *testing.T) (*kernel.Context, *Service) {
	t.Helper()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, s := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, llm.Plugin, mock.Plugin, agent.Plugin, Plugin} {
		cfg := map[string]any{}
		switch s.Name {
		case agent.Plugin.Name:
			cfg["root"] = root
		case session.Plugin.Name:
			cfg["dir"] = filepath.Join(root, "sessions")
		case Plugin.Name:
			cfg["reference"] = map[string]float64{"input": 1e6, "output": 1e6}
		}
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	return h.Root(), kernel.Use[*Service](h.Root(), ServiceKey)
}

func TestBillOriginalAttemptsAndKeepPartialMessages(t *testing.T) {
	ctx, u := receiptsFixture(t)
	a, err := u.agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "mock", Model: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	model := llm.ModelRef{Provider: "tester", Model: "unit"}
	reply := session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "original"), Model: model, Usage: llm.Usage{InputTokens: 100}}
	ss.MustAppend(session.TypeAssistantMessage, a.ID(), reply)
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{Status: "completed"})
	fork, err := u.sessions.Fork(ss, 0, session.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	reply.Usage.InputTokens = 50
	fork.MustAppend(session.TypeAssistantMessage, a.ID(), reply)
	nested, err := u.sessions.Fork(fork, 0, session.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	copied, _ := nested.Last(session.TypeAssistantMessage)
	if _, _, ok := agentloop.ModelUsage(copied, map[string]bool{}); ok || !copied.Copied {
		t.Fatal("copied reply billed in child turn")
	}
	nested.MustAppend(session.TypeAssistantMessage, a.ID(), map[string]any{"arena": "picked", "model": model, "usage": reply.Usage})
	now := time.Now().UTC()
	call := llm.ExtraCall{ID: "cancelled", Agent: a.ID(), Time: now, Model: model, Kind: "api", Purpose: "attempt", Status: "cancelled", Usage: llm.Usage{InputTokens: 20}}
	llm.ExtraCallEnded.Emit(ctx, call)
	partial := nested.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "partial"), Model: model, Stop: "cancelled"})
	if _, _, ok := agentloop.ModelUsage(partial, map[string]bool{}); ok {
		t.Fatal("partial display reply billed as another model attempt")
	}
	tr := &tracker{u: u, sessions: u.sessions, now: time.Now, cursor: map[string]int64{}, stats: map[string]*agentStats{}, prices: map[string]*llm.Pricing{}}
	extraRecorded.Listen(ctx, tr.addExtra)
	tr.catchUpAll(t.Context())
	tr.u.extras(time.Time{}, tr.addExtra)
	// Simulate a live receipt overlapping the initial pass and another
	// provider that is no longer registered at reporting time.
	llm.ExtraCallEnded.Emit(ctx, call)
	call.ID, call.Purpose, call.Status = "suggest", "suggest", "ok"
	call.Usage.InputTokens = 5
	llm.ExtraCallEnded.Emit(ctx, call)
	call.ID, call.Purpose, call.Kind = "summary", "compaction", "local"
	call.Model.Provider, call.Usage.InputTokens = "offline", 25
	llm.ExtraCallEnded.Emit(ctx, call)
	st := u.Compute()
	var calls int
	for _, p := range st.ByPurpose {
		calls += p.Calls
		if p.Unknown != 0 {
			t.Fatalf("spurious unknown call: %+v", p)
		}
	}
	if calls != 5 || st.Messages != 3 || st.Tokens != 200 || len(st.ByAgent) != 1 || st.ByAgent[0].Messages != 3 || st.SpentUSD != 175 || st.SavedUSD != 25 {
		t.Fatalf("bad aggregate: %+v", st)
	}
	for range 2 {
		p := tr.Profile(a.ID())
		if p.Turns != 1 || p.Tokens != st.Tokens || p.SpentUSD != st.SpentUSD || p.SavedUSD != st.SavedUSD || len(p.Models) != 2 || p.Models[0].Messages != 3 || p.Models[1].Messages != 0 {
			t.Fatalf("profile differs from aggregate: %+v", p)
		}
		tr.u.extras(time.Time{}, tr.addExtra)
	}
}

func TestAuxiliaryLogResumesAfterMalformedLines(t *testing.T) {
	_, svc := receiptsFixture(t)
	call := llm.ExtraCall{Time: time.Now().UTC(), ID: "previous", Purpose: "suggest", Agent: "kai", Usage: llm.Usage{InputTokens: 10}, Kind: "api"}
	file := filepath.Join(svc.agents.Root(), "usage", call.Time.Format("2006-01")+".jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal(call)
	log := strings.Repeat("x", 2<<20) + "\n" + string(old) + "\n" + strings.Repeat("x", 80<<10) + "\n" + `{"id":"trunc`
	if err := os.WriteFile(file, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	call.ID = "after-crash"
	if err := svc.record(call); err != nil {
		t.Fatal(err)
	}
	// A complete JSON object that only lost its newline survives too.
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	call.ID = "without-newline"
	data, _ := json.Marshal(call)
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	f.Close()
	call.ID = "last"
	if err := svc.record(call); err != nil {
		t.Fatal(err)
	}
	stats := svc.Compute()
	if stats.Tokens != 40 || len(stats.ByPurpose) != 1 || stats.ByPurpose[0].Calls != 4 {
		t.Fatalf("lost intact receipts after corrupted data: %+v", stats)
	}
}
