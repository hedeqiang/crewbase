//go:build !windows

package sshwork

import (
	"context"
	"encoding/json"
	"os"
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
