package datasources

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// slsSQL answers every analytic statement with rows (columns n, s).
func slsSQL(t *testing.T, rows string) (ResolvedConn, *slsGetLogsRequest) {
	t.Helper()
	got := &slsGetLogsRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(got)
		_, _ = io.WriteString(w, `{"meta":{"progress":"Complete","hasSQL":true,"keys":["n","s"]},"data":`+rows+`}`)
	}))
	t.Cleanup(srv.Close)
	return slsTestConn(srv.URL), got
}

// Zero from a statistics query is as often a wrong keyword as a real zero.
func TestSLSEmptyStatisticsAreQuestioned(t *testing.T) {
	for _, tc := range []struct {
		rows string
		warn bool
	}{
		{`[]`, true},
		{`[{"n":"0","s":"null"}]`, true},
		{`[{"n":"0.0","s":""}]`, true},
		{`[{"n":"3","s":"null"}]`, false},
		{`[{"n":"0","s":"paid"}]`, false},
		{`[{"n":"0","s":"0"},{"n":"0","s":"0"}]`, false},
	} {
		conn, _ := slsSQL(t, tc.rows)
		res, err := queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "app", Query: "x | SELECT count(*) AS n, max(s) AS s"})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(res.Warnings) == 1 && strings.Contains(res.Warnings[0], "empty or zero") && strings.Contains(res.Warnings[0], `from: "-24h"`); got != tc.warn {
			t.Errorf("%s: warnings %q", tc.rows, res.Warnings)
		}
		if strings.Contains(tc.rows, `"null"`) && res.Rows[0][1] != nil {
			t.Errorf("NULL shown as %#v", res.Rows[0][1])
		}
	}
}

func TestSLSSuggestsOnlyAWiderWindow(t *testing.T) {
	const day = 24 * 60 * 60
	for span, want := range map[int64]string{3600: `"-24h"`, day: `"-7d"`, 7 * day: `"-30d"`, 30 * day: ""} {
		got := slsWiden(1000, 1000+span)
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%d: %q, want %s", span, got, want)
		}
	}
}

func TestSLSPureSQLIsSQL(t *testing.T) {
	for q, want := range map[string]string{
		"SELECT count(*) AS n FROM log":                  "* | SELECT count(*) AS n FROM log",
		"select a || b from log where x = 'a|b' limit 5": "* | select a || b from log where x = 'a|b' limit 5",
		"WITH t AS (SELECT a FROM log) SELECT * FROM t":  "* | WITH t AS (SELECT a FROM log) SELECT * FROM t",
		"select timeout | SELECT count(*) AS n FROM log": "select timeout | SELECT count(*) AS n FROM log",
		"select failed":                     "select failed",
		"* | SELECT count(*) AS n FROM log": "* | SELECT count(*) AS n FROM log",
		"ERROR and \"SELECT a FROM log\"":   "ERROR and \"SELECT a FROM log\"",
	} {
		if got := slsPureSQL(q); got != want {
			t.Errorf("%q = %q, want %q", q, got, want)
		}
	}
	conn, sent := slsSQL(t, `[{"n":"3","s":"x","__time__":"1765353600","__source__":""}]`)
	res, err := queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "app", Query: "SELECT count(*) AS n, s FROM log GROUP BY s"})
	if err != nil {
		t.Fatal(err)
	}
	if sent.Query != "* | SELECT count(*) AS n, s FROM log GROUP BY s" || sent.Line != 0 || len(res.Columns) != 2 || res.Rows[0][0] != int64(3) {
		t.Errorf("sent %+v, got %+v", sent, res)
	}
	if _, err := queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "app", Query: "SELECT a FROM log; DELETE FROM log"}); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Errorf("not validated: %v", err)
	}
}

func TestSLSMissingLogstoreNamesSimilarOnes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/logstores" {
			_, _ = io.WriteString(w, `{"logstores":["app","payment-private","chain-worker","crypto-payment-pro","payment"]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"errorCode":"LogStoreNotExist","errorMessage":"logstore does not exist"}`)
	}))
	defer srv.Close()
	conn := slsTestConn(srv.URL)
	conn.Config.DenyTables = []string{"payment-private"}
	_, err := queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "crypto-payment", Query: "*"})
	if err == nil || !strings.HasSuffix(err.Error(), "in this Project: crypto-payment-pro, payment") {
		t.Fatal(err)
	}
	if _, err = queryAliyunSLS(t.Context(), conn, QueryRequest{Index: "zzz", Query: "*"}); err == nil || !strings.Contains(err.Error(), "ds_list_targets") {
		t.Fatal(err)
	}
}

// A search that finds only a column must still name the other Logstores:
// "出金" is in none of them, and payout-gateway is where those logs are.
func TestSearchListsOtherNamesWhenFewMatch(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"index":"payout-gateway"},{"index":"app"},{"index":"hidden"},{"index":"refund-a"},{"index":"refund-b"},{"index":"refund-c"}]`)
	}))
	defer srv.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "es", Driver: DriverElasticsearch, URL: srv.URL, DenyTables: []string{"hidden"}}})
	if err != nil {
		t.Fatal(err)
	}
	search := func(q string) schemaMatches {
		res := catalogCall(t, svc, "ds_search_schema", "bot", map[string]any{"datasource": ds.ID, "query": q})
		var page schemaMatches
		if res.IsError || json.Unmarshal([]byte(res.Content), &page) != nil {
			t.Fatal(res.Content)
		}
		if strings.Contains(res.Content, "hidden") {
			t.Error("a denied name is listed")
		}
		return page
	}
	if p := search("出金"); len(p.Matches) != 0 || len(p.Others) != 1 || len(p.Others[0].Names) != 5 || p.OthersNote == "" {
		t.Errorf("no match: %+v", p)
	}
	if p := search("payout"); len(p.Matches) != 1 || len(p.Others) != 1 || len(p.Others[0].Names) != 4 {
		t.Errorf("one match: %+v", p)
	}
	if p := search("refund"); len(p.Matches) != 3 || len(p.Others) != 0 {
		t.Errorf("enough matches: %+v", p)
	}
}
