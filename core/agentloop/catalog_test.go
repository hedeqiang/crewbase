package agentloop

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
)

func TestCatalogBudgetAndPaging(t *testing.T) {
	for _, groups := range []int{1, 10, 30, 50, 75, 150} {
		var ts []*tools.Tool
		for i := range 150 {
			ts = append(ts, &tools.Tool{Name: fmt.Sprintf("server_%03d__get_report_%03d", i%groups, i), Load: tools.LoadDeferred})
		}
		for _, budget := range []int{10, 130, 512, 1024} {
			text := searchSection(ts, budget)
			if n := llm.EstimateTokens(text); n > budget {
				t.Fatalf("%d groups used %d > %d", groups, n, budget)
			}
			if budget == 1024 {
				t.Logf("%d groups: %d tokens", groups, llm.EstimateTokens(text))
			}
		}
		if groups == 150 {
			if !strings.Contains(searchSection(ts, 512), "Partial list") || !strings.Contains(catalogPage(ts, "", 8).Content, "server_149") {
				t.Fatal("missing tail")
			}
			if !catalogPage(ts[:149], "server_149", 1).IsError {
				t.Fatal("exposed removed tool")
			}
		}
		if groups == 1 {
			if !strings.Contains(catalogPage(ts, "server_000", 8).Content, "get_report_149") || !catalogPage(ts, "server_000", 9).IsError {
				t.Fatal("missing name page")
			}
		}
	}
}

func TestCatalogOneOversizedEntryDoesNotHideTheNext(t *testing.T) {
	ts := []*tools.Tool{
		{Name: "big", Group: strings.Repeat("档案", 2500)},
		{Name: "shipping__track", Group: "shipping"},
	}
	s := searchSection(ts, 180)
	if n := llm.EstimateTokens(s); n > 180 || !strings.Contains(s, "shipping (1)") || !strings.Contains(s, "Partial list") {
		t.Fatalf("tokens=%d section=%.240s", n, s)
	}
	giant := strings.Repeat("搜索", 2500)
	ts[0] = &tools.Tool{Group: "records", Name: giant}
	if strings.Contains(catalogPage(ts, "", 1).Content, giant) || !strings.Contains(catalogPage(ts, "records", 1).Content, giant) {
		t.Fatal("cap examples only, preserve exact selection names")
	}
}
