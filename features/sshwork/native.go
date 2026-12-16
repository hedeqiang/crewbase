package sshwork

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/hedeqiang/crewbase/features/terminal"
)

// Opening a channel has no cancellation API. Bound the wait and dispose of
// any late channel without interrupting other sessions on the connection.
func (w *workspace) channel(ctx context.Context) (*ssh.Session, error) {
	type result struct {
		s   *ssh.Session
		err error
	}
	ready := make(chan result)
	go func() {
		s, err := w.client.NewSession()
		select {
		case ready <- result{s, err}:
		case <-ctx.Done():
			if s != nil {
				_ = s.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ready:
		return r.s, r.err
	}
}

func (w *workspace) nativeFiles(ctx context.Context, fn func(*sftp.Client) error) error {
	s, err := w.channel(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	in, err := s.StdinPipe()
	if err != nil {
		return err
	}
	out, err := s.StdoutPipe()
	if err != nil {
		return err
	}
	if err = s.RequestSubsystem("sftp"); err != nil {
		return err
	}
	c, err := sftp.NewClientPipe(out, in)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(c)
}

type combinedOutput struct {
	sync.Mutex
	output
}

func (b *combinedOutput) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.output.Write(p)
}

func (w *workspace) nativeRun(ctx context.Context, command string) (Response, error) {
	var resp Response
	s, err := w.channel(ctx)
	if err != nil {
		return resp, err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	var buf combinedOutput
	s.Stdout, s.Stderr = &buf, &buf
	err = s.Run(command)
	if ctx.Err() != nil {
		return resp, ctx.Err()
	}
	if err != nil {
		var exit *ssh.ExitError
		if !errors.As(err, &exit) {
			return resp, err
		}
		resp.Code = exit.ExitStatus()
	}
	resp.Content = buf.String()
	if buf.truncated {
		resp.Content += "\n[output truncated]"
	}
	return resp, nil
}

type remotePTY struct {
	*io.PipeReader
	in      io.WriteCloser
	session *ssh.Session
	done    chan error
}

func (p *remotePTY) Write(data []byte) (int, error) { return p.in.Write(data) }
func (p *remotePTY) Resize(cols, rows int) error {
	return p.session.WindowChange(max(8, min(rows, 200)), max(20, min(cols, 400)))
}
func (p *remotePTY) PID() int    { return 0 }
func (p *remotePTY) Wait() error { return <-p.done }
func (p *remotePTY) Close() error {
	_ = p.PipeReader.Close()
	return p.session.Close()
}

func (w *workspace) nativeShell(slot, cwd string, cols, rows int, restart bool) (terminal.Process, string, string, error) {
	if !ValidTerminal(slot) {
		return nil, "", "", errors.New("invalid SSH terminal")
	}
	command, marker, err := w.shellCommand(slot, cwd, restart)
	if err != nil {
		return nil, "", "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := w.channel(ctx)
	if err != nil {
		return nil, "", "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	in, err := s.StdinPipe()
	if err == nil {
		err = s.RequestPty("xterm-256color", max(8, min(rows, 200)), max(20, min(cols, 400)), nil)
	}
	if err != nil {
		_ = s.Close()
		return nil, "", "", err
	}
	r, writer := io.Pipe()
	s.Stdout, s.Stderr = writer, writer
	if err = s.Start(command); err != nil {
		_ = s.Close()
		return nil, "", "", err
	}
	p := &remotePTY{PipeReader: r, in: in, session: s, done: make(chan error, 1)}
	go func() { p.done <- s.Wait(); _ = writer.Close() }()
	return p, "ssh", marker, nil
}
