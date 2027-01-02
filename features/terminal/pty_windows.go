//go:build windows

package terminal

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	pty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

type winPTY struct {
	pty        pty.Pty
	cmd        *pty.Cmd
	mu         sync.Mutex
	conClosed  bool
	pipeClosed bool
	done       chan struct{}
	waitErr    error
	closeConFn func(windows.Handle)
}

type winPipeProc struct {
	done  chan error
	cmd   *exec.Cmd
	stdin io.WriteCloser
	outR  *io.PipeReader
	outW  *io.PipeWriter
}

func defaultShell() string {
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func startProcess(cwd string, cols, rows int) (Process, string, error) {
	sh := defaultShell()
	cmd := exec.Command(sh)
	if cwd != "" {
		cmd.Dir = cwd
	}
	return startCommand(cmd, cols, rows)
}

func startCommand(cmd *exec.Cmd, cols, rows int) (Process, string, error) {
	sh := cmd.Path
	if sh == "" && len(cmd.Args) > 0 {
		sh = cmd.Args[0]
	}
	var args []string
	if len(cmd.Args) > 1 {
		args = cmd.Args[1:]
	}

	p, err := pty.New()
	if err != nil {
		// Graceful fallback for older Windows builds without ConPTY support.
		return startPipeCommand(cmd)
	}
	_ = p.Resize(clamp(cols, 20, 400), clamp(rows, 8, 200))

	pcmd := p.Command(sh, args...)
	pcmd.Dir = cmd.Dir
	pcmd.Env = mergeWinTerminalEnv(cmd.Env)
	pcmd.SysProcAttr = cmd.SysProcAttr
	if err := pcmd.Start(); err != nil {
		_ = p.Close()
		return nil, sh, err
	}
	return newWinPTY(p, pcmd, pcmd.Wait), sh, nil
}

// newWinPTY starts a background waiter goroutine so that when the attached
// child exits naturally, only the ConPTY pseudo-console handle is closed first
// (allowing conhost.exe to flush buffered output and close its write end of
// outPipe so readLoop drains all trailing bytes until EOF before pipes close).
func newWinPTY(p pty.Pty, cmd *pty.Cmd, waitFn func() error) *winPTY {
	wp := &winPTY{
		pty:        p,
		cmd:        cmd,
		done:       make(chan struct{}),
		closeConFn: windows.ClosePseudoConsole,
	}
	go func() {
		if waitFn != nil {
			wp.waitErr = waitFn()
		}
		close(wp.done)
		// Child already exited; release the pseudo-console handle without
		// closing outPipe so buffered trailing output drains cleanly to EOF.
		_ = wp.releaseConsole()
	}()
	return wp
}

func mergeWinTerminalEnv(base []string) []string {
	var env []string
	if base != nil {
		env = append(env, base...)
	} else {
		env = append(env, os.Environ()...)
	}
	hasTerm, hasColor := false, false
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			switch strings.ToUpper(k) {
			case "TERM":
				hasTerm = true
			case "COLORTERM":
				hasColor = true
			}
		}
	}
	if !hasTerm {
		env = append(env, "TERM=xterm-256color")
	}
	if !hasColor {
		env = append(env, "COLORTERM=truecolor")
	}
	return env
}

func (w *winPTY) Read(p []byte) (int, error)  { return w.pty.Read(p) }
func (w *winPTY) Write(p []byte) (int, error) { return w.pty.Write(p) }

// Resize holds w.mu across the entire ResizePseudoConsole call so it cannot
// race with Close() and touch a closed HPCON handle.
func (w *winPTY) Resize(cols, rows int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conClosed || w.pipeClosed {
		return nil
	}
	return w.pty.Resize(clamp(cols, 20, 400), clamp(rows, 8, 200))
}

func (w *winPTY) PID() int {
	if w.cmd != nil && w.cmd.Process != nil {
		return w.cmd.Process.Pid
	}
	return 0
}

func (w *winPTY) Wait() error {
	<-w.done
	return w.waitErr
}

// releaseConsole closes only the HPCON handle on natural child exit so
// outPipe remains open for readLoop to drain trailing output to EOF.
// For non-ConPty implementations (e.g. fakes without an HPCON handle), it
// falls back to closing the pty immediately so Read unblocks.
func (w *winPTY) releaseConsole() error {
	w.mu.Lock()
	if w.conClosed || w.pipeClosed {
		w.mu.Unlock()
		return nil
	}
	if cp, ok := w.pty.(pty.ConPty); ok {
		if h := windows.Handle(cp.Fd()); h != 0 {
			w.conClosed = true
			fn := w.closeConFn
			if fn == nil {
				fn = windows.ClosePseudoConsole
			}
			w.mu.Unlock()
			fn(h)
			return nil
		}
	}
	w.conClosed = true
	w.pipeClosed = true
	err := w.pty.Close()
	w.mu.Unlock()
	return err
}

func (w *winPTY) Close() error {
	return w.closePTY(true)
}

func (w *winPTY) closePTY(kill bool) error {
	w.mu.Lock()
	if w.pipeClosed {
		w.mu.Unlock()
		return nil
	}
	w.pipeClosed = true
	if kill && w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	var err error
	if w.conClosed {
		if cp, ok := w.pty.(pty.ConPty); ok {
			var inErr, outErr error
			if ip := cp.InputPipe(); ip != nil {
				inErr = ip.Close()
			}
			if op := cp.OutputPipe(); op != nil {
				outErr = op.Close()
			}
			err = errors.Join(inErr, outErr)
		}
	} else {
		w.conClosed = true
		err = w.pty.Close()
	}
	w.mu.Unlock()
	return err
}

func startPipeCommand(cmd *exec.Cmd) (Process, string, error) {
	sh := cmd.Path
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, sh, err
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, sh, err
	}
	proc := &winPipeProc{cmd: cmd, stdin: stdin, outR: pr, outW: pw, done: make(chan error, 1)}
	go func() { proc.done <- cmd.Wait(); _ = pw.Close() }()
	return proc, sh, nil
}

func (w *winPipeProc) Read(p []byte) (int, error)  { return w.outR.Read(p) }
func (w *winPipeProc) Write(p []byte) (int, error) { return w.stdin.Write(p) }
func (w *winPipeProc) Resize(_, _ int) error       { return nil }

func (w *winPipeProc) PID() int {
	if w.cmd != nil && w.cmd.Process != nil {
		return w.cmd.Process.Pid
	}
	return 0
}

func (w *winPipeProc) Wait() error {
	return <-w.done
}

func (w *winPipeProc) Close() error {
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	_ = w.stdin.Close()
	_ = w.outW.Close()
	return w.outR.Close()
}

var (
	_ Process            = (*winPTY)(nil)
	_ io.ReadWriteCloser = (*winPTY)(nil)
	_ Process            = (*winPipeProc)(nil)
)
