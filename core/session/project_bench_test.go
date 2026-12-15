package session

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func assertDeriveEqual(t *testing.T, ss *Session, agent string, names map[string]string, opt DeriveOptions, step string) {
	t.Helper()
	got := ss.DeriveMessages(agent, names, opt)
	want := DeriveMessagesWith(ss.Events(), agent, names, opt)
	bg, _ := json.Marshal(got)
	bw, _ := json.Marshal(want)
	if string(bg) != string(bw) || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s (agent=%q appendOnly=%v):\ngot:  %s\nwant: %s", step, agent, opt.AppendOnly, bg, bw)
	}
}

func TestSessionDeriveMessagesEquivalence(t *testing.T) {
	for _, appendOnly := range []bool{false, true} {
		opt := DeriveOptions{AppendOnly: appendOnly}
		t.Run(fmt.Sprintf("appendOnly=%v", appendOnly), func(t *testing.T) {
			st, _ := NewStore(nil, "")
			ss, _ := st.Create(Meta{Kind: "channel", Agents: []string{"kai", "ada"}})
			names := map[string]string{"kai": "Kai", "ada": "Ada"}
			check := func(label string) {
				t.Helper()
				assertDeriveEqual(t, ss, "kai", names, opt, label)
				assertDeriveEqual(t, ss, "ada", names, opt, label)
			}

			check("empty")

			// Greeting turn (open, then closed)
			ss.MustAppend(TypeInject, "kai", InjectData{Source: greetingTag, Text: "introduce yourself"})
			ss.MustAppend(TypeTurnStart, "kai", map[string]any{"input": "g1", "tag": greetingTag})
			check("greeting-open")
			ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "Hi I am Kai")})
			check("greeting-replied")
			ss.MustAppend(TypeTurnEnd, "kai", map[string]any{"status": "completed"})
			check("greeting-ended")

			// User message with attachment + quote + use
			ss.MustAppend(TypeUserMessage, "", UserMessage{
				Text:        "check this report",
				From:        "Alice",
				To:          "kai",
				Also:        []string{"ada"},
				Reply:       &Quote{Seq: 1, Who: "Kai", Text: "Ready"},
				Use:         []Invoke{{Kind: InvokeSkill, Name: "review", Text: "be thorough"}},
				Attachments: []llm.Attachment{{Path: "uploads/r.png", Name: "r.png", Mime: "image/png", Size: 123}},
			})
			check("user-with-attachment")

			// Simulate Hydrator mutating returned Attachment in-place: cache must stay clean.
			m1 := ss.DeriveMessages("kai", names, opt)
			for i := range m1 {
				for j := range m1[i].Parts {
					if m1[i].Parts[j].Attachment != nil {
						m1[i].Parts[j].Attachment.Data = []byte("mutated-bytes")
						m1[i].Parts[j].Attachment.Text = "mutated-text"
					}
				}
			}
			check("after-hydrate-mutation")

			// Mid-step late message (relevant for AppendOnly)
			ss.MustAppend(TypeTurnStart, "kai", map[string]any{"input": "i1"})
			ss.MustAppend(TypeStepStart, "kai", map[string]any{"step": 1})
			check("step1-start")
			ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "also check tests", To: "kai"})
			check("mid-step-late-user")

			// Assistant tool call (checked before and after tool result arrives!)
			c1 := llm.ToolCall{ID: "c1", Name: "read_file", Args: json.RawMessage(`{"path":"a.go"}`)}
			c2 := llm.ToolCall{ID: "c2", Name: "screenshot", Args: json.RawMessage(`{}`)}
			ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
				Role: llm.RoleAssistant,
				Parts: []llm.Part{
					{Type: "thinking", Text: "secret"},
					{Type: "thinking", Text: "sig", Meta: map[string]string{"anthropic:sig": "abc"}},
					{Type: llm.PartCitation, Text: "cite"},
					{Type: "tool_call", ToolCall: &c1},
					{Type: "tool_call", ToolCall: &c2},
				},
			}})
			check("tool-calls-pending")
			ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{CallID: "c1", Name: "read_file", Content: "package a"})
			check("tool-result-1")
			ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{
				CallID: "c2", Name: "screenshot", Content: "captured",
				Attachments: []llm.Attachment{{Path: "gen/c2.png", Name: "c2.png", Mime: "image/png"}},
			})
			check("tool-result-2-img")

			// Two more image tool results to push past MaxToolImages
			for idx, id := range []string{"c3", "c4"} {
				name := "screenshot"
				if idx == 1 {
					name = llm.NativeComputer
				}
				tc := llm.ToolCall{ID: id, Name: name, Args: json.RawMessage(`{}`)}
				ss.MustAppend(TypeStepStart, "kai", map[string]any{"step": idx + 2})
				ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
					Role:  llm.RoleAssistant,
					Parts: []llm.Part{{Type: "tool_call", ToolCall: &tc}},
				}})
				ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{
					CallID: id, Name: name, Content: "shot " + id,
					Attachments: []llm.Attachment{{Path: "gen/" + id + ".png", Name: id + ".png", Mime: "image/png"}},
				})
				check("img-" + id)
			}

			// Mutate ToolResult.Attachments on returned slice (native computer hydrate)
			m2 := ss.DeriveMessages("kai", names, opt)
			for i := range m2 {
				for j := range m2[i].Parts {
					if tr := m2[i].Parts[j].ToolResult; tr != nil && len(tr.Attachments) > 0 {
						tr.Attachments[0].Data = []byte("mutated-native")
					}
				}
			}
			check("after-native-hydrate-mutation")

			// Prune latest image result
			ss.MustAppend(TypeToolPruned, "kai", PrunedData{CallID: "c4", Content: "pruned c4"})
			check("after-prune")

			// Other agent reply + inject
			ss.MustAppend(TypeAssistantMessage, "ada", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "Ada checked too")})
			ss.MustAppend(TypeInject, "kai", InjectData{Text: "system note"})
			check("other-agent-and-inject")

			// Editing the caller-owned map must invalidate cached names.
			names["ada"] = "Ada Lovelace"
			check("renamed-agent")

			// Compaction
			last := ss.LastSeq()
			ss.MustAppend(TypeCompaction, "kai", CompactionData{Summary: "earlier work summary", UptoSeq: last - 2})
			check("after-compaction")

			// Normal turn after compaction
			uAfter := ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "next task", To: "kai"})
			ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "done next")})
			ss.MustAppend(TypeTurnEnd, "kai", map[string]any{"status": "completed"})
			check("after-compaction-turn")

			// Cancelled unanswered request
			ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "write essay", To: "kai"})
			ss.MustAppend(TypeTurnStart, "kai", map[string]any{"input": "i-cancel"})
			check("before-cancel")
			ss.MustAppend(TypeTurnEnd, "kai", map[string]any{"status": "cancelled"})
			check("after-cancel")

			// Rewind
			ss.MustAppend(TypeRewind, "kai", RewindData{From: uAfter.Seq, Reason: RewindEdit})
			check("after-rewind")
			ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "edited task", To: "kai"})
			ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "edited reply")})
			check("after-rewind-continue")
		})
	}
}

