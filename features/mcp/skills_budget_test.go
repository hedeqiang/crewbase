package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestRemoteSkillTextBudget(t *testing.T) {
	body := strings.Repeat("测试信息📝", 950) + "final instruction"
	part, err := skillPage(body, skillArgs{Page: 1})
	if err != nil || strings.Contains(part, "final instruction") || llm.EstimateTokens(part) > 4200 || !utf8.ValidString(part) {
		t.Fatal("invalid first page", err)
	}
	_, rev, _ := strings.Cut(part, `revision="`)
	rev, _, _ = strings.Cut(rev, `"`)
	if rev == "" {
		t.Fatal("no continuation revision")
	}
	tail, err := skillPage(body, skillArgs{Page: 2, Revision: rev})
	if err != nil || !strings.Contains(tail, "final instruction") {
		t.Fatal("no last instruction", err)
	}
	for _, changed := range []string{body + "changed", "new short body"} {
		if _, err := skillPage(changed, skillArgs{Page: 2, Revision: rev}); err == nil {
			t.Fatal("joined mismatched revisions")
		}
	}
}
