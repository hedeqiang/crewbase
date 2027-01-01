package datasources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slsFailing answers GetLogsV2 with one SLS error and GetIndex with a field
// index on level (analytics on) and msg (search only).
func slsFailing(t *testing.T, message string) ResolvedConn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/index") {
			_, _ = w.Write([]byte(`{"keys":{"level":{"type":"text","doc_value":true},"msg":{"type":"text","doc_value":false}}}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorCode":"ParameterInvalid","errorMessage":` + strconvQuote(message) + `}`))
	}))
	t.Cleanup(srv.Close)
	return slsTestConn(srv.URL)
}

func strconvQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// SQL rows beyond the row cap are cut; the result must say so.
func TestSLSSQLRowsBeyondTheCapAreReportedTruncated(t *testing.T) {
	srv := httptest.NewServer(&fakeSLS{})
	defer srv.Close()
	res, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "* | SELECT k LIMIT 300", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 50 || !res.Truncated || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "50") {
		t.Fatalf("rows %d truncated %v warnings %v", res.RowCount, res.Truncated, res.Warnings)
	}
	// all rows fit: not truncated
	res, err = queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "* | SELECT k LIMIT 300"})
	if err != nil || res.RowCount != 300 || res.Truncated {
		t.Fatalf("rows %d truncated %v err %v", res.RowCount, res.Truncated, err)
	}
}

// No match in the default last hour is not "no such log": the result names
// the window that was searched and how to widen it.
func TestSLSEmptySearchNamesTheWindow(t *testing.T) {
	srv := httptest.NewServer(&fakeSLS{total: 0})
	defer srv.Close()
	res, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "e1250ddaba37"})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 0 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "last 1 hour") || !strings.Contains(res.Warnings[0], `from: "-24h"`) {
		t.Fatalf("warnings %v", res.Warnings)
	}
	res, err = queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "e1250ddaba37", From: "-7d"})
	if err != nil || len(res.Warnings) != 1 || strings.Contains(res.Warnings[0], "last 1 hour") || !strings.Contains(res.Warnings[0], "No logs matched between") {
		t.Fatalf("explicit window: %v %v", res, err)
	}
	// logs found: nothing to add
	srv2 := httptest.NewServer(&fakeSLS{total: 3})
	defer srv2.Close()
	res, err = queryAliyunSLS(context.Background(), slsTestConn(srv2.URL), QueryRequest{Index: "app", Query: "x"})
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("found logs: %v %v", res, err)
	}
}

// "key: value" needs a field index on key. A Logstore with only a full-text
// index (or text that merely contains a colon) gets the way out.
func TestSLSFieldSearchWithoutIndexPointsToFullText(t *testing.T) {
	conn := slsFailing(t, `key (content) is not config as key value config,if symbol : is  in your log,please wrap : with quotation mark "`)
	for _, q := range []string{`content: e1250ddaba37`, `content: e1250ddaba37 | SELECT count(*) AS n`} {
		_, err := queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: q})
		if err == nil {
			t.Fatal("want the SLS error")
		}
		got := err.Error()
		for _, want := range []string{"key (content) is not config as key value config", `"content" has no field index in Logstore "app"`, `without the "content:" prefix`, "Fields with an index here: level, msg."} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: error lacks %q:\n%s", q, want, got)
			}
		}
	}
}

// In SLS SQL a double-quoted word is a column name. A string written the
// MySQL way comes back as an unresolved column; the answer is quoting, not
// "send the search alone".
func TestSLSDoubleQuotedStringIsExplained(t *testing.T) {
	conn := slsFailing(t, "line 1:38: Column 'ERROR' cannot be resolved; please add the column in the index attribute")
	_, err := queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: `* | SELECT count(*) AS n WHERE level = "ERROR"`})
	if err == nil {
		t.Fatal("want the SLS error")
	}
	got := err.Error()
	if !strings.Contains(got, "Column 'ERROR' cannot be resolved") || !strings.Contains(got, `write 'ERROR', not "ERROR"`) {
		t.Errorf("error does not explain the quoting:\n%s", got)
	}
	if strings.Contains(got, "send the search alone") {
		t.Errorf("a quoting mistake is answered with the search-only advice:\n%s", got)
	}
}

