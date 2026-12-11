package kernel

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func fastBackoff(t *testing.T) {
	t.Helper()
	oldMin, oldMax := goLoopMinBackoff, goLoopMaxBackoff
	goLoopMinBackoff, goLoopMaxBackoff = time.Millisecond, 4*time.Millisecond
	t.Cleanup(func() { goLoopMinBackoff, goLoopMaxBackoff = oldMin, oldMax })
}

func TestGoPanicLogsStack(t *testing.T) {
	var buf syncBuf
	h := NewHost(slog.New(slog.NewTextHandler(&buf, nil)))
	done := make(chan struct{})
	h.Root().Go(func(context.Context) {
		defer close(done)
		panic("kaboom")
	})
	<-done
	h.Close()
	out := buf.String()
	if !strings.Contains(out, "kaboom") || !strings.Contains(out, "goroutine") || !strings.Contains(out, "goloop_test.go") {
		t.Fatalf("panic log lacks the stack: %s", out)
	}
}

func TestGoLoopRestartsAfterPanicAndError(t *testing.T) {
	fastBackoff(t)
	var buf syncBuf
	h := NewHost(slog.New(slog.NewTextHandler(&buf, nil)))
	defer h.Close()
	var runs atomic.Int32
	finished := make(chan struct{})
	h.Root().GoLoop("indexer", func(ctx context.Context) error {
		switch runs.Add(1) {
		case 1:
			panic("first run explodes")
		case 2:
			return errors.New("second run fails")
		}
		close(finished)
		return nil // clean exit ends the loop
	})
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("worker was not restarted")
	}
	time.Sleep(20 * time.Millisecond)
	if n := runs.Load(); n != 3 {
		t.Fatalf("runs = %d, want 3 (nil return must stop the loop)", n)
	}
	out := buf.String()
	if strings.Count(out, "worker failed; restarting") != 2 || !strings.Contains(out, "first run explodes") ||
		!strings.Contains(out, "second run fails") || !strings.Contains(out, "name=indexer") || !strings.Contains(out, "stack=") {
		t.Fatalf("restarts not logged: %s", out)
	}
}

func TestGoLoopStopsOnDispose(t *testing.T) {
	fastBackoff(t)
	goLoopMinBackoff = time.Hour // a pending restart must not block dispose
	goLoopMaxBackoff = time.Hour
	h := NewHost(nil)
	c := h.Root().Fork("")
	failed := make(chan struct{})
	var runs atomic.Int32
	c.GoLoop("w", func(ctx context.Context) error {
		if runs.Add(1) == 1 {
			close(failed)
			return errors.New("fail")
		}
		return nil
	})
	<-failed
	done := make(chan struct{})
	go func() { c.Dispose(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("dispose waited for the backoff")
	}
	if runs.Load() != 1 {
		t.Fatal("restarted after dispose")
	}
	h.Close()

	// a worker that exits because the context was cancelled is not restarted
	h2 := NewHost(nil)
	var runs2 atomic.Int32
	started := make(chan struct{})
	h2.Root().GoLoop("w2", func(ctx context.Context) error {
		runs2.Add(1)
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	<-started
	h2.Close()
	if runs2.Load() != 1 {
		t.Fatal("restarted on shutdown")
	}
}

func TestSupervisedRestartsOnlyAfterPanic(t *testing.T) {
	fastBackoff(t)
	h := NewHost(nil)
	defer h.Close()
	var runs atomic.Int32
	finished := make(chan struct{})
	h.Root().GoLoop("supervised", Supervised(func(ctx context.Context) {
		if runs.Add(1) == 1 {
			panic("boom")
		}
		close(finished) // a plain return ends the loop
	}))
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("worker was not restarted after the panic")
	}
	time.Sleep(20 * time.Millisecond)
	if n := runs.Load(); n != 2 {
		t.Fatalf("runs = %d, want 2", n)
	}
}