func TestSessionDeriveMessagesRandomized(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for _, kind := range []string{"agent", "channel", "workflow"} {
		for _, appendOnly := range []bool{false, true} {
			opt := DeriveOptions{AppendOnly: appendOnly}
			st, _ := NewStore(nil, "")
			ss, _ := st.Create(Meta{Kind: kind, Agents: []string{"kai", "ada"}})
			names := map[string]string{"kai": "Kai", "ada": "Ada"}
			callSeq := 0
			var openCalls []string
			var lastCompUpto int64

			for step := 0; step < 120; step++ {
				op := rng.Intn(14)
				switch op {
				case 0, 1: // user message
					to := "kai"
					if rng.Intn(3) == 0 {
						to = "ada"
					}
					var atts []llm.Attachment
					if rng.Intn(4) == 0 {
						atts = []llm.Attachment{{Path: fmt.Sprintf("uploads/u%d.png", step), Mime: "image/png"}}
					}
					ss.MustAppend(TypeUserMessage, "", UserMessage{Text: fmt.Sprintf("u%d", step), To: to, Attachments: atts})
				case 2: // inject
					src := ""
					if rng.Intn(5) == 0 {
						src = greetingTag
					}
					ss.MustAppend(TypeInject, "kai", InjectData{Source: src, Text: fmt.Sprintf("inj%d", step)})
				case 3: // turn start
					tag := ""
					if rng.Intn(4) == 0 {
						tag = greetingTag
					}
					ss.MustAppend(TypeTurnStart, "kai", map[string]any{"input": fmt.Sprintf("in%d", step), "tag": tag})
				case 4: // step start
					ss.MustAppend(TypeStepStart, "kai", map[string]any{"step": step})
				case 5, 6: // assistant reply with optional tool call
					if rng.Intn(2) == 0 {
						callSeq++
						id := fmt.Sprintf("call-%d", callSeq)
						openCalls = append(openCalls, id)
						tc := llm.ToolCall{ID: id, Name: "read_file", Args: json.RawMessage(`{"p":"x"}`)}
						ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
							Role:  llm.RoleAssistant,
							Parts: []llm.Part{{Type: "tool_call", ToolCall: &tc}},
						}})
					} else {
						ag := "kai"
						if rng.Intn(3) == 0 {
							ag = "ada"
						}
						ss.MustAppend(TypeAssistantMessage, ag, AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, fmt.Sprintf("a%d", step))})
					}
				case 7, 8: // tool result
					if len(openCalls) > 0 {
						id := openCalls[0]
						openCalls = openCalls[1:]
						var atts []llm.Attachment
						if rng.Intn(3) == 0 {
							atts = []llm.Attachment{{Path: fmt.Sprintf("gen/%s.png", id), Mime: "image/png"}}
						}
						ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{CallID: id, Name: "read_file", Content: "ok " + id, Attachments: atts})
					}
				case 9: // turn end (completed or cancelled)
					status := "completed"
					if rng.Intn(3) == 0 {
						status = "cancelled"
					}
					ss.MustAppend(TypeTurnEnd, "kai", map[string]any{"status": status})
				case 10: // tool pruned
					if callSeq > 0 {
						id := fmt.Sprintf("call-%d", 1+rng.Intn(callSeq))
						ss.MustAppend(TypeToolPruned, "kai", PrunedData{CallID: id, Content: "pruned"})
					}
				case 11: // compaction
					if seq := ss.LastSeq(); seq > lastCompUpto+2 {
						upto := seq - 1
						lastCompUpto = upto
						ss.MustAppend(TypeCompaction, "kai", CompactionData{Summary: fmt.Sprintf("sum%d", step), UptoSeq: upto})
					}
				case 12: // rewind
					if seq := ss.LastSeq(); seq > lastCompUpto+2 {
						from := lastCompUpto + 1 + int64(rng.Intn(int(seq-lastCompUpto-1)))
						ss.MustAppend(TypeRewind, "kai", RewindData{From: from, Reason: RewindRegenerate})
					}
				case 13: // non-projected event
					ss.MustAppend(TypeStepEnd, "kai", map[string]any{"step": step})
				}

				if step%2 == 0 || op >= 9 {
					assertDeriveEqual(t, ss, "kai", names, opt, fmt.Sprintf("kind=%s step=%d op=%d", kind, step, op))
				}
			}
		}
	}
}

