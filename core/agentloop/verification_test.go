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
	v := checkEvidence(in, "all tests passed; report saved; message sent", events, root, nil)
	if v.Passed || len(v.Missing) != 4 {
		t.Fatalf("accepted claim or background job %+v", v)
	}
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "cli", Name: "bash", Args: json.RawMessage(`{"command":"go test ./..."}`)}})
	add(session.TypeToolResult, session.ToolResultData{External: true, ToolResult: llm.ToolResult{CallID: "cli", Name: "bash"}})
	if checkEvidence(agent.Input{AcceptanceCriteria: []string{"test:go test ./..."}}, "", events, root, nil).Passed {
		t.Fatal("external report treated as independent verification")
	}
	tool("3", "bash", `{"command":"go test ./..."}`, false)
	tool("4", "send_message", `{}`, false)
	tool("5", "write_file", `{"path":"report"}`, false)
	v = checkEvidence(in, `{"total":42}`, events, root, nil)
	if !v.Passed || v.Retryable || len(v.Evidence) != 4 {
		t.Fatal(v)
	}
	if err := os.Remove(filepath.Join(root, "report")); err != nil {
		t.Fatal(err)
	}
	if checkEvidence(in, `{"total":42}`, events, root, nil).Passed {
		t.Fatal("accepted deleted artifact")
	}
	in = agent.Input{AcceptanceCriteria: []string{"test:go test ./..."}}
	tool("6", "bash", `{"command":"go test ./..."}`, true)
	if checkEvidence(in, "", events, root, nil).Passed {
		t.Fatal("a successful test masked a later failing run")
	}
	tool("7", "bash", `{"command":"go test ./..."}`, false)
	if !checkEvidence(in, "", events, root, nil).Passed {
		t.Fatal("ignored a successful rerun")
	}
}

func TestPlanningAndProgress(t *testing.T) {
	for _, text := range []string{
		"hello",
		"1. inspect\n2. change\n3. test",
		"重构整个代码库并修复报错",
		"核对订单表数据",
		"先检查，然后修改，最后验证",
	} {
		if workingPlan(agent.Input{Text: text}) != nil {
			t.Fatalf("unexpected implicit workingPlan for %q", text)
		}
	}
	if len(workingPlan(agent.Input{Text: "ship", Deliverables: []string{"file:report.md"}, AcceptanceCriteria: []string{"test:go test ./..."}})) < 3 {
		t.Fatal("missing plan for explicit contract")
	}
	if len(workingPlan(agent.Input{RecheckFrom: "in_1"})) == 0 {
		t.Fatal("missing plan for recheck")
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

func TestSSHVerificationRequiresForegroundExit(t *testing.T) {
	in := agent.Input{Remote: "binding", AcceptanceCriteria: []string{"test:go test"}}
	var events []session.Event
	log := func(typ string, data any) {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, session.Event{Seq: int64(len(events) + 1), Type: typ, Data: b})
	}
	run := func(id, terminal string) {
		args, _ := json.Marshal(map[string]string{"terminal": terminal, "command": "go test"})
		log(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: id, Name: "bash", Args: args}})
		log(session.TypeToolResult, llm.ToolResult{CallID: id, Name: "bash"})
	}
	log(session.TypeStepStart, StepStart{SSHBoot: "a"})
	for _, action := range []string{"line", "read", "input", "close", "interrupt"} {
		run(action, action)
		if checkEvidence(in, "", events, "", nil).Passed {
			t.Errorf("accepted terminal=%s as a passing test", action)
		}
	}
	run("foreground", "")
	log(session.TypeStepStart, StepStart{SSHBoot: "a"})
	if !checkEvidence(in, "", events, "", nil).Passed {
		t.Fatal("lost successful command on same boot")
	}
	log(session.TypeStepStart, StepStart{SSHBoot: "b"})
	if checkEvidence(in, "", events, "", nil).Passed {
		t.Error("accepted test from previous boot")
	}
	run("recheck", "")
	if !checkEvidence(in, "", events, "", nil).Passed {
		t.Fatal("ignored successful test after reboot")
	}
}

func TestSSHVerificationIgnoresLocalNamesake(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	in := agent.Input{Remote: "binding", Deliverables: []string{"file:report"}}
	events := []session.Event{
		{Type: session.TypeToolCall, Data: json.RawMessage(`{"call":{"id":"write","name":"write_file","args":{"path":"report"}}}`)},
		{Type: session.TypeToolResult, Data: json.RawMessage(`{"callId":"write","name":"write_file"}`)},
	}
	if checkEvidence(in, "", events, root, nil).Passed {
		t.Fatal("used a local file to verify remote work")
	}
	remote := func(name string) bool { return name == "report" }
	if !checkEvidence(in, "", events, "", remote).Passed {
		t.Fatal("remote output should not require a local copy")
	}
	if checkEvidence(in, "", events, root, func(string) bool { return false }).Passed {
		t.Fatal("accepted a missing remote file")
	}
	if checkEvidence(in, "", nil, root, func(string) bool {
		t.Fatal("queried an unrecorded path")
		return true
	}).Passed {
		t.Fatal("accepted a file without a write")
	}
}

