package terminal

import (
	"strings"
	"testing"
	"time"
)

func TestPTYAttachStartWriteStreamAndStop(t *testing.T) {
	svc := NewService(nil)
	t.Cleanup(svc.CloseAll)

	cwd := t.TempDir()
	st, replay, ch, unsub, err := svc.AttachOrStart("nova", cwd, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	if !st.Running || st.PID == 0 || len(replay) != 0 {
		t.Fatalf("expected fresh running PTY, got st=%+v replayLen=%d", st, len(replay))
	}

	if err := svc.Resize("nova", 100, 30); err != nil {
		t.Fatalf("resize failed: %v", err)
	}

	if err := svc.Write("nova", []byte("echo CREWBASE_PTY_OK\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	var out strings.Builder
	deadline := time.After(4 * time.Second)
	for !strings.Contains(out.String(), "CREWBASE_PTY_OK") {
		select {
		case ev := <-ch:
			if ev.Kind == "chunk" {
				out.Write(ev.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PTY output; got %q", out.String())
		}
	}

	// Re-attaching reuses the running PTY and returns the replay buffer
	st2, replay2, _, unsub2, err := svc.AttachOrStart("nova", cwd, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub2()
	if !st2.Running || st2.PID != st.PID || !strings.Contains(string(replay2), "CREWBASE_PTY_OK") {
		t.Fatalf("expected reused PTY with replay buffer, got st=%+v replay=%q", st2, string(replay2))
	}

	svc.Stop("nova")
}
