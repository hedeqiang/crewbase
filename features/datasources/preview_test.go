package datasources

import (
	"encoding/json"
	"strings"
	"testing"
)

// What ds_query hands the model is bounded whatever shape the result has:
// many rows, or one row holding a group_concat of the whole table.
func TestInlinePreviewIsBounded(t *testing.T) {
	// one row, one 300 KB cell: the row count alone never trimmed this
	huge := &QueryResult{Columns: []ColumnMeta{{Name: "packed"}, {Name: "n"}}, Rows: [][]any{{strings.Repeat("0001678092599124131020\n", 13000), 3000}}, RowCount: 1}
	raw := inlinePreview(huge)
	if len(raw) > inlinePreviewBytes {
		t.Fatalf("one huge cell: %d bytes reach the model", len(raw))
	}
	var got QueryResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	cell, _ := got.Rows[0][0].(string)
	if !got.Truncated || !strings.HasPrefix(cell, "0001678092599124131020\n") || !strings.Contains(strings.Join(got.Warnings, " "), "export_file") || got.Rows[0][1] != float64(3000) {
		t.Fatalf("truncated %v warnings %v cell %.40q", got.Truncated, got.Warnings, cell)
	}
	// the result itself (the page's table, export, Lark) keeps the value
	if s := huge.Rows[0][0].(string); len(s) != 23*13000 || huge.Truncated || len(huge.Warnings) != 0 {
		t.Fatal("the preview changed the result it was made from")
	}

	// many wide rows: fewer rows, as before
	wide := &QueryResult{Columns: []ColumnMeta{{Name: "c"}}}
	for range 400 {
		wide.Rows = append(wide.Rows, []any{strings.Repeat("x", 300)})
	}
	wide.RowCount = len(wide.Rows)
	raw = inlinePreview(wide)
	if err := json.Unmarshal(raw, &got); err != nil || len(raw) > inlinePreviewBytes || len(got.Rows) != 60 || !got.Truncated {
		t.Fatalf("wide rows: %d bytes, %d rows, %v", len(raw), len(got.Rows), err)
	}

	// an ordinary result passes whole
	small := &QueryResult{Columns: []ColumnMeta{{Name: "c"}}, Rows: [][]any{{"a"}, {"b"}}, RowCount: 2}
	if raw = inlinePreview(small); strings.Contains(string(raw), "truncated") || !strings.Contains(string(raw), `[["a"],["b"]]`) {
		t.Fatalf("small result changed: %s", raw)
	}
}
