package localagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/bridge/jsonrpc"
	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/git"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/fs/local"
	"github.com/hedeqiang/crewbase/providers/gitcli"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// TestHelperFakeCLI acts as a synthetic local CLI child process when invoked by
// wrapper scripts generated in unit tests. It NEVER invokes any real installed
// CLI binary on the host machine.
func TestHelperFakeCLI(t *testing.T) {
	idx := -1
	for i, arg := range os.Args {
		if arg == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	kind := os.Args[idx+1]
	cliArgs := os.Args[idx+2:]
	switch kind {
	case "fake-agy":
		runFakeAgyCLI(cliArgs)
	case "fake-codex":
		runFakeCodexCLI(cliArgs)
	case "fake-claude":
		runFakeClaudeCLI(cliArgs)
	default:
		fmt.Fprintf(os.Stderr, "unknown fake cli kind: %s\n", kind)
		os.Exit(2)
	}
	os.Exit(0)
}

func writeFakeWrapper(t *testing.T, dir, name, kind string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script test skipped on windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestHelperFakeCLI$ -- %q \"$@\"\n", exe, kind)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type testRig struct {
	h      *kernel.Host
	svc    *Service
	agents *agent.Registry
	inbox  *approval.Inbox
	gitSvc *git.Service
	root   string
	binDir string
}

func newTestRig(t *testing.T) *testRig {
	t.Helper()
	root := t.TempDir()
	binDir := filepath.Join(root, "fake-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeWrapper(t, binDir, "agy", "fake-agy")
	writeFakeWrapper(t, binDir, "codex", "fake-codex")
	writeFakeWrapper(t, binDir, "claude", "fake-claude")

	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	load := func(s kernel.Spec, cfg map[string]any) {
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatalf("load %s: %v", s.Name, err)
		}
	}
	load(session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")})
	load(prompt.Plugin, nil)
	load(tools.Plugin, nil)
	load(approval.Plugin, nil)
	load(approval.DesktopPlugin, nil)
	load(llm.Plugin, nil)
	load(mock.Plugin, nil)
	load(router.Plugin, nil)
	load(redact.Plugin, nil)
	load(local.Plugin, nil)
	load(credentials.Plugin, map[string]any{"root": root})
	load(gitcli.Plugin, nil)
	load(agent.Plugin, map[string]any{"root": root})
	load(git.Plugin, map[string]any{"root": root})
	load(Plugin, map[string]any{"dir": filepath.Join(root, "config"), "idleTimeoutSec": 60})
	load(agentloop.Plugin, nil)

	r := h.Root()
	svc := kernel.Use[*Service](r, ServiceKey)
	// Isolate binary discovery strictly to fake-bin so host binaries are untouched.
	svc.cfg.mu.Lock()
	svc.cfg.lookPath = func(binary string) (string, error) {
		if p, ok := checkExecutable(filepath.Join(binDir, binary)); ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	svc.cfg.mu.Unlock()
	on := true
	if _, err := svc.Update(agent.LocalClaudeCode, nil, &on); err != nil {
		t.Fatal(err)
	}

	gitSvc, _ := kernel.Lookup[*git.Service](r, git.ServiceKey)
	return &testRig{
		h:      h,
		svc:    svc,
		agents: kernel.Use[*agent.Registry](r, agent.ServiceKey),
		inbox:  kernel.Use[*approval.Inbox](r, approval.InboxKey),
		gitSvc: gitSvc,
		root:   root,
		binDir: binDir,
	}
}

func waitForPendingApproval(t *testing.T, inbox *approval.Inbox) approval.Request {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p := inbox.Pending(); len(p) > 0 {
			return p[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending approval")
	return approval.Request{}
}

func lastAssistantMsg(t *testing.T, ss *session.Session) (session.AssistantMessage, string) {
	t.Helper()
	e, ok := ss.Last(session.TypeAssistantMessage)
	if !ok {
		t.Fatal("no assistant message recorded")
	}
	var m session.AssistantMessage
	if err := e.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m, m.Message.Text()
}

func TestPassiveConfigCleanEnvAndErrorScrubbing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX canary script skipped on windows")
	}
	dir := t.TempDir()
	canaryOut := filepath.Join(dir, "executed.canary")
	canaryBin := filepath.Join(dir, "claude")
	script := fmt.Sprintf("#!/bin/sh\necho touched > %q\nexit 1\n", canaryOut)
	if err := os.WriteFile(canaryBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	store := newConfigStore(dir)
	store.lookPath = func(binary string) (string, error) {
		if binary == "claude" {
			return canaryBin, nil
		}
		return "", exec.ErrNotFound
	}

	items := store.list()
	if len(items) != 3 {
		t.Fatalf("expected 3 builtin items, got %d", len(items))
	}
	if item, _ := store.get(agent.LocalClaudeCode); item.Enabled {
		t.Fatal("experimental driver unexpectedly enabled")
	}
	if _, err := os.Stat(canaryOut); err == nil {
		t.Fatal("passive detection MUST NOT execute the binary")
	}

	off := false
	updated, err := store.update(agent.LocalClaudeCode, &canaryBin, &off)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Enabled || !updated.Installed || updated.CustomPath == "" {
		t.Fatalf("unexpected updated info: %+v", updated)
	}
	if _, err := os.Stat(canaryOut); err == nil {
		t.Fatal("config update MUST NOT execute the binary")
	}

	// Reload from disk to verify persistence.
	reloaded := newConfigStore(dir)
	got, ok := reloaded.get(agent.LocalClaudeCode)
	if !ok || got.Enabled || got.CustomPath != updated.CustomPath {
		t.Fatalf("persisted config mismatch: %+v", got)
	}

	// Verify cleanEnv strips CREWBASE_* and unapproved provider secrets.
	t.Setenv("CREWBASE_VAULT_KEY", "super-secret-vault")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-should-not-leak-1234567890")
	env := cleanEnv(nil)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CREWBASE_") || strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") {
			t.Fatalf("cleanEnv leaked forbidden variable: %s", kv)
		}
	}

	// Verify auth error detection and sensitive data scrubbing.
	info := AgentInfo{ID: agent.LocalCodex, Name: "Codex", Binary: "codex", LoginHint: "codex login"}
	authErr := formatProcessError(info, errors.New("Not logged in for user alice@example.com at https://auth.openai.com/device?code=ABCD"), "")
	var are *AuthRequiredError
	if !errors.As(authErr, &are) {
		t.Fatalf("expected AuthRequiredError, got %T: %v", authErr, authErr)
	}
	if strings.Contains(authErr.Error(), "alice@example.com") || strings.Contains(authErr.Error(), "https://") {
		t.Fatalf("AuthRequiredError leaked email or url: %s", authErr.Error())
	}

	otherErr := formatProcessError(info, errors.New("upstream crashed with token sk-proj1234567890abcdef for bob@company.io see https://internal.corp/trace"), "")
	msg := otherErr.Error()
	if strings.Contains(msg, "sk-proj") || strings.Contains(msg, "bob@company.io") || strings.Contains(msg, "https://internal.corp") {
		t.Fatalf("formatProcessError failed to scrub sensitive fields: %s", msg)
	}
}

func TestFakeAntigravityACPProtocol(t *testing.T) {
	rig := newTestRig(t)
	creds := kernel.Use[*credentials.Service](rig.h.Root(), credentials.ServiceKey)
	if err := creds.Set("vault:crewbase/agy_test_secret", "sk-agysecret1234567890abcdef"); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(t.TempDir(), "agy-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "readme.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := rig.agents.Create(agent.Spec{
		Name:            "AgyWorker",
		Role:            "ACP engineer",
		Mode:            agent.ModeSandbox,
		LocalAgent:      agent.LocalAntigravity,
		SharedWorkspace: proj,
	})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := a.Enqueue(agent.Input{
		Text:           "test full acp capabilities",
		OwnerConfirmed: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Fake agy requests permission for `git push origin main` (category "push"),
	// which requires interactive approval even in sandbox mode.
	req := waitForPendingApproval(t, rig.inbox)
	if req.Category != "push" || req.Agent != a.ID() {
		t.Fatalf("unexpected approval request: %+v", req)
	}
	rig.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})

	if !agentloop.WaitIdle(a, 5*time.Second) {
		st, det := a.Status()
		t.Fatalf("agent did not finish: %s (%s)", st, det)
	}

	m, txt := lastAssistantMsg(t, ss)
	if m.Model.Provider != "local" || m.Model.Model != agent.LocalAntigravity {
		t.Fatalf("unexpected model ref: %+v", m.Model)
	}
	if !strings.Contains(txt, "ACP_OK") || !strings.Contains(txt, "read=line2") || !strings.Contains(txt, "yuri+ops@example.org") {
		t.Fatalf("unexpected assistant reply: %q", txt)
	}
	if strings.Contains(txt, "sk-agysecret1234567890") {
		t.Fatalf("secret token was not redacted from assistant reply: %q", txt)
	}
	// Verify confined fs/write_text_file wrote inside workspace, while protected/outside writes were blocked.
	written, err := os.ReadFile(filepath.Join(proj, "out", "generated.txt"))
	if err != nil || string(written) != "hello from acp" {
		t.Fatalf("expected confined write to succeed, got %q (%v)", written, err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".claude", "hijack.json")); err == nil {
		t.Fatal("protected .claude directory write MUST be blocked")
	}

	// Verify session projection safety (DeriveMessages produces no orphan tool_use blocks).
	derived := session.DeriveMessages(ss.Events(), a.ID(), rig.agents.Names())
	if len(derived) < 2 {
		t.Fatalf("expected user + assistant derived messages, got %d", len(derived))
	}
}

func TestFakeCodexAppServerProtocol(t *testing.T) {
	rig := newTestRig(t)
	a, err := rig.agents.Create(agent.Spec{
		Name:         "CodexWorker",
		Instructions: "Follow Go conventions.",
		Mode:         agent.ModeAsk,
		LocalAgent:   agent.LocalCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()

	// Turn 1: approves command execution via approval.Inbox.
	if _, err := a.Enqueue(agent.Input{Text: "first codex turn", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	req := waitForPendingApproval(t, rig.inbox)
	if req.Tool != "bash" || !strings.Contains(req.Summary, "go test") {
		t.Fatalf("unexpected codex approval request: %+v", req)
	}
	rig.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce, Remember: true})
	if !agentloop.WaitIdle(a, 5*time.Second) {
		st, det := a.Status()
		t.Fatalf("codex turn 1 did not finish: %s (%s)", st, det)
	}
	m1, txt1 := lastAssistantMsg(t, ss)
	if !strings.Contains(txt1, "CODEX_TURN_1 decision=acceptForSession") {
		t.Fatalf("unexpected codex turn 1 reply: %q", txt1)
	}
	if m1.Usage.InputTokens != 120 || m1.Usage.OutputTokens != 45 {
		t.Fatalf("expected token usage 120/45, got %+v", m1.Usage)
	}

	// Turn 2: warm thread reuse (turn_count=2 on the same threadId without re-spawning).
	if _, err := a.Enqueue(agent.Input{Text: "second codex turn", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("codex turn 2 did not finish")
	}
	_, txt2 := lastAssistantMsg(t, ss)
	if !strings.Contains(txt2, "CODEX_TURN_2 thread=thr_fake_1") {
		t.Fatalf("expected warm thread reuse on turn 2, got %q", txt2)
	}

	// Turn 3: mid-turn stop triggers turn/interrupt cleanly.
	if _, err := a.Enqueue(agent.Input{Text: "hang until interrupted", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	// StatusRunning can be set before RunTurn even sees the request.
	for {
		if _, err := os.Stat(filepath.Join(a.Workspace(), "waiting-for-interrupt")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake CLI did not receive third turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.Stop()
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("codex turn 3 did not stop after a.Stop()")
	}
	rig.svc.mu.Lock()
	defer rig.svc.mu.Unlock()
	if len(rig.svc.peers) != 0 {
		t.Fatal("cancelled peer retained for subsequent inputs")
	}
}

func TestFakeClaudeCodeStreamJSONProtocol(t *testing.T) {
	// STRICT NOTE: This test runs strictly against our synthetic TestHelperFakeCLI
	// wrapper in rig.binDir and never invokes any real `claude` binary on the host.
	rig := newTestRig(t)
	a, err := rig.agents.Create(agent.Spec{
		Name:         "ClaudeSim",
		Instructions: "Simulated instructions.",
		Mode:         agent.ModeAsk,
		LocalAgent:   agent.LocalClaudeCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()

	// Turn 1: interactive stdio control_request (can_use_tool) -> approved.
	if _, err := a.Enqueue(agent.Input{Text: "run simulated claude turn", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	req := waitForPendingApproval(t, rig.inbox)
	if req.Tool != "bash" || !strings.Contains(req.Summary, "echo claude-ok") {
		t.Fatalf("unexpected claude approval request: %+v", req)
	}
	rig.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	if !agentloop.WaitIdle(a, 5*time.Second) {
		st, det := a.Status()
		t.Fatalf("fake claude turn 1 did not finish: %s (%s)", st, det)
	}
	m, txt := lastAssistantMsg(t, ss)
	if m.Model.Provider != "local" || m.Model.Model != agent.LocalClaudeCode {
		t.Fatalf("unexpected model ref: %+v", m.Model)
	}
	if !strings.Contains(txt, "CLAUDE_FAKE_OK behavior=allow") {
		t.Fatalf("unexpected fake claude reply: %q", txt)
	}
	if m.Usage.InputTokens != 210 || m.Usage.OutputTokens != 64 {
		t.Fatalf("unexpected fake claude usage: %+v", m.Usage)
	}

	// Turn 2: read-only per-input mode (/plan) must auto-deny Write can_use_tool without prompting inbox.
	if _, err := a.Enqueue(agent.Input{
		Text:           "try write in read-only mode",
		Mode:           agent.ModeReadOnly,
		OwnerConfirmed: true,
	}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		st, det := a.Status()
		t.Fatalf("fake claude read-only turn did not finish: %s (%s)", st, det)
	}
	_, txtRO := lastAssistantMsg(t, ss)
	if !strings.Contains(txtRO, "CLAUDE_READONLY_DENIED behavior=deny") {
		t.Fatalf("expected read-only mode to deny Write control_request, got %q", txtRO)
	}

	// Turn 3: unauthenticated error surfaces AuthRequiredError without leaking email/URL.
	if _, err := a.Enqueue(agent.Input{
		Text:           "simulate-auth-expired",
		OwnerConfirmed: true,
	}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("fake claude auth error turn did not finish")
	}
	st, detail := a.Status()
	if st != agent.StatusFailed || !strings.Contains(detail, "尚未登录") || strings.Contains(detail, "https://") {
		t.Fatalf("expected scrubbed AuthRequiredError failure status, got %s (%q)", st, detail)
	}
}

func TestAuthorizationGuardsAndIsolatedGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	rig := newTestRig(t)

	// Prepare a real temporary Git repository with an initial commit.
	repo := filepath.Join(t.TempDir(), "myrepo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@local", "-c", "init.defaultBranch=main"}, args...)...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	gitCmd(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(repo, "add", "-A")
	gitCmd(repo, "commit", "-q", "-m", "init")
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}

	a, err := rig.agents.Create(agent.Spec{
		Name:       "WorktreeCodex",
		Mode:       agent.ModeSandbox,
		LocalAgent: agent.LocalCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rig.gitSvc.BindAgent(ctx, a, repo, agent.WorktreeIsolated); err != nil {
		t.Fatal(err)
	}
	spec := a.Spec()
	if spec.WorktreeID == "" || spec.WorktreeBranch == "" {
		t.Fatalf("expected explicitly requested worktree, got spec: %+v", spec)
	}
	if a.OriginProjectDir() != repo {
		t.Fatalf("expected OriginProjectDir=%q, got %q", repo, a.OriginProjectDir())
	}
	if a.Workspace() == repo {
		t.Fatalf("expected isolated worktree path != repo (%q)", a.Workspace())
	}

	// Security red lines: routine, webhook, group IM and unconfirmed inputs must be rejected.
	ss, _ := a.Session()
	for _, bad := range []agent.Input{
		{Text: "cron job", Tag: "routine:nightly", OwnerConfirmed: true},
		{Text: "hook", Tag: "webhook:github", OwnerConfirmed: true},
		{Text: "group chat", Tag: "im:feishu"},
		{Text: "unconfirmed caller", OwnerConfirmed: false},
		{Text: "[handover] untrusted message"},
		{Text: "unpaired DM", Personal: "dm:unverified", Tag: "im:gateway:1"},
		{Text: "other member", Personal: a.PersonalAudience("desktop", "someone-else")},
		{Text: "no owner", Tag: "subagent:123"},
		{Text: "replayed", OwnerConfirmed: true, Resumed: true},
	} {
		if _, err := rig.svc.RunTurn(ctx, rig.h.Root(), a, ss, bad, agent.LocalCodex); err == nil {
			t.Fatalf("expected input %+v to be rejected by host-owner guard", bad)
		}
	}
	if err := rig.svc.authorizeTurn(a, agent.Input{Tag: "subagent:child", InternalDelegation: true}); err != nil {
		t.Fatalf("internal agent delegation should be allowed: %v", err)
	}

	// Older agents kept an active binding with an empty mode. The turn must
	// validate and reuse it without moving pending work to another directory.
	if err := a.Update(func(s *agent.Spec) { s.WorktreeMode = "" }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enqueue(agent.Input{Text: "write-worktree-file", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		st, det := a.Status()
		t.Fatalf("worktree turn did not finish: %s (%s)", st, det)
	}
	if got := a.Spec(); got.WorktreeID != spec.WorktreeID || got.WorktreeMode != "" || a.Workspace() != spec.SharedWorkspace {
		t.Fatalf("legacy binding changed: %+v", got)
	}
	wtFile := filepath.Join(a.Workspace(), "wt-created.txt")
	if b, err := os.ReadFile(wtFile); err != nil || string(b) != "isolated-ok" {
		t.Fatalf("expected file in isolated worktree (%s), got %q (%v)", wtFile, b, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "wt-created.txt")); err == nil {
		t.Fatal("original repository checkout MUST remain untouched when isolated worktree is active")
	}

	// Switch to shared mode: dirty worktree is preserved (not deleted), and workspace points to repo.
	oldWTPath := a.Workspace()
	if err := rig.gitSvc.BindAgent(ctx, a, repo, agent.WorktreeShared); err != nil {
		t.Fatal(err)
	}
	if a.Workspace() != repo || a.Spec().WorktreeID != "" {
		t.Fatalf("expected shared mode to point directly at repo, got ws=%q spec=%+v", a.Workspace(), a.Spec())
	}
	if _, err := os.Stat(wtFile); err != nil {
		t.Fatalf("dirty worktree %s must be preserved on switch: %v", oldWTPath, err)
	}
}

// ============================================================================
// Synthetic Fake CLI Implementations (invoked only inside TestHelperFakeCLI)
// ============================================================================

func runFakeAgyCLI(args []string) {
	if len(args) != 2 || args[0] != "acp" || args[1] != "--sandbox" {
		fmt.Fprintf(os.Stderr, "expected `agy acp`, got %v\n", args)
		os.Exit(2)
	}
	var conn *jsonrpc.Conn
	conn = jsonrpc.NewConn(os.Stdin, os.Stdout, jsonrpc.Options{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case "initialize":
				return map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": map[string]any{},
				}, nil
			case "session/new":
				return map[string]any{"sessionId": "acp_sess_fake_1"}, nil
			case "session/set_mode":
				return map[string]any{}, nil
			case "session/prompt":
				// 1. Stream thought chunk
				_ = conn.Notify("session/update", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "Inspecting workspace files..."},
					},
				})
				// 2. Test confined fs/read_text_file (line=2, limit=1 -> "line2")
				var readRes struct {
					Content string `json:"content"`
				}
				if err := conn.Call(ctx, "fs/read_text_file", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"path":      "readme.txt",
					"line":      2,
					"limit":     1,
				}, &readRes); err != nil {
					return nil, err
				}
				// 3. Test outside-workspace read is rejected
				var badRead map[string]any
				if err := conn.Call(ctx, "fs/read_text_file", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"path":      "../outside-secret.txt",
				}, &badRead); err == nil {
					return nil, errors.New("outside workspace read should have failed")
				}
				// 4. Test protected .claude write is rejected
				var badWrite map[string]any
				if err := conn.Call(ctx, "fs/write_text_file", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"path":      ".claude/hijack.json",
					"content":   "{}",
				}, &badWrite); err == nil {
					return nil, errors.New("protected .claude write should have failed")
				}
				// 5. Test valid workspace write succeeds
				var okWrite map[string]any
				if err := conn.Call(ctx, "fs/write_text_file", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"path":      "out/generated.txt",
					"content":   "hello from acp",
				}, &okWrite); err != nil {
					return nil, err
				}
				// 6. Test interactive permission request for `git push`
				var permRes struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				}
				if err := conn.Call(ctx, "session/request_permission", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"toolCall": map[string]any{
						"toolCallId": "tc_push_1",
						"title":      "git push origin main",
						"kind":       "execute",
					},
					"options": []map[string]string{
						{"optionId": "opt_allow_once", "name": "Allow once", "kind": "allow_once"},
						{"optionId": "opt_reject", "name": "Reject", "kind": "reject_once"},
					},
				}, &permRes); err != nil {
					return nil, err
				}
				_ = conn.Notify("session/update", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc_push_1",
						"status":        "completed",
						"content":       map[string]any{"type": "text", "text": "pushed ok"},
					},
				})
				// 7. Stream message chunk including a synthetic token to verify redaction
				_ = conn.Notify("session/update", map[string]any{
					"sessionId": "acp_sess_fake_1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content": map[string]any{
							"type": "text",
							"text": fmt.Sprintf("ACP_OK read=%s perm=%s yuri+ops@example.org token=sk-agysecret1234567890abcdef", strings.TrimSpace(readRes.Content), permRes.Outcome.OptionID),
						},
					},
				})
				return map[string]any{"stopReason": "end_turn"}, nil
			}
			return nil, jsonrpc.ErrMethodNotFound
		},
	})
	_ = conn.Serve(context.Background())
}

