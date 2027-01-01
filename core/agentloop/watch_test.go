package agentloop

import (
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
)

func TestAlternatingStall(t *testing.T) {
	var w stuckWatch
	for i := 0; i < 50; i++ {
		w.see([]string{"readA", "readB"}[i%2], nil, tools.Text("same"))
		if v := w.verdict(); v.action != stuckNone {
			t.Log(i, v.action)
			return
		}
	}
	t.Error("50 alternating calls: no nudge or stop")
}

func TestRetryAfterMinimum(t *testing.T) {
	wait := 60 * time.Second
	for i := 0; i < 2; i++ {
		if d, ok := transientRetryDelay(&llm.Error{Kind: llm.ErrRateLimited, RetryAfter: wait}, i); ok && d < wait {
			t.Errorf("retry %d suggested delay %v, provider requested %v", i+1, d, wait)
		}
	}
}

func TestStuckWatchResetRepeatsPreservesFailures(t *testing.T) {
	var w stuckWatch
	for i := range 5 {
		w.see("bash", nil, tools.Errorf("err %d", i))
	}
	if w.failures != 5 {
		t.Fatalf("failures = %d, want 5", w.failures)
	}
	// Simulate an SSH PTY read exemption resetting repeats/cycles only.
	w.resetRepeats()
	if w.repeats != 0 || w.cycles != 0 || len(w.window) != 0 {
		t.Fatalf("repeats/cycles not cleared: %+v", w)
	}
	if w.failures != 5 {
		t.Fatalf("failures lost on resetRepeats: %d", w.failures)
	}
	// One more failure hits stuckFailNudge (6).
	w.see("bash", nil, tools.Errorf("err 5"))
	if v := w.verdict(); v.action != stuckNudge {
		t.Fatalf("expected stuckNudge at 6th failure, got %+v", v)
	}
}

func TestStuckWatchRelaxesPollingTools(t *testing.T) {
	var w stuckWatch
	for i := 1; i <= 7; i++ {
		w.see("job_output", []byte(`{"id":"job1"}`), tools.Text("running..."))
		if v := w.verdict(); v.action != stuckNone {
			t.Fatalf("polling call %d triggered early verdict %+v", i, v)
		}
	}
	w.see("job_output", []byte(`{"id":"job1"}`), tools.Text("running..."))
	if v := w.verdict(); v.action != stuckNudge {
		t.Fatalf("expected nudge at 8th poll, got %+v", v)
	}
	for i := 9; i <= 14; i++ {
		w.see("job_output", []byte(`{"id":"job1"}`), tools.Text("running..."))
		if v := w.verdict(); v.action != stuckNone {
			t.Fatalf("polling call %d triggered unexpected verdict %+v", i, v)
		}
	}
	w.see("job_output", []byte(`{"id":"job1"}`), tools.Text("running..."))
	if v := w.verdict(); v.action != stuckStop {
		t.Fatalf("expected stop at 15th poll, got %+v", v)
	}

	// Failing job_output still uses strict thresholds (3 nudge, 5 stop).
	var wf stuckWatch
	for i := 1; i <= 5; i++ {
		wf.see("job_output", []byte(`{"id":"missing"}`), tools.Errorf("unknown job"))
		v := wf.verdict()
		if i == 3 && v.action != stuckNudge {
			t.Fatalf("failing poll 3: got %+v, want nudge", v)
		}
		if i == 5 && v.action != stuckStop {
			t.Fatalf("failing poll 5: got %+v, want stop", v)
		}
	}
}
