package agent

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestPickModelPrefersEnabledGPT63(t *testing.T) {
	ms := []llm.ModelInfo{
		{ID: "codex/gpt-6.2-astra", Enabled: true},
		{ID: "codex/gpt-6.3-astra", Enabled: true},
	}
	if got := pickModel(ms); got != ms[1].ID {
		t.Errorf("preferred model = %q", got)
	}
	ms[1].Enabled = false
	if got := pickModel(ms); got != ms[0].ID {
		t.Errorf("fallback model = %q", got)
	}
}
