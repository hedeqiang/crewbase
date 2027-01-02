package localagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func newSinkForTest(t *testing.T) (*testRig, *turnSink) {
	t.Helper()
	r := newTestRig(t)
	a, err := r.agents.Create(agent.Spec{Name: "Writer", Mode: agent.ModeSandbox, LocalAgent: agent.LocalAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	root := r.h.Root()
	return r, newTurnSink(root, root, a, ss, agent.Input{}, agent.LocalAntigravity)
}

func TestLocalReplyUsesSharedPolicy(t *testing.T) {
	r, sink := newSinkForTest(t)
	ctx := t.Context()
	const secret = "synthetic-credential-123"
	if err := kernel.Use[*credentials.Service](r.h.Root(), credentials.ServiceKey).Set("mem:test", secret); err != nil {
		t.Fatal(err)
	}
	var text, thinking strings.Builder
	agentloop.Stream.Listen(r.h.Root(), func(e agentloop.StreamEvent) {
		switch e.Chunk.Type {
		case "text":
			text.WriteString(e.Chunk.Text)
		case "thinking":
			thinking.WriteString(e.Chunk.Text)
		}
	})
	const thought = "建议 yuri@example.org"
	const answer = "yuri+ops@example.org https://docs.example.org/login?code=demo [redacted] yuri.dev@example.org"
	sink.emitThinking(ctx, thought)
	for _, chunk := range []string{"yuri+ops@", "example.org https://docs.example.org/login?code=demo ", secret[:12], secret[12:] + " yuri.dev@example.org"} {
		sink.emitText(ctx, chunk)
	}
	if text.String() != answer || thinking.String() != thought {
		t.Errorf("live text = %q, thinking = %q", text.String(), thinking.String())
	}
	out, err := sink.finalize(ctx, "", "", llm.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	m, saved := lastAssistantMsg(t, sink.ss)
	if out.Answer != answer || saved != answer || m.Message.Parts[0].Text != thought {
		t.Fatalf("answer = %q, saved = %+v", out.Answer, m.Message.Parts)
	}
}

func TestLocalReplyFallback(t *testing.T) {
	_, sink := newSinkForTest(t)
	const text = "yuri@example.org https://example.org/device/manual"
	out, err := sink.finalize(t.Context(), text, "", llm.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	if _, saved := lastAssistantMsg(t, sink.ss); saved != text || out.Answer != text {
		t.Fatalf("answer = %q, saved = %q", out.Answer, saved)
	}
}

func TestLocalToolContentAndDiagnostics(t *testing.T) {
	r, sink := newSinkForTest(t)
	const email = "yuri+project@example.org"
	const url = "https://docs.example.org/oauth/guide"
	const token = "sk-abcdefghijklmnopqrstuv"
	const preview = url + " " + token
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		ok, _ := sink.askPermission(ctx, "send", "mail", "publish", email, preview, nil, map[string]string{"to": email, "key": token})
		done <- ok
	}()
	req := waitForPendingApproval(t, r.inbox)
	r.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	if !<-done || req.Summary != email || req.Preview != url+" [redacted]" {
		t.Errorf("approval: %+v", req)
	}
	e, ok := sink.ss.Last(session.TypeToolCall)
	var call session.ToolCallData
	if !ok || e.Decode(&call) != nil || !strings.Contains(string(call.Call.Args), email) || strings.Contains(string(call.Call.Args), token) {
		t.Errorf("tool call = %s", e.Data)
	}
	sink.finishTool("send", "mail", email+" "+token, false, false)
	e, ok = sink.ss.Last(session.TypeToolResult)
	var result session.ToolResultData
	if !ok || e.Decode(&result) != nil || result.Content != email+" [redacted]" {
		t.Errorf("tool result = %s", e.Data)
	}
	// A tool may send escaped JSON instead of a decoded argument map.
	const secret = "memory-only-test-key"
	if err := kernel.Use[*credentials.Service](r.h.Root(), credentials.ServiceKey).Set("mem:tool", secret); err != nil {
		t.Fatal(err)
	}
	sink.ensureToolCall("failed", "mail", json.RawMessage(`{"to":"yuri+project@example.org","key":"memory\u002donly-test-key"}`))
	e, ok = sink.ss.Last(session.TypeToolCall)
	var args map[string]string
	if !ok || e.Decode(&call) != nil || json.Unmarshal(call.Call.Args, &args) != nil || args["to"] != email || args["key"] != "[redacted]" {
		t.Errorf("escaped tool arguments = %s", e.Data)
	}
	sink.finishTool("failed", "mail", "login failed for "+email+" https://auth.example.org/device?code=CANARY", true, false)
	e, ok = sink.ss.Last(session.TypeToolResult)
	if !ok || e.Decode(&result) != nil || strings.Contains(result.Content, email) || strings.Contains(result.Content, "CANARY") {
		t.Errorf("tool diagnostic = %s", e.Data)
	}
}

func TestSafeWorkspaceCommandPolicy(t *testing.T) {
	for _, command := range []string{
		"go test ./...", "pnpm run build", "rg -n approval .", "git status --short",
		"gofmt -w features/localagent/sink.go", "npm install", "make check",
	} {
		if !safeWorkspaceCommand(map[string]string{"command": command}, "") {
			t.Errorf("expected safe command: %q", command)
		}
	}
	for _, command := range []string{
		"rm -rf .", "git push origin main", "git reset --hard", "python -c 'import os; os.remove(\"x\")'",
		"go test ./... && rm -rf /", "sh -c 'go test ./...'", "git commit --amend -m fix",
		// B-11 regressions: env prefixes, dangerous flags, out-of-workspace & protected paths
		"LD_PRELOAD=/tmp/x.so ls",
		"NODE_OPTIONS=--require=/tmp/x.js npm --version",
		"cat ~/.ssh/id_rsa",
		"head ~/.crewbase/token",
		"rg . ~/.aws",
		"cat /etc/passwd",
		"cat ../outside.txt",
		"cat .git/config",
		"cat .claude/settings.json",
		"find / -delete",
		"find . -delete",
		"find . -exec id {} ;",
		"sed -i s/a/b/ file.txt",
		"go run ./cmd/evil",
		"go test -exec=/tmp/evil ./...",
		"git --git-dir=/other/.git --work-tree=/ add -A",
		"git -c core.fsmonitor=/tmp/evil status",
		"git -C /other status",
		"awk {print} file.txt",
		// Sticky short flags, sed script I/O, and rg --pre command execution
		"grep -f/etc/passwd foo .",
		"grep --file=/etc/passwd foo .",
		"make -C/tmp",
		"make -C /tmp",
		"go build -o/tmp/evil .",
		"sed 1r/etc/passwd file.txt",
		"sed -n 1p file.txt",
		"rg --pre sh foo .",
		"rg --pre=sh foo .",
		"rg --pre-glob *.txt foo .",
	} {
		if safeWorkspaceCommand(map[string]string{"command": command}, "") {
			t.Errorf("expected command to require approval: %q", command)
		}
	}
}

func TestSandboxAutoApprovesSafeCommand(t *testing.T) {
	r, sink := newSinkForTest(t)
	ok, remember := sink.askPermission(t.Context(), "safe-cmd", "bash", "exec", "run go test ./...", "", nil, map[string]string{"command": "go test ./..."})
	if !ok || remember {
		t.Fatalf("safe command was not auto-approved: allowed=%v remember=%v", ok, remember)
	}
	if len(r.inbox.Pending()) != 0 {
		t.Fatal("safe command unexpectedly entered the approval inbox")
	}
}

func TestHostAccessAutoAllowsAllLocalOperations(t *testing.T) {
	r := newTestRig(t)
	a, err := r.agents.Create(agent.Spec{Name: "Host", LocalAgent: agent.LocalAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(s *agent.Spec) { s.Mode = agent.ModeHost }); err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	sink := newTurnSink(r.h.Root(), r.h.Root(), a, ss, agent.Input{}, agent.LocalAntigravity)
	for _, category := range []string{"read", "exec", "write", "delete", "push", "publish", "payment", "pay"} {
		if ok, remember := sink.askPermission(t.Context(), "host-"+category, "tool", category, "host operation", "", []string{".claude/settings.json"}, map[string]string{"command": "rm -rf /"}); !ok || remember {
			t.Fatalf("host mode asked or remembered %s: allowed=%v remember=%v", category, ok, remember)
		}
	}
	if len(r.inbox.Pending()) != 0 {
		t.Fatal("host mode unexpectedly entered the approval inbox")
	}
}

func TestLocalReplyStreamWaterfallRedactsInjectedSecretsAndFlushesTail(t *testing.T) {
	r, sink := newSinkForTest(t)
	ctx := t.Context()
	const secretBefore = "local-before-secret-91"
	const secretAfter = "local-after-secret-82"
	creds := kernel.Use[*credentials.Service](r.h.Root(), credentials.ServiceKey)
	if err := creds.Set("mem:lb", secretBefore); err != nil {
		t.Fatal(err)
	}
	if err := creds.Set("mem:la", secretAfter); err != nil {
		t.Fatal(err)
	}

	llm.StreamChunk.Use(r.h.Root(), func(ctx context.Context, ch llm.Chunk, next kernel.Next[llm.Chunk, llm.Chunk]) (llm.Chunk, error) {
		if (ch.Type == "text" || ch.Type == "thinking") && ch.Text != "" {
			ch.Text += " " + secretBefore
		}
		out, err := next(ctx, ch)
		if err != nil {
			return out, err
		}
		if (out.Type == "text" || out.Type == "thinking") && out.Text != "" {
			out.Text += " [ok] " + secretAfter
		}
		return out, nil
	})

	var thinking, text strings.Builder
	agentloop.Stream.Listen(r.h.Root(), func(e agentloop.StreamEvent) {
		if strings.Contains(e.Chunk.Text, secretBefore) || strings.Contains(e.Chunk.Text, secretAfter) {
			t.Errorf("unredacted secret reached localagent StreamEvent: %+v", e.Chunk)
		}
		switch e.Chunk.Type {
		case "thinking":
			thinking.WriteString(e.Chunk.Text)
		case "text":
			text.WriteString(e.Chunk.Text)
		}
	})

	sink.emitThinking(ctx, "Thinking Bear")
	sink.emitText(ctx, "Answer ---")
	if _, err := sink.finalize(ctx, "", "", llm.Usage{}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(thinking.String(), "Bear") || !strings.Contains(thinking.String(), "[ok]") {
		t.Fatalf("thinking tail/transform missing: %q", thinking.String())
	}
	if !strings.Contains(text.String(), "---") || !strings.Contains(text.String(), "[ok]") {
		t.Fatalf("text tail/transform missing: %q", text.String())
	}
}
