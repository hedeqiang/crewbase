//go:build windows

package terminal

import (
	"io"
	"os"
	"os/exec"
)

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
