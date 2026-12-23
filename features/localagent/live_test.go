package localagent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// TestLiveAntigravityAndCodexE2E verifies end-to-end execution against the real
// installed `agy` (Antigravity) and `codex` binaries on this host inside
// isolated temporary Git worktrees.
//
// HARD CONSTRAINT: This test explicitly blocks and NEVER touches `claude`
// (Claude Code) on the host machine.
func TestLiveAntigravityAndCodexE2E(t *testing.T) {
	if os.Getenv("CREWBASE_LIVE_LOCALAGENT") != "1" {
		t.Skip("skipping live local agent E2E test (set CREWBASE_LIVE_LOCALAGENT=1 to run)")
	}

	root := t.TempDir()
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
	// Hard block `claude` binary lookup in live tests per user constraint.
	svc.cfg.mu.Lock()
	svc.cfg.lookPath = func(binary string) (string, error) {
		if binary == "claude" {
			return "", exec.ErrNotFound
		}
		return passiveLookPath(binary)
	}
	svc.cfg.mu.Unlock()
	off := false
	_, _ = svc.Update(agent.LocalClaudeCode, nil, &off)

	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	inbox := kernel.Use[*approval.Inbox](r, approval.InboxKey)
	gitSvc := kernel.Use[*git.Service](r, git.ServiceKey)

	makeTempRepo := func(t *testing.T, name string) string {
		t.Helper()
		repo := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit := func(args ...string) {
			c := exec.Command("git", append([]string{"-c", "user.name=LiveTest", "-c", "user.email=live@local", "-c", "init.defaultBranch=main"}, args...)...)
			c.Dir = repo
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v (%s)", args, err, out)
			}
		}
		runGit("init", "-q")
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Temp Live Test Repo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "-A")
		runGit("commit", "-q", "-m", "initial commit")
		if resolved, err := filepath.EvalSymlinks(repo); err == nil {
			repo = resolved
		}
		return repo
	}

	runLiveEngine := func(t *testing.T, localID, expectedToken string) {
		if localID == agent.LocalClaudeCode {
			t.Fatal("FORBIDDEN: live test must never invoke claude-code")
		}
		info, ok := svc.Get(localID)
		if !ok {
			t.Fatalf("unknown local agent %s", localID)
		}
		if !info.Installed || info.Path == "" {
			t.Skipf("%s binary (%s) is not installed on this host; skipping live subtest", info.Name, info.Binary)
		}
		t.Logf("Detected %s at %s", info.Name, info.Path)

		repo := makeTempRepo(t, "repo-"+localID)
		a, err := agents.Create(agent.Spec{
			Name:       "Live-" + localID,
			Mode:       agent.ModeSandbox,
			LocalAgent: localID,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if err := gitSvc.BindAgent(ctx, a, repo, agent.WorktreeIsolated); err != nil {
			t.Fatal(err)
		}
		spec := a.Spec()
		if spec.WorktreeID == "" || a.Workspace() == repo {
			t.Fatalf("expected isolated worktree for %s, got ws=%s spec=%+v", localID, a.Workspace(), spec)
		}
		t.Logf("Bound %s to isolated worktree %s (branch %s)", localID, a.Workspace(), spec.WorktreeBranch)

		// A ping never needs tools. Do not grant permissions or print CLI payloads.
		stopApprover := make(chan struct{})
		defer close(stopApprover)
		go func() {
			for {
				select {
				case <-stopApprover:
					return
				case <-time.After(50 * time.Millisecond):
					for _, req := range inbox.Pending() {
						if req.Agent == a.ID() {
							inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected})
						}
					}
				}
			}
		}()

		promptText := "Do not run any tools or modify files. Reply with ONLY the exact token " + expectedToken + " and nothing else."
		if _, err := a.Enqueue(agent.Input{
			Text:           promptText,
			OwnerConfirmed: true,
		}); err != nil {
			t.Fatal(err)
		}

		if !agentloop.WaitIdle(a, 90*time.Second) {
			st, det := a.Status()
			a.Stop()
			t.Fatalf("%s live turn timed out after 90s: status=%s detail=%s", localID, st, det)
		}

		st, det := a.Status()
		if st == agent.StatusFailed {
			if strings.Contains(det, "尚未登录") {
				t.Skipf("%s requires external login", localID)
				return
			}
			t.Fatalf("%s live turn failed: %s", localID, det)
		}

		ss, err := a.Session()
		if err != nil {
			t.Fatal(err)
		}
		m, txt := lastAssistantMsg(t, ss)
		t.Logf("%s live reply (%s/%s, in=%d out=%d)", localID, m.Model.Provider, m.Model.Model, m.Usage.InputTokens, m.Usage.OutputTokens)
		if strings.TrimSpace(txt) != expectedToken {
			t.Fatalf("unexpected reply from %s", localID)
		}
	}

	t.Run("Antigravity_ACP_Live", func(t *testing.T) {
		runLiveEngine(t, agent.LocalAntigravity, "AGY_LIVE_PONG_42")
	})

	runWrite := func(t *testing.T, localID string) {
		if localID != agent.LocalAntigravity && localID != agent.LocalCodex {
			t.Fatal("unsupported test driver")
		}
		info, ok := svc.Get(localID)
		if !ok || !info.Installed || info.Path == "" {
			t.Skip("CLI not installed on host")
		}
		repo := makeTempRepo(t, "repo-"+localID+"-write")
		a, err := agents.Create(agent.Spec{
			Name:       "Live-" + localID + "-Writer",
			Mode:       agent.ModeSandbox,
			LocalAgent: localID,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := gitSvc.BindAgent(context.Background(), a, repo, agent.WorktreeIsolated); err != nil {
			t.Fatal(err)
		}
		wtDir := a.Workspace()
		if wtDir == repo || a.Spec().WorktreeID == "" {
			t.Fatalf("expected isolated worktree != %s, got %s", repo, wtDir)
		}

		// Sandbox-local file edits can proceed. No broad approval is
		// appropriate for this test, including shell or network access.
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(100 * time.Millisecond):
					for _, req := range inbox.Pending() {
						if req.Agent == a.ID() {
							inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected})
						}
					}
				}
			}
		}()
		if _, err := a.Enqueue(agent.Input{
			Text:           "Use the file editing tool only. Do not run commands. Create a file named hello_worktree.txt in the current working directory containing the exact text WORKTREE_ISOLATED_OK and then reply DONE.",
			OwnerConfirmed: true,
		}); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(a, 120*time.Second) {
			st, det := a.Status()
			a.Stop()
			t.Fatalf("CLI worktree write timed out: %s (%s)", st, det)
		}
		if st, det := a.Status(); st == agent.StatusFailed {
			t.Fatalf("CLI worktree write failed: %s", det)
		}
		got, err := os.ReadFile(filepath.Join(wtDir, "hello_worktree.txt"))
		if err != nil {
			t.Fatalf("expected hello_worktree.txt inside isolated worktree %s: %v", wtDir, err)
		}
		if strings.TrimSpace(string(got)) != "WORKTREE_ISOLATED_OK" {
			t.Fatal("unexpected hello_worktree.txt content")
		}
		if _, err := os.Stat(filepath.Join(repo, "hello_worktree.txt")); !os.IsNotExist(err) {
			t.Fatal("original git repository checkout MUST remain clean while worktree was modified")
		}
		t.Logf("Verified isolated worktree write in %s (branch %s); original repo %s untouched", wtDir, a.Spec().WorktreeBranch, repo)
	}
	t.Run("Antigravity_ACP_Live_WorktreeWrite", func(t *testing.T) { runWrite(t, agent.LocalAntigravity) })
	t.Run("Codex_AppServer_Live_WorktreeWrite", func(t *testing.T) { runWrite(t, agent.LocalCodex) })
	t.Run("Codex_AppServer_Live", func(t *testing.T) {
		runLiveEngine(t, agent.LocalCodex, "CODEX_LIVE_PONG_42")
	})
}