func TestSessionDeriveMessagesConcurrentRace(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "agent"})
	names := map[string]string{"kai": "Kai"}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			ss.MustAppend(TypeUserMessage, "", UserMessage{Text: fmt.Sprintf("msg %d", i), To: "kai"})
			tc := llm.ToolCall{ID: fmt.Sprintf("c%d", i), Name: "read", Args: json.RawMessage(`{}`)}
			ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
				Role:  llm.RoleAssistant,
				Parts: []llm.Part{{Type: "tool_call", ToolCall: &tc}},
			}})
			ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{CallID: tc.ID, Name: "read", Content: "res"})
		}
	}()
	for _, ao := range []bool{false, true} {
		opt := DeriveOptions{AppendOnly: ao}
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				msgs := ss.DeriveMessages("kai", names, opt)
				for _, m := range msgs {
					_ = m.Text()
				}
			}
		}()
	}
	wg.Wait()
	assertDeriveEqual(t, ss, "kai", names, DeriveOptions{AppendOnly: false}, "final-default")
	assertDeriveEqual(t, ss, "kai", names, DeriveOptions{AppendOnly: true}, "final-appendonly")
}

func makeBenchSession(b *testing.B, totalEvents int) *Session {
	b.Helper()
	st, err := NewStore(nil, "")
	if err != nil {
		b.Fatal(err)
	}
	ss, err := st.Create(Meta{Kind: "agent", Agents: []string{"kai"}})
	if err != nil {
		b.Fatal(err)
	}
	// Each cycle appends 5 events: user, step_start, assistant+tool_call, tool_result, step_end.
	cycles := totalEvents / 5
	for i := 0; i < cycles; i++ {
		ss.MustAppend(TypeUserMessage, "", UserMessage{Text: fmt.Sprintf("user prompt number %d with some realistic context text", i), To: "kai"})
		ss.MustAppend(TypeStepStart, "kai", map[string]any{"step": i + 1})
		tc := llm.ToolCall{ID: fmt.Sprintf("call_%d", i), Name: "read_file", Args: json.RawMessage(fmt.Sprintf(`{"path":"src/file_%d.go"}`, i))}
		ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
			Role: llm.RoleAssistant,
			Parts: []llm.Part{
				{Type: "text", Text: fmt.Sprintf("Checking file %d.", i)},
				{Type: "tool_call", ToolCall: &tc},
			},
		}})
		ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{CallID: tc.ID, Name: "read_file", Content: fmt.Sprintf("package p%d\n// file contents...", i)})
		ss.MustAppend(TypeStepEnd, "kai", map[string]any{"step": i + 1})
	}
	return ss
}

