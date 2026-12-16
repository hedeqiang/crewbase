//go:build !windows

package terminal

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPersistentCommandSession(t *testing.T) {
	var starts atomic.Int32
	pool := NewCommandService(func(cwd string) (*exec.Cmd, string, error) {
		starts.Add(1)
		cmd := exec.Command("/bin/sh", "-c", `printf ready; exec /bin/sh -i`)
		cmd.Dir = cwd
		return cmd, "ready", nil
	})
	t.Cleanup(pool.CloseAll)
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Go(func() {
			ts, _, ch, err := pool.attach("one", cwd, 80, 24, false, false)
			if err != nil {
				t.Error(err)
				return
			}
			defer ts.unsubscribe(ch)
			if err = ts.waitReady(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if starts.Load() != 1 {
		t.Fatal("concurrent attaches spawned multiple shells")
	}
	old := pool.Live()["one"].PID
	if old == 0 {
		t.Fatal("missing live pid")
	}
	if err := pool.Write("one", []byte("export DEMO=731\r")); err != nil {
		t.Fatal(err)
	}
	ts, replay, ch, err := pool.attach("one", cwd, 95, 40, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ts.unsubscribe(ch)
	if ts.status().PID != old || strings.Contains(string(replay), "ready") {
		t.Fatal("changed process or leaked handshake")
	}
	if err = pool.Write("one", []byte("echo RESULT-$DEMO; stty size\r")); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "40 95") {
		select {
		case ev := <-ch:
			output.Write(ev.Data)
		case <-ctx.Done():
			t.Fatalf("output: %s", output.String())
		}
	}
	if !strings.Contains(output.String(), "RESULT-731") {
		t.Fatal(output.String())
	}
	pool.Stop("one")
	if _, _, _, err := pool.attach("one", cwd, 80, 24, false, true); !errors.Is(err, ErrNotRunning) {
		t.Fatal("resume recreated shell")
	}
	select {
	case <-ts.done:
	case <-ctx.Done():
		t.Fatal("shell not reaped")
	}
	pool.CloseAll()
	if _, _, _, err := pool.attach("one", cwd, 80, 24, false, false); !errors.Is(err, ErrNotRunning) {
		t.Fatal("revoked workspace reopened")
	}
}

func TestFailedCommandHandshake(t *testing.T) {
	pool := NewCommandService(func(string) (*exec.Cmd, string, error) {
		return exec.Command("/bin/sh", "-c", "echo unavailable >&2; exit 1"), "ready", nil
	})
	defer pool.CloseAll()
	_, err := pool.Interact(t.Context(), "agent", "", true, []byte("echo ignored\r"), time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
}

func TestSlowSubscriberReplaysInsteadOfLosingBytes(t *testing.T) {
	ch := make(chan Event, 1)
	ts := termSession{subs: map[chan Event]struct{}{ch: {}}}
	ts.publishLocked(Event{Kind: "chunk"})
	ts.publishLocked(Event{Kind: "chunk"})
	<-ch
	if _, ok := <-ch; ok || len(ts.subs) > 0 {
		t.Fatal("slow consumer was left attached")
	}
}
