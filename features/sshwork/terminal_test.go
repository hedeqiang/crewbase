//go:build !windows

package sshwork

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/terminal"
)

func TestSSHAgentPTY(t *testing.T) {
	// Run only the generated remote shell bootstrap in a temporary local PTY.
	root := t.TempDir()
	dir := filepath.Join(root, "project 'one'")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/bin/sh")
	if err := os.WriteFile(filepath.Join(root, "ssh"), []byte("#!/bin/sh\nfor arg do last=$arg; done\nexec /bin/sh -c \"$last\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	w := &workspace{Target: Target{ID: "binding", Address: "demo@host", Port: 2222, Dir: dir}, agent: "owner"}
	w.terminals = terminal.NewCommandService(w.shell)
	s := Service{work: map[string]*workspace{"session": w}}
	defer s.CloseMatching("", "")
	cmd, _, err := w.shell(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"-tt", "-e", "none", "2222", "StrictHostKeyChecking=yes", "ForwardAgent=no", "demo@host"} {
		if !slices.Contains(cmd.Args, arg) {
			t.Fatalf("missing %s", arg)
		}
	}
	if _, _, err = w.shell("../"); err == nil {
		t.Fatal("invalid directory accepted")
	}
	if _, _, err = s.Terminals("owner", "other", "binding", "."); err == nil {
		t.Fatal("other conversation attached")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	store, err := session.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := store.Create(session.Meta{ID: "session", Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(action, input string) string {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"command": input, "terminal": action, "wait_ms": 150})
		out, err := s.Execute(ctx, tools.Call{Agent: "owner", Session: ss, Remote: "binding", Name: "bash", Args: args})
		if err != nil || out.IsError {
			t.Fatal(err, out)
		}
		return out.Content
	}
	first := call("line", `read value; echo "ANSWER=$value"`)
	if strings.Contains(first, "ANSWER=914") {
		t.Fatal(first)
	}
	second := call("input", "914\r")
	for !strings.Contains(second, "ANSWER=914") && ctx.Err() == nil {
		second += call("read", "")
	}
	if !strings.Contains(second, "ANSWER=914") {
		t.Fatal(second)
	}
	if strings.Contains(call("read", ""), "ANSWER=914") {
		t.Fatal("duplicate agent output")
	}
	if w.terminals.Running("1") {
		t.Fatal("agent used human shell")
	}
	s.Disconnect("owner", "session", "binding")
	if w.terminals.Running("agent") {
		t.Fatal("terminal survived binding removal")
	}
}

// Exercise the actual remote shell bootstrap in local PTYs when tmux is installed.
func TestPersistentSSHReattach(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	root, err := os.MkdirTemp("/tmp", "crew-pty-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("TMUX_TMPDIR", root)
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	w := &workspace{Target: Target{Persistent: true, Dir: root}, scope: "test"}
	if w.mux("agent") == w.mux("1") {
		t.Fatal("agent shares the user's session")
	}
	defer func() { _ = exec.Command("sh", "-c", w.mux("agent")+" kill-session -t work").Run() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	run := func(command, output string, restore bool) string {
		t.Helper()
		pool := terminal.NewCommandService(func(cwd string) (*exec.Cmd, string, error) {
			cmd, marker, err := w.shellCommand("agent", cwd, false)
			return exec.Command("/bin/sh", "-c", cmd), marker, err
		})
		defer pool.CloseAll()
		if restore {
			w.restoring = "agent"
			if _, err := pool.Start("agent", root, 80, 24, false); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Interact(ctx, "agent", root, !restore, []byte(command+"\r"), 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		for {
			if b, err := os.ReadFile(filepath.Join(root, output)); err == nil && len(b) > 0 {
				return string(b)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	first := run("export MARK=ready; echo $$-$MARK > first", "first", false)
	second := run("echo $$-$MARK > second", "second", true)
	if first != second || !strings.Contains(first, "-ready") {
		t.Fatal("remote shell was replaced", first, second)
	}
}
