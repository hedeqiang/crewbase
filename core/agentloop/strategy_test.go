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
		{"bash", "timed out", "uncertain", false},
		{"bash", "permission denied", "denied", false},
		{"bash", "test failed", "denied", true},
		// Ordinary errors should not inject micromanagement hints.
		{"read_file", "no such file", "", false},
		{"bash", "command not found", "", false},
		{"edit_file", "old_string mismatch", "", false},
		{"bash", "test failed", "", false},
	} {
		var s strategy
		r := tools.Errorf("%s: UNTRUSTED_TOOL_TEXT", tc.msg)
		s.observe(tc.tool, r, tc.denied)
		hint := s.next()
		if tc.want == "" {
			if hint != "" {
				t.Errorf("%s/%s: unexpected hint %q", tc.tool, tc.msg, hint)
			}
			continue
		}
		if !strings.Contains(hint, "/"+tc.want+"]") || strings.Contains(hint, "UNTRUSTED") {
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

func TestStrategyOmitsMicromanagementOnNormalTools(t *testing.T) {
	var s strategy
	for _, res := range []string{"(no matches)", "…[truncated at 200 matches]"} {
		s.observe("grep_search", tools.Text(res), false)
		if hint := s.next(); hint != "" {
			t.Fatalf("unexpected hint for %q: %s", res, hint)
		}
	}
	for range 6 {
		s.observe("read_file", tools.Text("line"), false)
	}
	if hint := s.next(); hint != "" {
		t.Fatalf("unexpected explore hint: %s", hint)
	}
	s.observe("edit_file", tools.Text("done"), false)
	if hint := s.next(); hint != "" {
		t.Fatalf("unexpected check/plan hint: %s", hint)
	}
}
