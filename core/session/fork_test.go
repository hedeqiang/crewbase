package session

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestStoreForkAtSeq(t *testing.T) {
	st, err := NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	src, err := st.Create(Meta{Kind: "agent", Agents: []string{"nova"}, Title: "Main Thread"})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := src.Append(TypeUserMessage, "", UserMessage{Text: "First question", To: "nova"})
	if err != nil {
		t.Fatal(err)
	}
	a1, err := src.Append(TypeAssistantMessage, "nova", AssistantMessage{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "text", Text: "First answer"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = src.Append(TypeUserMessage, "", UserMessage{Text: "Second question", To: "nova"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = src.Append(TypeAssistantMessage, "nova", AssistantMessage{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "text", Text: "Second answer"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Fork right after first answer (a1.Seq)
	forked, err := st.Fork(src, a1.Seq, Meta{Title: "Explore alternative"})
	if err != nil {
		t.Fatal(err)
	}
	fm := forked.Meta()
	if fm.Parent != src.ID() || fm.ParentSeq != a1.Seq || fm.Title != "Explore alternative" {
		t.Fatalf("unexpected forked meta: %+v", fm)
	}
	if len(fm.Agents) != 1 || fm.Agents[0] != "nova" {
		t.Fatalf("expected agent nova copied, got %+v", fm.Agents)
	}

	// Verify forked history only includes turn 1
	msgs := forked.DeriveMessages("nova", nil, DeriveOptions{})
	if len(msgs) != 2 {
		t.Fatalf("expected 2 projected messages in fork (turn 1), got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Text() != "First question" || msgs[1].Text() != "First answer" {
		t.Fatalf("unexpected forked messages: %q / %q", msgs[0].Text(), msgs[1].Text())
	}

	// Mutating fork does not touch source
	if _, err := forked.Append(TypeUserMessage, "", UserMessage{Text: "Branch follow-up", To: "nova"}); err != nil {
		t.Fatal(err)
	}
	srcMsgs := src.DeriveMessages("nova", nil, DeriveOptions{})
	if len(srcMsgs) != 4 {
		t.Fatalf("expected source session untouched with 4 messages, got %d", len(srcMsgs))
	}
	forkMsgs := forked.DeriveMessages("nova", nil, DeriveOptions{})
	if len(forkMsgs) != 3 || forkMsgs[2].Text() != "Branch follow-up" {
		t.Fatalf("expected 3 messages in fork after new user msg, got %d", len(forkMsgs))
	}

	// Forking at u1 keeps only the first user message
	fork2, err := st.Fork(src, u1.Seq, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if got := fork2.DeriveMessages("nova", nil, DeriveOptions{}); len(got) != 1 || got[0].Text() != "First question" {
		t.Fatalf("expected 1 message when forking at u1, got %+v", got)
	}

	// Main session cannot be deleted via DeleteFork
	if err := st.DeleteFork(src.ID()); err == nil {
		t.Fatal("expected error deleting main non-forked session")
	}

	// Create a nested child fork under forked, then delete forked -> child reparents to src
	nested, err := st.Fork(forked, 0, Meta{Title: "Nested"})
	if err != nil {
		t.Fatal(err)
	}
	execution, err := st.Fork(forked, 0, Meta{Kind: "subagent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteFork(execution.ID()); err == nil {
		t.Fatal("deleted a delegated execution through the branch API")
	}
	if err := st.DeleteFork(forked.ID()); err != nil {
		t.Fatalf("DeleteFork failed: %v", err)
	}
	if !forked.Meta().Deleted {
		t.Fatal("expected forked session marked deleted")
	}
	if execution.Meta().Parent != forked.ID() || execution.Meta().Deleted {
		t.Fatal("changed the original lineage of a delegated execution")
	}
	if nested.Meta().Parent != src.ID() {
		t.Fatalf("expected nested child reparented to %s, got %s", src.ID(), nested.Meta().Parent)
	}
}

// A fork renumbers events; a message or turn in a channel topic still
// points at its topic's root.
func TestForkKeepsTopics(t *testing.T) {
	st, err := NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src, err := st.Create(Meta{Kind: "channel", Agents: []string{"nova"}})
	if err != nil {
		t.Fatal(err)
	}
	src.Append(TypeNotice, "", map[string]string{"text": "padding"})
	root, _ := src.Append(TypeUserMessage, "", UserMessage{Text: "@nova look", To: "nova", Topic: true})
	src.Append(TypeTurnStart, "nova", map[string]any{"input": "in1", "thread": root.Seq})
	in, _ := src.Append(TypeUserMessage, "", UserMessage{Text: "more", To: "nova", Thread: root.Seq})
	forked, err := st.Fork(src, in.Seq, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	var newRoot int64
	for _, e := range forked.Events() {
		switch e.Type {
		case TypeUserMessage:
			var m UserMessage
			e.Decode(&m)
			if m.Topic {
				newRoot = e.Seq
			} else if m.Thread != newRoot || newRoot == 0 {
				t.Fatalf("message thread %d, root %d", m.Thread, newRoot)
			}
		case TypeTurnStart:
			var x struct {
				Thread int64 `json:"thread"`
			}
			e.Decode(&x)
			if x.Thread != newRoot || newRoot == 0 {
				t.Fatalf("turn thread %d, root %d", x.Thread, newRoot)
			}
		}
	}
	if msgs := forked.DeriveMessages("nova", nil, DeriveOptions{}); !strings.Contains(fmt.Sprint(msgs), fmt.Sprintf("[in topic #%d]", newRoot)) {
		t.Fatalf("model should see the topic: %v", msgs)
	}
}
