package agentloop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
)

func TestChangeStrategyWithoutRepeatingToolText(t *testing.T) {
	for _, tc := range []struct {
		tool, msg, want string
		denied          bool
	}{
		{"read_file", "no such file", "path", false},
		{"bash", "command not found", "dependency", false},
		{"edit_file", "old_string mismatch", "stale", false},
		{"bash", "timed out", "uncertain", false},
		{"bash", "test failed", "diagnose", false},
		{"bash", "test failed", "denied", true},
	} {
		var s strategy
		r := tools.Errorf("%s: UNTRUSTED_TOOL_TEXT", tc.msg)
		s.observe(tc.tool, r, tc.denied)
		if hint := s.next(); !strings.Contains(hint, "/"+tc.want+"]") || strings.Contains(hint, "UNTRUSTED") {
			t.Errorf("%s: %s", tc.want, hint)
		}
		s.observe(tc.tool, r, tc.denied)
		if s.next() != "" {
			t.Error("duplicated feedback")
		}
	}
}

func TestAssessmentChecksActualBytes(t *testing.T) {
	dir := t.TempDir()
	a := assessment{Request: "写入 total.txt，只写数字", Answer: "合计 42 单", writes: map[string]string{"total.txt": fileDigest([]byte("41"))}}
	if gap := a.checkWrites(dir); gap != "artifact" {
		t.Fatal(gap)
	}
	if err := os.WriteFile(filepath.Join(dir, "total.txt"), []byte("41"), 0600); err != nil {
		t.Fatal(err)
	}
	if gap := a.checkWrites(dir); gap != "content" {
		t.Fatal(gap)
	}
	a.writes["total.txt"] = fileDigest([]byte("42"))
	if gap := a.checkWrites(dir); gap != "artifact" {
		t.Fatal("same length substitution:", gap)
	}
}

func TestAdaptiveExploration(t *testing.T) {
	var s strategy
	for _, tc := range []struct{ result, kind string }{{"(no matches)", "empty"}, {"…[truncated at 200 matches]", "narrow"}} {
		s.observe("grep_search", tools.Text(tc.result), false)
		if hint := s.next(); !strings.Contains(hint, "/"+tc.kind+"]") {
			t.Fatal(hint)
		}
	}
	for range 4 {
		s.observe("read_file", tools.Text("line"), false)
	}
	if hint := s.next(); !strings.Contains(hint, "/explore]") {
		t.Fatal(hint)
	}
	s.observe("edit_file", tools.Text("done"), false)
	if hint := s.next(); !strings.Contains(hint, "/plan]") {
		t.Fatal(hint)
	}
}
