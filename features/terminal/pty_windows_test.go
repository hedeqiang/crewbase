//go:build windows

package terminal

import (
	"slices"
	"testing"
)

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
