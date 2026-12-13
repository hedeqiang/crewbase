package datasources

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
)

func TestQueryExportRequiresWrite(t *testing.T) {
	for args, want := range map[string]string{`{"query":"SELECT 1"}`: tools.CategoryRead, `{"query":"SELECT 1","export_file":"orders.csv"}`: tools.CategoryWrite, `{"EXPORT_FILE":"orders.csv"}`: tools.CategoryWrite} {
		got, _ := classifyQuery(tools.Call{Args: []byte(args)})
		if got != want {
			t.Fatal(args, got)
		}
	}
}
