//go:build windows

package terminal

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pty "github.com/aymanbagabas/go-pty"
)

type fakeWinPty struct {
	mu           sync.Mutex
	closed       bool
	closeCount   atomic.Int32
	resizeOnDead atomic.Bool
	r            *io.PipeReader
	w            *io.PipeWriter
}

func newFakeWinPty() *fakeWinPty {
	r, w := io.Pipe()
	return &fakeWinPty{r: r, w: w}
}

func (f *fakeWinPty) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fakeWinPty) Write(p []byte) (int, error) { return len(p), nil }
func (f *fakeWinPty) Name() string                { return "fake-windows-pty" }
func (f *fakeWinPty) Fd() uintptr                 { return 0 }
func (f *fakeWinPty) Command(name string, args ...string) *pty.Cmd {
	return &pty.Cmd{Path: name, Args: append([]string{name}, args...)}
}
func (f *fakeWinPty) CommandContext(_ context.Context, name string, args ...string) *pty.Cmd {
	return f.Command(name, args...)
}
func (f *fakeWinPty) Resize(_, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		f.resizeOnDead.Store(true)
		return errors.New("resize after close")
	}
	return nil
}
func (f *fakeWinPty) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.closeCount.Add(1)
	_ = f.w.Close()
	return f.r.Close()
}

func TestMergeWinTerminalEnv(t *testing.T) {
	got := mergeWinTerminalEnv([]string{"PATH=C:\\Windows"})
	if !slices.Contains(got, "TERM=xterm-256color") || !slices.Contains(got, "COLORTERM=truecolor") {
		t.Fatalf("expected TERM and COLORTERM defaults, got %v", got)
	}
	custom := mergeWinTerminalEnv([]string{"term=vt100", "COLORTERM=24bit"})
	if len(custom) != 2 {
		t.Fatalf("expected existing TERM/COLORTERM preserved, got %v", custom)
	}
}

func TestWinPTYNaturalExitUnblocksReadAndPreventsResizeAfterClose(t *testing.T) {
	fp := newFakeWinPty()
	exitCh := make(chan error, 1)
	wp := newWinPTY(fp, nil, func() error { return <-exitCh })

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 32)
		_, err := wp.Read(buf)
		readDone <- err
	}()

	var wg sync.WaitGroup
	stopResize := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopResize:
				return
			default:
				_ = wp.Resize(100, 40)
			}
		}
	}()

	// Simulate child process exiting naturally.
	wantErr := errors.New("exit 0")
	exitCh <- wantErr

	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("expected Read to unblock with EOF/error on natural exit")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read hung after child exited naturally")
	}

	close(stopResize)
	wg.Wait()

	if got := wp.Wait(); got != wantErr {
		t.Fatalf("Wait() = %v, want %v", got, wantErr)
	}
	// External Close after natural exit must be idempotent and safe.
	if err := wp.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if fp.closeCount.Load() != 1 {
		t.Fatalf("expected underlying pty.Close called once, got %d", fp.closeCount.Load())
	}
	if fp.resizeOnDead.Load() {
		t.Fatal("Resize raced with Close and touched a closed pseudo-console")
	}
}