// Models often name a file by its full path inside the workspace. The
// deliverable is declared relative, so the write has to count for it.
func TestVerificationAcceptsAnAbsoluteWorkspacePath(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "report.md")
	in := agent.Input{Deliverables: []string{"file:report.md"}}
	events := func(p string) []session.Event {
		args, _ := json.Marshal(map[string]string{"path": p})
		call, _ := json.Marshal(session.ToolCallData{Call: llm.ToolCall{ID: "1", Name: "write_file", Args: args}})
		res, _ := json.Marshal(llm.ToolResult{CallID: "1", Name: "write_file"})
		return []session.Event{{Seq: 1, Type: session.TypeToolCall, Data: call}, {Seq: 2, Type: session.TypeToolResult, Data: res}}
	}
	if v := checkEvidence(in, "", events(filepath.Join(root, "report.md")), root, nil); !v.Passed {
		t.Fatalf("a write by absolute path inside the workspace was not counted: %+v", v)
	}
	if v := checkEvidence(in, "", events(outside), root, nil); v.Passed {
		t.Fatalf("a write outside the workspace counted for the deliverable: %+v", v)
	}
}

func TestCheckBoundToWorkspaceRevision(t *testing.T) {
	root := t.TempDir()
	in := agent.Input{AcceptanceCriteria: []string{"test:go test ./..."}, Deliverables: []string{"file:report.md"}}
	c := tools.Call{Name: "bash", Args: json.RawMessage(`{"command":"go test ./..."}`), Workspace: root}
	bindTestVersion(&c, in)
	if c.TestVersion == nil || c.TestVersion() == "unavailable" {
		t.Fatal("no fingerprint captured")
	}
	events := []session.Event{}
	add := func(typ string, d any) {
		b, _ := json.Marshal(d)
		events = append(events, session.Event{Seq: int64(len(events) + 1), Type: typ, Data: b})
	}
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "test", Name: c.Name, Args: c.Args}})
	add(session.TypeToolResult, session.ToolResultData{ToolResult: llm.ToolResult{CallID: "test", Name: c.Name}, TestVersion: c.TestVersion()})
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "report", Name: "write_file", Args: json.RawMessage(`{"path":"report.md"}`)}})
	add(session.TypeToolResult, llm.ToolResult{CallID: "report", Name: "write_file"})
	if v := checkEvidence(in, "", events, root, nil); !v.Passed {
		t.Fatal("unrelated report invalidated tests", v)
	}
	if v := checkEvidence(in, "", events, filepath.Join(root, "missing"), nil); v.Passed || v.Retryable || len(v.Unconfirmed) != 1 || v.Unconfirmed[0] != "bash#2" {
		t.Fatal("unavailable workspace must report the successful command without retrying", v)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	if v := checkEvidence(in, "", events, root, nil); v.Passed || len(v.Stale) != 1 {
		t.Fatal("external edit missed", v)
	}
	if err := os.Remove(filepath.Join(root, "main.go")); err != nil {
		t.Fatal(err)
	}
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "edit", Name: "edit_file", Args: json.RawMessage(`{"path":"main.go"}`)}})
	add(session.TypeToolResult, llm.ToolResult{CallID: "edit", Name: "edit_file"})
	if v := checkEvidence(in, "", events, root, nil); v.Passed || len(v.Stale) != 1 {
		t.Fatal("recorded edit missed", v)
	}
}

func TestTaskBoardWritesDoNotInvalidatePassingTests(t *testing.T) {
	root := t.TempDir()
	in := agent.Input{AcceptanceCriteria: []string{"test:go test ./..."}}
	c := tools.Call{Name: "bash", Args: json.RawMessage(`{"command":"go test ./..."}`), Workspace: root}
	bindTestVersion(&c, in)

	var events []session.Event
	add := func(typ string, d any) {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, session.Event{Seq: int64(len(events) + 1), Type: typ, Data: b})
	}

	// Passing workspace test.
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "t1", Name: c.Name, Args: c.Args}})
	add(session.TypeToolResult, session.ToolResultData{
		ToolResult:  llm.ToolResult{CallID: "t1", Name: c.Name},
		Category:    tools.CategoryExec,
		TestVersion: c.TestVersion(),
	})

	// Follow-up task_add and task_update (both CategoryWrite) must NOT mark tests stale.
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "t2", Name: "task_add", Args: json.RawMessage(`{"title":"verify"}`)}})
	add(session.TypeToolResult, session.ToolResultData{
		ToolResult: llm.ToolResult{CallID: "t2", Name: "task_add"},
		Category:   tools.CategoryWrite,
	})
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "t3", Name: "task_update", Args: json.RawMessage(`{"id":"1","status":"done"}`)}})
	add(session.TypeToolResult, session.ToolResultData{
		ToolResult: llm.ToolResult{CallID: "t3", Name: "task_update"},
		Category:   tools.CategoryWrite,
	})
	if v := checkEvidence(in, "", events, root, nil); !v.Passed || len(v.Stale) != 0 {
		t.Fatalf("task_add/task_update invalidated passing test: %+v", v)
	}

	// Non-exempt CategoryWrite tool still invalidates passing test evidence.
	add(session.TypeToolCall, session.ToolCallData{Call: llm.ToolCall{ID: "t4", Name: "custom_write", Args: json.RawMessage(`{}`)}})
	add(session.TypeToolResult, session.ToolResultData{
		ToolResult: llm.ToolResult{CallID: "t4", Name: "custom_write"},
		Category:   tools.CategoryWrite,
	})
	if v := checkEvidence(in, "", events, root, nil); v.Passed || len(v.Stale) != 1 {
		t.Fatalf("non-exempt CategoryWrite tool failed to invalidate test: %+v", v)
	}
}
