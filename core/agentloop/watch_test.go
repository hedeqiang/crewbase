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