// Times are the machine's: a time written without a zone is local, and
// __time__ is shown local with the column saying which zone that is.
func TestSLSTimesAreLocalAndSaySo(t *testing.T) {
	old := slsLocation
	slsLocation = time.FixedZone("CST", 8*3600)
	defer func() { slsLocation = old }()

	want := time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC).Unix() // 10:00 in +08:00
	for _, s := range []string{"2026-12-17 10:00:00", "2026-12-17T10:00:00", "2026-12-17 10:00", "2026-12-17T10:00:00+08:00", "2026-12-17T02:00:00Z"} {
		got, err := parseSLSTime(s, time.Time{})
		if err != nil || got != want {
			t.Errorf("parseSLSTime(%q) = %d, %v; want %d", s, got, err, want)
		}
	}
	if got, err := parseSLSTime("2026-12-17", time.Time{}); err != nil || got != want-10*3600 {
		t.Errorf("a date is local midnight: %d, %v", got, err)
	}

	srv := httptest.NewServer(&fakeSLS{total: 1})
	defer srv.Close()
	res, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "x"})
	if err != nil {
		t.Fatal(err)
	}
	// 1765353600 is 2025-12-10 08:00:00 UTC
	if res.Columns[0].Name != "__time__" || res.Columns[0].Type != "datetime UTC+08:00" || res.Rows[0][0] != "2025-12-10 16:00:00" {
		t.Fatalf("__time__ column %+v value %v", res.Columns[0], res.Rows[0][0])
	}
}

func TestSLSRoutineScopeAndPhraseHints(t *testing.T) {
	cfg := DataSourceConfig{ID: "main", Name: "logs", Enabled: true, Driver: DriverAliyunSLS, Database: "one"}
	other := DataSourceConfig{ID: "jobs", Name: "jobs", Enabled: true, Driver: DriverAliyunSLS, Database: "two", Agents: []string{"worker"}}
	svc, _ := newTestService(t)
	svc.sources[cfg.ID], svc.sources[other.ID] = cfg, other
	for _, name := range []string{"ds_describe", "ds_query"} {
		res := catalogCall(t, svc, name, "reader", map[string]any{"datasource": "logs", "project": "two", "index": "events", "targets": []string{"events"}, "query": "*"})
		if !res.IsError || !strings.Contains(res.Content, "ds_list") || strings.Contains(res.Content, "jobs") {
			t.Fatalf("%s: %s", name, res.Content)
		}
	}
	prompt := svc.RenderPrompt("reader")
	if !strings.Contains(prompt, "only this project") || strings.Contains(prompt, "jobs") {
		t.Fatal(prompt)
	}
	now := time.Now()
	if svc.CanExportReport("reader", "jobs", now) || !svc.CanExportReport("worker", "jobs", now) || !svc.CanExportReport("worker", "logs", now) {
		t.Fatal("access check failed")
	}
	other.BlockExternalExport = true
	svc.sources["jobs"] = other
	if svc.CanExportReport("worker", "jobs", now) {
		t.Fatal("blocked source allowed")
	}
	other.BlockExternalExport = false
	other.UpdatedAt = now.Add(time.Minute).Format(time.RFC3339)
	svc.sources["jobs"] = other
	if svc.CanExportReport("worker", "jobs", now) {
		t.Fatal("changed source allowed")
	}
	for _, reason := range []string{"cannot use phrase query among with sql", "unexpected NUMBER_SIGN"} {
		conn := slsFailing(t, reason)
		_, err := queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "app", Query: `#"ERROR" | SELECT count(*)`})
		if err == nil || !strings.Contains(err.Error(), "without SQL") || !strings.Contains(err.Error(), "keyword hits") {
			t.Error(err)
		}
	}
}
