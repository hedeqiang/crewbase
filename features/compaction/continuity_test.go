package compaction_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestFallbackKeepsUserCorrectionWithinBudget(t *testing.T) {
	const correction = "保留离线导出功能"
	var msgs []llm.Message
	for i := range 120 {
		role, text := llm.RoleAssistant, strings.Repeat("检查当前的项目配置。", 6)
		if i == 60 {
			role, text = llm.RoleUser, strings.Repeat("这是项目背景。", 40)+correction
		}
		msgs = append(msgs, llm.TextMessage(role, text))
	}
	for _, n := range []int{128, 400, 1000} {
		out := compaction.Extractive(msgs, n)
		if !strings.Contains(out, correction) || llm.EstimateTokens(out) > n {
			t.Fatalf("budget %d: %q", n, out)
		}
	}
}

func TestEvidenceSurvivesTwoLossySummaries(t *testing.T) {
	e := newEnv(t, t.TempDir(), map[string]any{"keepRecentTokens": 30})
	a, _ := e.agents.Create(agent.Spec{Name: "Notes"})
	ss, _ := a.Session()
	gone := ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "禁止保留 obsolete", To: a.ID()})
	ss.MustAppend(session.TypeRewind, a.ID(), session.RewindData{From: gone.Seq})
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "更正，保留离线导出功能", To: a.ID(), AcceptanceCriteria: []string{"test:go test ./..."}, Deliverables: []string{"file:report.md"}})
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{Status: "blocked", Verification: &agentloop.Verification{Missing: []string{"file:report.md"}}})
	for range 2 {
		for range 3 {
			send(t, a, ss.ID(), strings.Repeat("ordinary context ", 10))
		}
		r, err := e.comp.CompactNow(context.Background(), a.ID(), ss.ID())
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"保留离线导出功能", "test:go test ./...", "file:report.md", "blocked"} {
			if !strings.Contains(r.Summary, s) {
				t.Fatalf("missing %q in %s", s, r.Summary)
			}
		}
		if strings.Contains(r.Summary, "obsolete") {
			t.Fatal("replayed a rewind")
		}
	}
}

func TestCorrectionSurvivesSpaceReservedForEvidence(t *testing.T) {
	const correction = "更正，必须保留离线导出功能"
	e := newEnv(t, t.TempDir(), map[string]any{"keepRecentTokens": 30, "summaryMaxTokens": 400})
	a, _ := e.agents.Create(agent.Spec{Name: "Notes"})
	ss, _ := a.Session()
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{
		Text: correction, To: a.ID(), AcceptanceCriteria: []string{"test:go test ./..."},
	})
	for range 3 {
		send(t, a, ss.ID(), strings.Repeat("ordinary context ", 10))
	}
	// The model did include the correction but reserving space for
	// structured checks will cut out the middle of that summary.
	e.mock.Script = func(req llm.Request) (llm.Response, error) {
		return text(strings.Repeat("甲", 190) + correction + strings.Repeat("乙", 190)), nil
	}
	result, err := e.comp.CompactNow(context.Background(), a.ID(), ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Summary, correction) || !strings.Contains(result.Summary, "test:go test") || llm.EstimateTokens(result.Summary) > 400 {
		t.Fatalf("loss or overflow: %s", result.Summary)
	}
}

func TestRestoredSkillIsScopedToCurrentTurnAndVersion(t *testing.T) {
	e := newEnv(t, t.TempDir(), nil, func(load func(kernel.Spec, map[string]any)) { load(skills.Plugin, nil) })
	a, _ := e.agents.Create(agent.Spec{Name: "Ada"})
	ss, _ := a.Session()
	dir := filepath.Join(a.Workspace(), "skills", "reports")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	body := "---\nname: reports\ndescription: analyze reports\n---\nReport marker 12.\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	call := tools.Call{Name: "skill_load", Agent: a.ID(), Session: ss, Args: []byte(`{"name":"reports"}`)}
	result := e.tools.Run(context.Background(), e.h.Root(), call).Result
	if result.IsError {
		t.Fatal(result.Content)
	}
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: a.ID(), Text: "report"})
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "a"})
	loaded := ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{Name: "skill_load", CallID: "reports", Content: result.Content})
	ss.MustAppend(session.TypeCompaction, a.ID(), session.CompactionData{Summary: "started report", UptoSeq: loaded.Seq})
	check := func(want bool) {
		msgs := ss.DeriveMessages(a.ID(), nil, session.DeriveOptions{})
		e.comp.RestoreSkills(a, ss, ss.View(), msgs, window)
		if strings.Contains(msgs[0].Text(), "Report marker") != want {
			t.Fatalf("restored=%t: %s", want, msgs[0].Text())
		}
		if strings.Contains(ss.DeriveMessages(a.ID(), nil, session.DeriveOptions{})[0].Text(), "Report marker") {
			t.Fatal("modified projection cache")
		}
	}
	check(true)
	if err := os.WriteFile(path, []byte(body+"changed"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{Status: "completed"})
	check(false)
}

func TestNoModelCallForNegligibleCut(t *testing.T) {
	e := newEnv(t, t.TempDir(), nil)
	a, _ := e.agents.Create(agent.Spec{Name: "Tiny"})
	ss, _ := a.Session()
	send(t, a, ss.ID(), "short")
	send(t, a, ss.ID(), "again")
	if err := e.comp.Compact(context.Background(), a, ss, llm.ModelRef{Provider: "tiny", Model: "default"}, "threshold"); err != nil {
		t.Fatal(err)
	}
	if e.sums.Load() != 0 || len(compactions(ss.Events())) != 0 {
		t.Fatal("needless model call")
	}
}

func TestCompactionMeterMatchesDeferredRequest(t *testing.T) {
	e := newEnv(t, t.TempDir(), map[string]any{"keepRecentTokens": 120}, func(load func(kernel.Spec, map[string]any)) {
		load(kernel.Spec{Name: "test-deferred", Inject: []string{tools.ServiceKey}, Apply: func(c *kernel.Context) error {
			reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
			for i := range 60 {
				reg.Register(c, &tools.Tool{Name: "bulky__tool_" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
					Description: strings.Repeat("a large connector tool ", 60), Load: tools.LoadDeferred, Group: "bulky", Execute: nop})
			}
			return nil
		}}, nil)
	})
	a, _ := e.agents.Create(agent.Spec{Name: "K"})
	ss, _ := a.Session()
	for i := 0; i < 4; i++ {
		send(t, a, ss.ID(), strings.Repeat("one two three ", 22))
	}
	b, err := e.comp.Usage(a.ID(), ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.comp.Compact(context.Background(), a, ss, llm.ModelRef{Provider: "tiny", Model: "default"}, "manual"); err != nil {
		t.Fatal(err)
	}
	after, err := e.comp.Usage(a.ID(), ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	var c session.CompactionData
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeCompaction {
			if err := ev.Decode(&c); err != nil {
				t.Fatal(err)
			}
		}
	}
	if c.Before != b.Estimated || c.After != after.Estimated || c.Before >= window {
		t.Fatalf("usage %d→%d, compaction %d→%d", b.Estimated, after.Estimated, c.Before, c.After)
	}
	t.Logf("meter=%d→%d compactionLog=%d→%d window=%d deferred=%d", b.Estimated, after.Estimated, c.Before, c.After, window, len(b.Deferred))
}