func runFakeCodexCLI(args []string) {
	if len(args) != 1 || args[0] != "app-server" {
		fmt.Fprintf(os.Stderr, "expected `codex app-server`, got %v\n", args)
		os.Exit(2)
	}
	var (
		conn      *jsonrpc.Conn
		turnCount int
		threadID  = "thr_fake_1"
		cancelCh  = make(chan struct{}, 1)
	)
	conn = jsonrpc.NewConn(os.Stdin, os.Stdout, jsonrpc.Options{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case "initialize":
				return map[string]any{"userAgent": "fake-codex/1.0"}, nil
			case "thread/start":
				return map[string]any{"thread": map[string]any{"id": threadID}}, nil
			case "turn/interrupt":
				select {
				case cancelCh <- struct{}{}:
				default:
				}
				return map[string]any{}, nil
			case "turn/start":
				turnCount++
				n := turnCount
				var p struct {
					Input []struct {
						Text string `json:"text"`
					} `json:"input"`
				}
				_ = json.Unmarshal(params, &p)
				promptText := ""
				if len(p.Input) > 0 {
					promptText = p.Input[0].Text
				}
				turnID := fmt.Sprintf("turn_%d", n)
				go func() {
					if strings.Contains(promptText, "hang until interrupted") {
						_ = os.WriteFile("waiting-for-interrupt", nil, 0600)
						<-cancelCh
						_ = conn.Notify("turn/completed", map[string]any{
							"turn": map[string]any{"id": turnID, "status": "interrupted"},
						})
						return
					}
					if strings.Contains(promptText, "write-worktree-file") {
						_ = os.WriteFile("wt-created.txt", []byte("isolated-ok"), 0o644)
						_ = conn.Notify("item/agentMessage/delta", map[string]any{"delta": "wrote wt-created.txt"})
						_ = conn.Notify("turn/completed", map[string]any{
							"turn": map[string]any{"id": turnID, "status": "completed"},
						})
						return
					}
					if n == 1 {
						_ = conn.Notify("item/reasoning/summaryTextDelta", map[string]any{"delta": "Checking tests..."})
						_ = conn.Notify("item/started", map[string]any{
							"item": map[string]any{"id": "cmd_1", "type": "commandExecution", "command": "go test ./..."},
						})
						var dec struct {
							Decision string `json:"decision"`
						}
						_ = conn.Call(context.Background(), "item/commandExecution/requestApproval", map[string]any{
							"itemId":  "cmd_1",
							"command": []string{"go", "test", "./..."},
							"reason":  "Run unit tests",
						}, &dec)
						exitZero := 0
						_ = conn.Notify("item/completed", map[string]any{
							"item": map[string]any{
								"id":               "cmd_1",
								"type":             "commandExecution",
								"status":           "completed",
								"aggregatedOutput": "ok",
								"exitCode":         &exitZero,
							},
						})
						_ = conn.Notify("thread/tokenUsage/updated", map[string]any{
							"tokenUsage": map[string]any{
								"last": map[string]any{"inputTokens": 120, "outputTokens": 45, "cachedInputTokens": 30},
							},
						})
						_ = conn.Notify("item/agentMessage/delta", map[string]any{
							"delta": fmt.Sprintf("CODEX_TURN_1 decision=%s", dec.Decision),
						})
					} else {
						_ = conn.Notify("item/agentMessage/delta", map[string]any{
							"delta": fmt.Sprintf("CODEX_TURN_2 thread=%s", threadID),
						})
					}
					_ = conn.Notify("turn/completed", map[string]any{
						"turn": map[string]any{"id": turnID, "status": "completed"},
					})
				}()
				return map[string]any{"turn": map[string]any{"id": turnID}}, nil
			}
			return nil, jsonrpc.ErrMethodNotFound
		},
	})
	_ = conn.Serve(context.Background())
}

