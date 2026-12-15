package compaction_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/kernel"
)

func addHistory(ss *session.Session, id string, turns int) {
	for i := range turns {
		cid := fmt.Sprint(i)
		ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: id, Text: "read file " + cid})
		call := llm.ToolCall{ID: cid, Name: "read", Args: json.RawMessage(`{"path":"file.txt"}`)}
		ss.MustAppend(session.TypeAssistantMessage, id, session.AssistantMessage{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: &call}}}})
		ss.MustAppend(session.TypeToolResult, id, llm.ToolResult{CallID: cid, Name: "read", Content: strings.Repeat("file content 文本\n", 90)})
		ss.MustAppend(session.TypeAssistantMessage, id, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "Done"), Model: llm.ModelRef{Provider: "tiny", Model: "default"}, Usage: llm.Usage{InputTokens: 1000 + i*400}})
		if i%3 == 0 {
			ss.MustAppend(session.TypeToolPruned, id, session.PrunedData{CallID: cid, Content: "excerpt"})
		}
	}
}

func BenchmarkContextHistory(b *testing.B) {
	store, _ := session.NewStore(nil, "")
	ss, _ := store.Create(session.Meta{Kind: "agent", Agents: []string{"a"}})
	addHistory(ss, "a", 300)
	events := ss.View()
	msgs := session.DeriveMessages(events, "a", nil)
	for _, tc := range []struct {
		name string
		run  func()
	}{
		{"cuts", func() { compaction.Cuts(events, "a", 0) }},
		{"summary", func() { compaction.Extractive(msgs, 4000) }},
		{"noExcerpts", func() { compaction.Prune(msgs, 4096, "id", events) }},
		{"withExcerpts", func() { compaction.Prune(msgs, 500, "id", events) }},
		{"estimate", func() { llm.EstimateRequest(llm.Request{Messages: msgs}) }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tc.run()
			}
		})
	}
}

func BenchmarkContextUsage(b *testing.B) {
	e := newEnv(b, b.TempDir(), nil)
	a, err := e.agents.Create(agent.Spec{Name: "K"})
	if err != nil {
		b.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		b.Fatal(err)
	}
	addHistory(ss, a.ID(), 125)
	planner := kernel.Use[agentloop.ToolPlanner](e.h.Root(), agentloop.ToolPlannerKey)
	for i := range 180 {
		e.tools.Register(e.h.Root(), &tools.Tool{Name: fmt.Sprintf("test_tool_%d", i), Description: "Read content", Params: tools.Schema(map[string]any{}), Execute: nop})
	}
	b.Run("plan", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			planner.PlannedTools(a, ss, e.mock, "default", window)
		}
	})
	b.Run("usage", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := e.comp.Usage(a.ID(), ss.ID()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
