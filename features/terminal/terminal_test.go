package terminal

import (
	"strings"
	"testing"
	"time"
)

func TestPTYStartWriteStreamAndStop(t *testing.T) {
	svc := NewService(nil)
	t.Cleanup(svc.CloseAll)

	cwd := t.TempDir()
	_, ch, unsub := svc.Subscribe("nova")
	defer unsub()

	st, err := svc.Start("nova", cwd, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running || st.PID == 0 {
		t.Fatalf("expected running PTY, got %+v", st)
	}

	if err := svc.Resize("nova", 100, 30); err != nil {
		t.Fatalf("resize failed: %v", err)
	}

	if err := svc.Write("nova", "echo CREWBASE_PTY_OK\n"); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	var out strings.Builder
	deadline := time.After(4 * time.Second)
	for !strings.Contains(out.String(), "CREWBASE_PTY_OK") {
		select {
		case ev := <-ch:
			if ev.Kind == "chunk" {
				out.WriteString(ev.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PTY output; got %q", out.String())
		}
	}

	// Re-calling Start without restart reuses existing session and returns replay buffer
	st2, err := svc.Start("nova", cwd, 80, 24, false)
	if err != nil || !st2.Running || st2.PID != st.PID || !strings.Contains(st2.Buffer, "CREWBASE_PTY_OK") {
		t.Fatalf("expected reused PTY with replay buffer, got %+v err=%v", st2, err)
	}

	svc.Stop("nova")
}