func BenchmarkDeriveMessagesWith_Full(b *testing.B) {
	ss := makeBenchSession(b, 400)
	names := map[string]string{"kai": "Kai"}
	opt := DeriveOptions{}
	events := ss.Events()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = DeriveMessagesWith(events, "kai", names, opt)
	}
}

func BenchmarkSessionDeriveMessages_Incremental(b *testing.B) {
	names := map[string]string{"kai": "Kai"}
	opt := DeriveOptions{}
	// Prime a 400-event session and measure steady-state incremental step
	// projection (3 new events per step: assistant tool_call, tool_result, step_end)
	// resetting periodically so session length stays ~400 events.
	const baseEvents = 400
	const resetEvery = 20
	ss := makeBenchSession(b, baseEvents)
	_ = ss.DeriveMessages("kai", names, opt)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i > 0 && i%resetEvery == 0 {
			b.StopTimer()
			ss = makeBenchSession(b, baseEvents)
			_ = ss.DeriveMessages("kai", names, opt)
			b.StartTimer()
		}
		b.StopTimer()
		tc := llm.ToolCall{ID: fmt.Sprintf("inc_%d", i), Name: "read_file", Args: json.RawMessage(`{"path":"main.go"}`)}
		ss.MustAppend(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{
			Role:  llm.RoleAssistant,
			Parts: []llm.Part{{Type: "tool_call", ToolCall: &tc}},
		}})
		ss.MustAppend(TypeToolResult, "kai", llm.ToolResult{CallID: tc.ID, Name: "read_file", Content: "package main"})
		ss.MustAppend(TypeStepEnd, "kai", map[string]any{"step": i + 1})
		b.StartTimer()

		_ = ss.DeriveMessages("kai", names, opt)
	}
}

// Adjacent messages share one model message. Growing that message should
// not require copying the entire prefix after each event.
func BenchmarkDeriveAdjacent(b *testing.B) {
	events := make([]Event, 512)
	for i := range events {
		events[i] = Event{Seq: int64(i + 1), Type: TypeUserMessage, Data: json.RawMessage(`{"to":"kai","text":"follow-up"}`)}
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := DeriveMessages(events, "kai", nil); len(got) != 1 || len(got[0].Parts) != len(events) {
			b.Fatal("unexpected projection")
		}
	}
}

func BenchmarkDeriveCached(b *testing.B) {
	ss := makeBenchSession(b, 4000)
	names := map[string]string{"kai": "Kai"}
	opt := DeriveOptions{AppendOnly: true}
	ss.DeriveMessages("kai", names, opt)
	b.ReportAllocs()
	for b.Loop() {
		ss.DeriveMessages("kai", names, opt)
	}
}

func TestSnapshotMergedAttachments(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "agent", Agents: []string{"kai"}})
	project := func() []llm.Message { return ss.DeriveMessages("kai", nil, DeriveOptions{}) }
	for range 3 {
		ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "first", To: "kai"})
	}
	before := project()
	ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "file", To: "kai", Attachments: []llm.Attachment{{Path: "file.png"}}})
	after := project()
	if len(before[0].Parts) != 3 || len(after[0].Parts) != 5 {
		t.Fatal("unexpected merged message")
	}
	before[0].Parts[0].Text = "stale snapshot"
	after[0].Parts[4].Attachment.Text = "hydrated"
	if got := project()[0].Parts; got[0].Text != "first" || got[4].Attachment.Text != "" {
		t.Fatal("snapshot mutation reached cache")
	}
}
