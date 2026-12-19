package agentloop_test

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// A decided approval resumes in the channel topic its call was made in,
// even when another agent's turn came in between.
func TestCallThread(t *testing.T) {
	st, err := session.NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := st.Create(session.Meta{Kind: "channel", Agents: []string{"a", "b"}})
	ss.Append(session.TypeTurnStart, "a", agentloop.TurnStart{Input: "i1", Thread: 7})
	ss.Append(session.TypeTurnStart, "b", agentloop.TurnStart{Input: "i2"})
	ss.Append(session.TypeToolCall, "a", session.ToolCallData{Call: llm.ToolCall{ID: "c1", Name: "bash"}})
	ss.Append(session.TypeToolCall, "b", session.ToolCallData{Call: llm.ToolCall{ID: "c2", Name: "bash"}})
	ss.Append(session.TypeTurnStart, "a", agentloop.TurnStart{Input: "i3"})
	if got := agentloop.CallThread(ss, "a", "c1"); got != 7 {
		t.Fatalf("a's call: %d", got)
	}
	if got := agentloop.CallThread(ss, "b", "c2"); got != 0 {
		t.Fatalf("b's call: %d", got)
	}
	if got := agentloop.CallThread(ss, "a", "missing"); got != 0 {
		t.Fatalf("unknown call: %d", got)
	}
}