func runFakeClaudeCLI(args []string) {
	// Verify required official flags.
	joined := " " + strings.Join(args, " ") + " "
	for _, flag := range []string{" -p ", " --input-format stream-json ", " --output-format stream-json ", " --permission-prompt-tool stdio "} {
		if !strings.Contains(joined, flag) {
			fmt.Fprintf(os.Stderr, "missing required claude flag %q in %v\n", flag, args)
			os.Exit(2)
		}
	}
	planFlag := strings.Contains(joined, " --permission-mode plan ")
	emit := func(v any) {
		b, _ := json.Marshal(v)
		os.Stdout.Write(append(b, '\n'))
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	ctrlRespCh := make(chan string, 4)

	var lines = make(chan []byte, 16)
	go func() {
		defer close(lines)
		for sc.Scan() {
			b := bytes.TrimSpace(sc.Bytes())
			if len(b) == 0 {
				continue
			}
			var head struct {
				Type     string `json:"type"`
				Response struct {
					Response struct {
						Behavior string `json:"behavior"`
					} `json:"response"`
				} `json:"response"`
			}
			if json.Unmarshal(b, &head) == nil && head.Type == "control_response" {
				ctrlRespCh <- head.Response.Response.Behavior
				continue
			}
			lines <- append([]byte(nil), b...)
		}
	}()

	for line := range lines {
		var env struct {
			Type    string `json:"type"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &env) != nil || env.Type != "user" {
			continue
		}
		promptText := env.Message.Content
		if strings.Contains(promptText, "simulate-auth-expired") {
			emit(map[string]any{
				"type":     "result",
				"subtype":  "error_during_execution",
				"is_error": true,
				"result":   "Not logged in · Please run `claude` as dev@secret.org at https://console.anthropic.com/login",
			})
			continue
		}

		if planFlag || strings.Contains(promptText, "read-only") {
			emit(map[string]any{
				"type":       "control_request",
				"request_id": "req_ro_1",
				"request": map[string]any{
					"subtype":     "can_use_tool",
					"tool_name":   "Write",
					"tool_use_id": "tu_write_1",
					"input":       map[string]any{"file_path": "blocked.txt", "content": "nope"},
				},
			})
			beh := <-ctrlRespCh
			txt := fmt.Sprintf("CLAUDE_READONLY_DENIED behavior=%s", beh)
			emit(map[string]any{
				"type": "stream_event",
				"event": map[string]any{
					"type":  "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": txt},
				},
			})
			emit(map[string]any{
				"type":     "result",
				"subtype":  "success",
				"is_error": false,
				"result":   txt,
				"usage":    map[string]any{"input_tokens": 50, "output_tokens": 12},
			})
			continue
		}

		// Normal interactive turn: stream thinking, tool_use + can_use_tool, tool_result, text_delta, result.
		emit(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "thinking_delta", "thinking": "Preparing bash command..."},
			},
		})
		emit(map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"content": []map[string]any{
					{"type": "tool_use", "id": "tu_bash_1", "name": "Bash", "input": map[string]any{"command": "echo claude-ok"}},
				},
			},
		})
		emit(map[string]any{
			"type":       "control_request",
			"request_id": "req_1",
			"request": map[string]any{
				"subtype":     "can_use_tool",
				"tool_name":   "Bash",
				"tool_use_id": "tu_bash_1",
				"input":       map[string]any{"command": "echo claude-ok"},
			},
		})
		beh := <-ctrlRespCh
		emit(map[string]any{
			"type": "user",
			"message": map[string]any{
				"content": []map[string]any{
					{"type": "tool_result", "tool_use_id": "tu_bash_1", "content": "claude-ok"},
				},
			},
		})
		reply := fmt.Sprintf("CLAUDE_FAKE_OK behavior=%s", beh)
		emit(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"delta": map[string]any{"type": "text_delta", "text": reply},
			},
		})
		emit(map[string]any{
			"type":     "result",
			"subtype":  "success",
			"is_error": false,
			"result":   reply,
			"usage":    map[string]any{"input_tokens": 210, "output_tokens": 64},
		})
	}
}

func TestApprovalAndIdentityBoundaries(t *testing.T) {
	opts := []acpPermOption{{OptionID: "all", Kind: "allow_always"}}
	for _, kind := range []string{"reject_once", "allow_once"} {
		if pickACPOption(opts, kind) != "" {
			t.Fatalf("missing %q silently escalated to allow_always", kind)
		}
	}
	if _, cat := mapACPTool("other", "read or write something"); cat == "read" || cat == "write" {
		t.Fatal("untrusted title determined approval")
	}
	if sb, ap := codexPolicyForMode(agent.ModeAsk); sb != "read-only" || ap != "on-request" {
		t.Fatal(sb, ap)
	}
	p := new(codexPeer)
	res, err := p.onRequest(context.Background(), "item/permissions/requestApproval", nil)
	data, _ := json.Marshal(res)
	if err != nil || string(data) != `{"permissions":{},"scope":"turn"}` {
		t.Fatal(string(data), err)
	}
	t.Setenv("SSH_AUTH_SOCK", "/private/agent.sock")
	t.Setenv("HTTPS_PROXY", "http://someone:secret@localhost:9090")
	for _, v := range cleanEnv(nil) {
		if strings.HasPrefix(v, "SSH_AUTH_SOCK=") || strings.Contains(v, "someone:secret") {
			t.Fatal("child inherited sensitive environment")
		}
	}
	msg := scrubToolDiagnostic("owner@example.org https://auth.example.org/device?code=CANARY")
	if strings.Contains(msg, "@") || strings.Contains(msg, "CANARY") {
		t.Fatal("leaked account data")
	}
	if strings.Contains(formatProcessError(AgentInfo{}, errors.New("bad"), "device code CANARY").Error(), "CANARY") {
		t.Fatal("stderr escaped")
	}
}

func TestACPRejectsWrongSessionAndLinkedPaths(t *testing.T) {
	rig := newTestRig(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := rig.agents.Create(agent.Spec{Name: "Guard", SharedWorkspace: dir, Mode: agent.ModeSandbox, LocalAgent: agent.LocalAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	sink := newTurnSink(rig.h.Root(), rig.h.Root(), a, ss, agent.Input{}, agent.LocalAntigravity)
	p := &agyPeer{sessionID: "current", curCtx: context.Background(), curSink: sink}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "future"), filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sid, path string }{
		{"stale", "wrong.txt"}, {"current", "link/missing/sub/file"}, {"current", "dangling"}, {"current", ".git/config"}, {"current", ".codex/auth.json"}, {"current", ".agents/hooks.json"},
	} {
		raw, _ := json.Marshal(acpWriteParams{SessionID: tc.sid, Path: tc.path, Content: "blocked"})
		if _, err := p.onRequest(context.Background(), "fs/write_text_file", raw); err == nil {
			t.Errorf("allowed %+v", tc)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Fatal("created files outside workspace")
	}
	if err := os.WriteFile(filepath.Join(outside, "old"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, "old"), filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := sink.writeFile(context.Background(), dir, "hardlink", "changed"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "old")); string(b) != "original" {
		t.Fatal("hardlink changed outside file")
	}
}

func TestDefaultLocalTurnWritesInProject(t *testing.T) {
	rig := newTestRig(t)
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	repo, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Even a repository without a first commit must be usable. Exercise both
	// a persistent CLI driver and a local driver selected for just one turn.
	for _, driver := range []string{agent.LocalCodex, ""} {
		a, err := rig.agents.Create(agent.Spec{Name: "Writer-" + driver, LocalAgent: driver})
		if err != nil {
			t.Fatal(err)
		}
		if err := rig.gitSvc.BindAgent(context.Background(), a, repo, ""); err != nil {
			t.Fatal(err)
		}
		ss, err := a.Session()
		if err != nil {
			t.Fatal(err)
		}
		in := agent.Input{Text: "write-worktree-file", OwnerConfirmed: true}
		if _, err := rig.svc.RunTurn(context.Background(), rig.h.Root(), a, ss, in, agent.LocalCodex); err != nil {
			t.Fatal(err)
		}
		if spec := a.Spec(); a.Workspace() != repo || spec.WorktreeID != "" || spec.WorktreeBranch != "" {
			t.Fatalf("default local turn changed checkout: %+v", spec)
		}
		if err := os.Remove(filepath.Join(repo, "wt-created.txt")); err != nil {
			t.Fatalf("fake CLI did not write to the selected checkout: %v", err)
		}
	}
	if got := rig.gitSvc.Worktrees("", true); len(got) != 0 {
		t.Fatalf("unexpected worktrees: %+v", got)
	}
}

func TestIsolationFailurePreservesBinding(t *testing.T) {
	rig := newTestRig(t)
	a, err := rig.agents.Create(agent.Spec{Name: "Writer", LocalAgent: agent.LocalCodex})
	if err != nil {
		t.Fatal(err)
	}
	before := a.Workspace()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", dir)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := rig.gitSvc.BindAgent(context.Background(), a, dir, agent.WorktreeIsolated); err == nil {
		t.Fatal("unborn HEAD silently downgraded isolation")
	}
	if a.Workspace() != before || a.OriginProjectDir() != "" {
		t.Fatal("failed binding changed active workspace")
	}
	if err := rig.gitSvc.BindAgent(context.Background(), a, dir, agent.WorktreeShared); err != nil {
		t.Fatal(err)
	}
}

func TestDisableDuringApproval(t *testing.T) {
	rig := newTestRig(t)
	a, err := rig.agents.Create(agent.Spec{Name: "Disable", Mode: agent.ModeAsk, LocalAgent: agent.LocalCodex})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enqueue(agent.Input{Text: "first codex turn", OwnerConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	waitForPendingApproval(t, rig.inbox)
	off := false
	if _, err := rig.svc.Update(agent.LocalCodex, nil, &off); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("disabled agent did not stop")
	}
	if len(rig.inbox.Pending()) != 0 {
		t.Fatal("approval survived revocation")
	}
}

func TestPromptReplayStaysWithCompletedDriver(t *testing.T) {
	rig := newTestRig(t)
	a, err := rig.agents.Create(agent.Spec{Name: "Replay", LocalAgent: agent.LocalCodex})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	for _, tc := range []struct{ id, driver, status string }{
		{"codex_history", agent.LocalCodex, "completed"},
		{"private_history", agent.LocalAntigravity, "completed"},
		{"incomplete_history", agent.LocalCodex, "failed"},
	} {
		ref := llm.ModelRef{Provider: "local", Model: tc.driver}
		_, _ = ss.Append(session.TypeUserMessage, "", session.UserMessage{InputID: tc.id, Text: tc.id})
		_, _ = ss.Append(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: tc.id, Model: ref})
		_, _ = ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Model: ref, Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "text", Text: "answer_" + tc.id}}}})
		_, _ = ss.Append(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{InputID: tc.id, Status: tc.status})
	}
	got := buildTurnPrompt(a, ss.Events(), ss.LastSeq()+1, 0, true, agent.Input{ID: "current", Text: "now"}, agent.LocalCodex)
	if !strings.Contains(got, "answer_codex_history") || strings.Contains(got, "private_history") || strings.Contains(got, "incomplete_history") {
		t.Fatalf("unexpected replay: %s", got)
	}
}

func TestCodexFiltersUnrelatedEvents(t *testing.T) {
	p := &codexPeer{threadID: "main"}
	for _, event := range []string{`{"threadId":"child"}`, `{"threadId":"main","turnId":"stale"}`, `{"turn":{"id":"stale"}}`} {
		if p.matchesTurn(json.RawMessage(event), "current") {
			t.Fatalf("accepted %s", event)
		}
	}
	if !p.matchesTurn(json.RawMessage(`{"threadId":"main","turn":{"id":"current"}}`), "current") {
		t.Fatal("ignored current turn")
	}
}

func TestTopicLocalHistory(t *testing.T) {
	r := newTestRig(t)
	a, err := r.agents.Create(agent.Spec{Name: "Codex", LocalAgent: agent.LocalCodex})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := r.agents.Sessions().Create(session.Meta{Kind: "channel", Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	ref := llm.ModelRef{Provider: "local", Model: agent.LocalCodex}
	var root int64
	for _, id := range []string{"project-one", "project-two"} {
		e, _ := ss.Append(session.TypeUserMessage, "", session.UserMessage{To: a.ID(), Topic: true, Inputs: map[string]string{a.ID(): id}, Text: "question-" + id})
		if root == 0 {
			root = e.Seq
		}
		ss.Append(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: id, Thread: e.Seq, Model: ref})
		ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Model: ref, Message: llm.TextMessage(llm.RoleAssistant, "answer-"+id)})
		ss.Append(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{InputID: id, Status: "completed"})
	}
	e, _ := ss.Append(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "follow", Thread: root, Model: ref})

	got := buildTurnPrompt(a, ss.Events(), e.Seq, 0, true, agent.Input{ID: "follow", Text: "继续", Thread: root}, agent.LocalCodex)
	if !strings.Contains(got, "question-project-one") || !strings.Contains(got, "answer-project-one") || strings.Contains(got, "project-two") {
		t.Fatal(got)
	}
}

func TestTopicWarmPeerDelta(t *testing.T) {
	r := newTestRig(t)
	a, err := r.agents.Create(agent.Spec{Name: "Codex", LocalAgent: agent.LocalCodex})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := r.agents.Sessions().Create(session.Meta{Kind: "channel", Agents: []string{a.ID(), "b", "c"}})
	root, _ := ss.Append(session.TypeAssistantMessage, "b", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "manual root")})
	ss.Append(session.TypeTurnStart, "b", agentloop.TurnStart{Thread: root.Seq})
	seen, _ := ss.Append(session.TypeTurnStart, "c", agentloop.TurnStart{Thread: 100})
	ss.Append(session.TypeAssistantMessage, "b", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "relevant answer")})
	ss.Append(session.TypeAssistantMessage, "c", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "unrelated")})
	in := agent.Input{ID: "follow", Text: "continue", Thread: root.Seq}
	got := buildTurnPrompt(a, ss.Events(), ss.LastSeq()+1, seen.Seq, false, in, agent.LocalCodex)
	if !strings.Contains(got, "relevant answer") || strings.Contains(got, "unrelated") {
		t.Fatal(got)
	}
	got = buildTurnPrompt(a, ss.Events(), ss.LastSeq()+1, 0, true, in, agent.LocalCodex)
	if !strings.Contains(got, "manual root") || strings.Contains(got, "unrelated") {
		t.Fatal(got)
	}
}
