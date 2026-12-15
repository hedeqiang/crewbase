package agentloop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

func TestVerificationRequiresObservedEffects(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	in := agent.Input{AcceptanceCriteria: []string{"test:go test ./...", "tool:send_message"}, Deliverables: []string{"file:report", "json:total"}}
	var events []session.Event
	add := func(typ string, d any) {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, session.Event{Seq: int64(len(events) + 1), Type: typ, Data: b})
	}
	tool := func(id, name, args string, failed bool) {
		add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: id, Name: name, Args: json.RawMessage(args)}})
		add(session.TypeToolResult, llm.ToolResult{CallID: id, Name: name, IsError: failed})
	}
	tool("1", "bash", `{"command":"go test ./...","background":true}`, false)
	tool("2", "send_message", `{}`, true)
	v := checkEvidence(in, "all tests passed; report saved; message sent", events, root)
	if v.Passed || len(v.Missing) != 4 {
		t.Fatalf("accepted claim or background job %+v", v)
	}
	tool("3", "bash", `{"command":"go test ./..."}`, false)
	tool("4", "send_message", `{}`, false)
	tool("5", "write_file", `{"path":"report"}`, false)
	v = checkEvidence(in, `{"total":42}`, events, root)
	if !v.Passed || v.Retryable || len(v.Evidence) != 4 {
		t.Fatal(v)
	}
	if err := os.Remove(filepath.Join(root, "report")); err != nil {
		t.Fatal(err)
	}
	if checkEvidence(in, `{"total":42}`, events, root).Passed {
		t.Fatal("accepted deleted artifact")
	}
}

func TestPlanningAndProgress(t *testing.T) {
	if workingPlan(agent.Input{Text: "hello"}) != nil {
		t.Fatal("planned small talk")
	}
	if len(workingPlan(agent.Input{Text: "1. inspect\n2. change\n3. test"})) < 3 {
		t.Fatal("missing plan")
	}
	var w stuckWatch
	for i := 1; i <= 20; i++ {
		w.see("poll", nil, tools.Text(strings.Repeat("x", i)))
		if w.verdict().action != stuckNone {
			t.Fatal("stopped despite progress")
		}
	}
	for i := range 5 {
		w.see("read", json.RawMessage([]string{`{"a":1,"b":2}`, `{ "b":2, "a":1 }`}[i%2]), tools.Text("same"))
		v := w.verdict()
		if i == 2 && v.action != stuckNudge || i == 4 && v.action != stuckStop {
			t.Fatalf("%d %+v", i, v)
		}
	}
	var b retryBudget
	for i := range 2 {
		if !b.take(5 * time.Second) {
			t.Fatalf("budget refused wait %d", i+1)
		}
	}
	if b.take(time.Nanosecond) {
		t.Fatal("wait budget")
	}
	for range 4 {
		if !b.take(0) {
			t.Fatal("early budget")
		}
	}
	if b.take(0) {
		t.Fatal("unbounded failover")
	}
}

func TestCalibrateAndStripAttachments(t *testing.T) {
	events := []session.Event{
		{Agent: "a", Type: session.TypeStepStart, Data: json.RawMessage(`{"contextTokens":2000}`)},
		{Agent: "a", Type: session.TypeAssistantMessage, Data: json.RawMessage(`{"usage":{"input":8000}}`)},
	}
	if got := CompactRatio(events, "a", llm.ModelRef{}, .8); got < .5999 || got > .6001 {
		t.Fatal(got)
	}
	events = append(events, session.Event{Type: session.TypeCompaction})
	if got := CompactRatio(events, "a", llm.ModelRef{}, .8); got != .8 {
		t.Fatal(got)
	}
	at := llm.Attachment{Text: "body", Alt: "fallback", Data: []byte("data")}
	light := lightAttachment(at)
	if light.Tokens != llm.EstimateAttachment(&at) || light.Text != "" || light.Alt != "" || light.Data != nil || len(at.Data) == 0 {
		t.Fatal(light)
	}
}
