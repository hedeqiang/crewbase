package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestListLoadsEveryLogFromDisk(t *testing.T) {
	dir := t.TempDir()
	st, _ := NewStore(nil, dir)
	for i := 0; i < 40; i++ {
		ss, err := st.Create(Meta{ID: NewID("s"), Kind: "agent", Agents: []string{"a"}})
		if err != nil {
			t.Fatal(err)
		}
		ss.Append(TypeUserMessage, "", UserMessage{Text: "hi"})
		ss.UpdateMeta(func(m *Meta) { m.Title = "t-" + ss.ID() })
	}
	st.Close()
	st2, _ := NewStore(nil, dir)
	if _, err := st2.Get(st.List()[3].ID); err != nil { // one already open
		t.Fatal(err)
	}
	list := st2.List()
	if len(list) != 40 {
		t.Fatalf("%d sessions", len(list))
	}
	for _, m := range list {
		ss, err := st2.Get(m.ID)
		if err != nil || m.Title != "t-"+m.ID || len(ss.Events()) != 3 {
			t.Fatalf("%+v %v", m, err)
		}
	}
}

func TestPersistReloadAndTornLine(t *testing.T) {
	dir := t.TempDir()
	st, _ := NewStore(nil, dir)
	ss, err := st.Create(Meta{ID: "s1", Kind: "agent", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	ss.Append(TypeUserMessage, "", UserMessage{Text: "hi"})
	st.Close()

	// simulate a crash mid-write
	f, _ := os.OpenFile(filepath.Join(dir, "s1", "session.v1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"v":1,"seq":3,"ty`)
	f.Close()

	st2, _ := NewStore(nil, dir)
	ss2, err := st2.Get("s1")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ss2.Events()); n != 2 || ss2.Meta().Title != "t" {
		t.Fatalf("events=%d meta=%+v", n, ss2.Meta())
	}
	if len(st2.List()) != 1 {
		t.Fatal("list")
	}
}

func TestDeriveMessagesInterruptedAndCompaction(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "agent"})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "do it"})
	call := llm.ToolCall{ID: "c1", Name: "bash", Args: json.RawMessage(`{"cmd":"ls"}`)}
	call2 := llm.ToolCall{ID: "c2", Name: "bash", Args: json.RawMessage(`{"cmd":"pwd"}`)}
	ss.Append(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{Type: "text", Text: "running"}, {Type: "tool_call", ToolCall: &call}, {Type: "tool_call", ToolCall: &call2},
	}}})
	ss.Append(TypeToolCall, "kai", ToolCallData{Call: call})
	ss.Append(TypeToolResult, "kai", llm.ToolResult{CallID: "c1", Content: "a.txt"})
	ss.Append(TypeToolCall, "kai", ToolCallData{Call: call2}) // crashed before result

	msgs := DeriveMessages(ss.Events(), "kai", nil)
	if len(msgs) != 4 {
		t.Fatalf("want user, assistant, 2 tool results; got %d: %+v", len(msgs), msgs)
	}
	if msgs[2].Parts[0].ToolResult.Content != "a.txt" || msgs[3].Parts[0].ToolResult.Content != InterruptedResult {
		t.Fatalf("results: %+v %+v", msgs[2], msgs[3])
	}
	if p := PendingCalls(ss.Events(), "kai"); len(p) != 1 || p[0].ID != "c2" {
		t.Fatal(p)
	}

	// another agent's reply is attributed
	ss.Append(TypeAssistantMessage, "nova", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "done")})
	msgs = DeriveMessages(ss.Events(), "kai", map[string]string{"nova": "Nova"})
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleUser || last.Text() != "[Nova]: done" {
		t.Fatalf("%+v", last)
	}

	// compaction replaces everything up to seq
	last := ss.Events()[len(ss.Events())-1]
	ss.Append(TypeCompaction, "kai", CompactionData{Summary: "earlier stuff", UptoSeq: last.Seq})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "next"})
	msgs = DeriveMessages(ss.Events(), "kai", nil)
	if len(msgs) != 1 || msgs[0].Parts[0].Text == "" || msgs[0].Parts[1].Text != "\n\nnext" {
		t.Fatalf("%+v", msgs)
	}
}

func TestFork(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "agent", Agents: []string{"kai"}})
	e := ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "one"})
	ss.MustAppend(TypeUserMessage, "", UserMessage{Text: "two"})
	f, err := st.Fork(ss, e.Seq, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	msgs := DeriveMessages(f.Events(), "kai", nil)
	if len(msgs) != 1 || msgs[0].Text() != "one" || f.Meta().Parent != ss.ID() {
		t.Fatalf("%+v", msgs)
	}
}

func TestIsolatedSessionKinds(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "workflow", Agents: []string{"a", "b"}})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "task for a", To: "a"})
	ss.Append(TypeAssistantMessage, "a", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "a's answer")})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "task for b", To: "b"})
	msgs := DeriveMessages(ss.Events(), "b", nil)
	if len(msgs) != 1 || msgs[0].Text() != "task for b" {
		t.Fatalf("%+v", msgs)
	}
	ch, _ := st.Create(Meta{Kind: "channel", Agents: []string{"a", "b"}})
	ch.Append(TypeUserMessage, "", UserMessage{Text: "task for a", To: "a"})
	ch.Append(TypeAssistantMessage, "a", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "a's answer")})
	if msgs := DeriveMessages(ch.Events(), "b", map[string]string{"a": "A"}); len(msgs) != 1 || !strings.Contains(msgs[0].Text(), "[A]: a's answer") {
		t.Fatalf("channels share context: %+v", msgs)
	}
}

func TestDeriveMessagesThinkingMeta(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "agent"})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "q"})
	ss.Append(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{Type: "thinking", Text: "plain"},
		{Type: "thinking", Text: "signed", Meta: map[string]string{"anthropic:signature": "S"}},
		{Type: "text", Text: "a"},
	}}})
	ss.Append(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "thinking", Text: "only plain"}}}})
	msgs := DeriveMessages(ss.Events(), "kai", nil)
	if len(msgs) != 2 {
		t.Fatalf("thinking-only message without meta should vanish: %+v", msgs)
	}
	p := msgs[1].Parts
	if len(p) != 2 || p[0].Text != "signed" || p[0].Meta["anthropic:signature"] != "S" || p[1].Text != "a" {
		t.Fatalf("parts = %+v", p)
	}
}

func TestListUsesSidecarWithoutLoadingEvents(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		ss, err := st.Create(Meta{Kind: "agent", Title: "sess"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ss.Append(TypeUserMessage, "", UserMessage{Text: "hello"}); err != nil {
			t.Fatal(err)
		}
		if ss.LastSeq() != 2 {
			t.Fatalf("LastSeq = %d, want 2", ss.LastSeq())
		}
	}
	st.Close()

	st2, err := NewStore(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	list := st2.List()
	if len(list) != 10 {
		t.Fatalf("List len = %d, want 10", len(list))
	}
	st2.mu.Lock()
	loaded := len(st2.sessions)
	st2.mu.Unlock()
	if loaded != 0 {
		t.Fatalf("List loaded %d full sessions into RAM, want 0", loaded)
	}
}

func TestStatePathTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ss, err := st.Create(Meta{ID: "s1", Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "../escape", "a/b", `a\b`} {
		if err := ss.WriteState(bad, []byte("x")); err == nil {
			t.Errorf("WriteState(%q) succeeded, want error", bad)
		}
		if _, err := ss.ReadState(bad); err == nil {
			t.Errorf("ReadState(%q) succeeded, want error", bad)
		}
	}
	if err := ss.WriteState("ok.json", []byte(`{"v":1}`)); err != nil {
		t.Fatalf("WriteState valid failed: %v", err)
	}
	got, err := ss.ReadState("ok.json")
	if err != nil || string(got) != `{"v":1}` {
		t.Fatalf("ReadState valid = %q %v", got, err)
	}
}

func TestStoppedRequestsIncludesAlso(t *testing.T) {
	st, _ := NewStore(nil, "")
	ss, _ := st.Create(Meta{Kind: "channel", Agents: []string{"kai", "ada"}})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "both do it", To: "kai", Also: []string{"ada"}})
	ss.Append(TypeAssistantMessage, "kai", AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "kai done")})
	ss.Append(TypeTurnEnd, "kai", map[string]any{"status": "completed"})
	ss.Append(TypeTurnEnd, "ada", map[string]any{"status": "cancelled"})

	adaMsgs := DeriveMessages(ss.Events(), "ada", nil)
	if len(adaMsgs) == 0 || !strings.Contains(adaMsgs[0].Text(), StoppedNote) {
		t.Fatalf("expected StoppedNote for ada (Also), got %+v", adaMsgs)
	}
	kaiMsgs := DeriveMessages(ss.Events(), "kai", nil)
	if len(kaiMsgs) == 0 || strings.Contains(kaiMsgs[0].Text(), StoppedNote) {
		t.Fatalf("kai answered so should not see StoppedNote, got %+v", kaiMsgs)
	}
}
