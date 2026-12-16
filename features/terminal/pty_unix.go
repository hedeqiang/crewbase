//go:build !windows

package terminal

import (
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/creack/pty"
)

type unixPTY struct {
	ptmx *os.File
	cmd  *exec.Cmd
}

func defaultShell() string {
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	for _, cand := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return "/bin/sh"
}

func startProcess(cwd string, cols, rows int) (ptyProc, string, error) {
	sh := defaultShell()
	cmd := exec.Command(sh, "-i")
	if cwd != "" {
		cmd.Dir = cwd
	}
	return startCommand(cmd, cols, rows)
}

func startCommand(cmd *exec.Cmd, cols, rows int) (ptyProc, string, error) {
	sh := cmd.Path
	env := append([]string(nil), os.Environ()...)
	hasLang := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "LANG=") || strings.HasPrefix(kv, "LC_ALL=") {
			hasLang = true
			break
		}
	}
	if !hasLang {
		env = append(env, "LANG=en_US.UTF-8")
	}
	cmd.Env = append(env,
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"CLICOLOR=1",
	)
	sz := &pty.Winsize{
		Rows: uint16(clamp(rows, 8, 200)),
		Cols: uint16(clamp(cols, 20, 400)),
	}
	ptmx, err := pty.StartWithSize(cmd, sz)
	if err != nil {
		return nil, sh, err
	}
	return &unixPTY{ptmx: ptmx, cmd: cmd}, sh, nil
}

func (u *unixPTY) Read(p []byte) (int, error)  { return u.ptmx.Read(p) }
func (u *unixPTY) Write(p []byte) (int, error) { return u.ptmx.Write(p) }

func (u *unixPTY) Resize(cols, rows int) error {
	return pty.Setsize(u.ptmx, &pty.Winsize{
		Rows: uint16(clamp(rows, 8, 200)),
		Cols: uint16(clamp(cols, 20, 400)),
	})
}

func (u *unixPTY) PID() int {
	if u.cmd != nil && u.cmd.Process != nil {
		return u.cmd.Process.Pid
	}
	return 0
}

func (u *unixPTY) Wait() error {
	if u.cmd == nil {
		return nil
	}
	return u.cmd.Wait()
}

func (u *unixPTY) Close() error {
	if u.cmd != nil && u.cmd.Process != nil {
		_ = u.cmd.Process.Kill()
	}
	return u.ptmx.Close()
}

var _ io.ReadWriteCloser = (*unixPTY)(nil)
