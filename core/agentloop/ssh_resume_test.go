package agentloop

import (
	"context"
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
		err = state.recover(t.Context(), l, a, ss, in)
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

func TestSSHRebootRecovery(t *testing.T) {
	store, err := session.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := store.Create(session.Meta{ID: "session", Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	a := new(agent.Agent)
	in := agent.Input{ID: "turn", Remote: "ssh"}
	log := func(typ string, data any) {
		t.Helper()
		if _, err := ss.Append(typ, a.ID(), data); err != nil {
			t.Fatal(err)
		}
	}
	tool := func(id, args string, failed bool) {
		log(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: id, Name: "bash", Args: json.RawMessage(args)}})
		log(session.TypeToolResult, llm.ToolResult{CallID: id, Name: "bash", IsError: failed})
	}
	log(session.TypeTurnStart, TurnStart{Input: in.ID})
	log(session.TypeStepStart, StepStart{SSHBoot: "a"})
	tool("old", `{"command":"job status"}`, false)
	tool("launch", `{"terminal":"line","command":" job start "}`, false)
	log(session.TypeStepStart, StepStart{SSHBoot: "a"})
	tool("wait", `{"terminal":"read","command":""}`, false)
	log(session.TypeStepStart, StepStart{SSHBoot: "b"})
	tool("failed", `{"command":"job status"}`, true)
	log(session.TypeTurnStart, TurnStart{Input: in.ID})
	var state turnState
	if err := state.recover(t.Context(), &loop{}, a, ss, in); err != nil {
		t.Fatal(err)
	}
	p := &state.ssh
	if len(state.successes) != 0 || !p.NeedsInspection || p.LastLine != "job start" || p.reboots != 1 || p.guidance() == "" {
		t.Fatalf("lost interrupted job or reused stale results: %+v", state)
	}
	p.record("bash", json.RawMessage(`{"command":"","terminal":"read"}`), true)
	if !p.NeedsInspection {
		t.Fatal("PTY poll accepted as progress check")
	}
	p.record("bash", json.RawMessage(`{"command":"job status"}`), true)
	if p.NeedsInspection || p.observeBoot("b") || p.observeBoot("") {
		t.Fatal("false reboot on reconnect")
	}
	p.record("bash", json.RawMessage(`{"command":"job resume","terminal":"line"}`), true)
	if !p.observeBoot("c") || !p.NeedsInspection || p.LastLine != "job resume" || p.reboots != 2 {
		t.Fatalf("second reboot blocked resume or skipped inspection: %+v", p)
	}
	p.record("read_file", json.RawMessage(`{"path":"ledger"}`), true)
	if p.NeedsInspection {
		t.Fatal("successful inspection ignored")
	}
}

type bootReporter string

func (b bootReporter) ResumeWorkspace(ctx context.Context, _, _, _ string) error { return ctx.Err() }
func (b bootReporter) BootMarker(_, _, _ string) string                          { return string(b) }

func TestSSHUnconfirmedLaunchRequiresVerifiedReboot(t *testing.T) {
	for _, boot := range []bootReporter{"", "same", "changed"} {
		h := kernel.NewHost(nil)
		t.Cleanup(h.Close)
		h.Root().MustProvide(tools.SSHKey, boot)
		l := &loop{c: h.Root()}
		p := sshProgress{}
		p.observeBoot("same")
		for _, action := range []string{"line", "input", "interrupt", ""} {
			c := llm.ToolCall{Name: "bash", Args: json.RawMessage(`{"command":"run","terminal":"` + action + `"}`)}
			if p.lostLaunch(t.Context(), l, "agent", "session", "remote", c) != (action == "line" && boot == "changed") {
				t.Fatalf("unexpected recovery policy for boot %q and action %q", boot, action)
			}
		}
	}
}
