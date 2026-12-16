package agentloop

import (
	"encoding/json"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestRecoverSSHTerminalRead(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	l := &loop{toolsReg: tools.NewRegistry(h)}
	for _, tc := range []struct {
		action, remote          string
		result, blocked, cached bool
	}{
		{"read", "ssh", false, false, false},
		{"read", "ssh", true, false, false},
		{"read", "", false, true, false},
		{"line", "ssh", false, true, false},
		{"line", "ssh", true, false, true},
		{"input", "ssh", false, true, false},
		{"close", "ssh", false, true, false},
		{"interrupt", "ssh", false, true, false},
		{"", "ssh", false, true, false},
	} {
		store, err := session.NewStore(nil, "")
		if err != nil {
			t.Fatal(err)
		}
		ss, err := store.Create(session.Meta{ID: "session", Kind: "agent"})
		if err != nil {
			t.Fatal(err)
		}
		a := new(agent.Agent)
		in := agent.Input{ID: "turn", Remote: tc.remote}
		call := llm.ToolCall{Name: "bash", ID: "poll", Args: json.RawMessage(`{"terminal":"` + tc.action + `","command":"","wait_ms":10000}`)}
		appendEvent := func(typ string, data any) {
			t.Helper()
			if _, err := ss.Append(typ, a.ID(), data); err != nil {
				t.Fatal(err)
			}
		}
		appendEvent(session.TypeTurnStart, TurnStart{Input: in.ID})
		appendEvent(session.TypeToolCall, session.ToolCallData{Call: call})
		if tc.result {
			appendEvent(session.TypeToolResult, llm.ToolResult{CallID: call.ID, Name: call.Name, Content: "old output"})
		}
		state := turnState{}
		err = state.recover(l, a, ss, in)
		if tc.remote != "" && tc.action == "read" && !tc.result {
			last, ok := ss.Last(session.TypeToolResult)
			var result llm.ToolResult
			if !ok || last.Decode(&result) != nil || result.CallID != call.ID || !result.IsError {
				t.Fatal("interrupted poll left without a result")
			}
		}
		if (err != nil) != tc.blocked || (len(state.successes) > 0) != tc.cached {
			t.Fatalf("case %+v: error=%v cached=%v", tc, err, state.successes)
		}
	}
}
