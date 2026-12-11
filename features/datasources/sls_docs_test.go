package datasources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The two worked examples of Alibaba Cloud SLS "request signatures"
// (help.aliyun.com/zh/sls/developer-reference/request-signatures), message
// for message.
func TestSLSStringToSignMatchesOfficialExamples(t *testing.T) {
	// Example 1: GET /logstores?logstoreName=&offset=0&size=1000
	got := slsStringToSign("GET", "/logstores",
		map[string]string{"logstoreName": "", "offset": "0", "size": "1000"},
		map[string]string{
			"Date":                  "Mon, 09 Nov 2015 06:11:16 GMT",
			"x-log-apiversion":      "0.6.0",
			"x-log-bodyrawsize":     "0",
			"x-log-signaturemethod": "hmac-sha1",
		})
	want := "GET\n\n\nMon, 09 Nov 2015 06:11:16 GMT\n" +
		"x-log-apiversion:0.6.0\nx-log-bodyrawsize:0\nx-log-signaturemethod:hmac-sha1\n" +
		"/logstores?logstoreName=&offset=0&size=1000"
	if got != want {
		t.Fatalf("example 1 message:\n%q\nwant\n%q", got, want)
	}

	// Example 2: POST /logstores/ali-test-logstore with a body
	got = slsStringToSign("POST", "/logstores/ali-test-logstore", nil, map[string]string{
		"Content-MD5":           "1DD45FA4A70A9300CC9FE7305AF2C494",
		"Content-Type":          "application/x-protobuf",
		"Date":                  "Mon, 09 Nov 2015 06:03:03 GMT",
		"x-log-apiversion":      "0.6.0",
		"x-log-bodyrawsize":     "50",
		"x-log-compresstype":    "lz4",
		"x-log-signaturemethod": "hmac-sha1",
		"Host":                  "ali-test-project.cn-hangzhou.log.aliyuncs.com", // not signed
	})
	want = "POST\n1DD45FA4A70A9300CC9FE7305AF2C494\napplication/x-protobuf\nMon, 09 Nov 2015 06:03:03 GMT\n" +
		"x-log-apiversion:0.6.0\nx-log-bodyrawsize:50\nx-log-compresstype:lz4\nx-log-signaturemethod:hmac-sha1\n" +
		"/logstores/ali-test-logstore"
	if got != want {
		t.Fatalf("example 2 message:\n%q\nwant\n%q", got, want)
	}

	// STS: x-acs-security-token is an x-acs- header, so it is signed.
	got = slsStringToSign("GET", "/logstores", nil, map[string]string{
		"Date": "d", "x-log-apiversion": "0.6.0", "x-acs-security-token": "sts-token",
	})
	if !strings.Contains(got, "\nx-acs-security-token:sts-token\nx-log-apiversion:0.6.0\n") {
		t.Fatalf("STS token not signed in order: %q", got)
	}
}

func TestSplitSLSQuery(t *testing.T) {
	for _, tc := range []struct {
		q, search, sql string
		analytic       bool
	}{
		{"*", "*", "", false},
		{"status >= 500", "status >= 500", "", false},
		{"* | SELECT count(*) AS c", "*", "SELECT count(*) AS c", true},
		{`msg:"a|b"`, `msg:"a|b"`, "", false},
		{`msg:"a|b" | SELECT count(*)`, `msg:"a|b"`, "SELECT count(*)", true},
		{`msg:"say \"x|y\"" and level: error`, `msg:"say \"x|y\"" and level: error`, "", false},
		{`* |`, "*", "", false},
	} {
		search, sql, analytic := splitSLSQuery(tc.q)
		if search != tc.search || sql != tc.sql || analytic != tc.analytic {
			t.Errorf("splitSLSQuery(%q) = %q, %q, %v; want %q, %q, %v", tc.q, search, sql, analytic, tc.search, tc.sql, tc.analytic)
		}
	}
}

// fakeSLS serves GetLogs like SLS: it rejects line outside 0–100 (GetLogs
// "Maximum value: 100"), pages with offset, and for analytic statements
// returns at most 100 rows unless the SQL has a LIMIT.
type fakeSLS struct {
	mu    sync.Mutex
	total int // matching logs for search queries
	calls []map[string]string
}

func (f *fakeSLS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := map[string]string{}
	for k, v := range r.URL.Query() {
		q[k] = v[0]
	}
	f.mu.Lock()
	f.calls = append(f.calls, q)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if _, sql, analytic := splitSLSQuery(q["query"]); analytic {
		n := 300
		if !slsSQLHasLimit(sql) {
			n = 100
		}
		rows := make([]map[string]string, n)
		for i := range rows {
			rows[i] = map[string]string{"k": strconv.Itoa(i)}
		}
		w.Header().Set("x-log-progress", "Complete")
		_ = json.NewEncoder(w).Encode(rows)
		return
	}
	line, err := strconv.Atoi(q["line"])
	if err != nil || line < 0 || line > 100 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"errorCode": "ParameterInvalid", "errorMessage": "line must be in [0, 100]"})
		return
	}
	off, _ := strconv.Atoi(q["offset"])
	var out []map[string]string
	for i := off; i < f.total && len(out) < line; i++ {
		out = append(out, map[string]string{"__time__": strconv.Itoa(1765353600 + i), "n": strconv.Itoa(i)})
	}
	w.Header().Set("x-log-progress", "Complete")
	w.Header().Set("x-log-count", strconv.Itoa(len(out)))
	_ = json.NewEncoder(w).Encode(out)
}

func slsTestConn(url string) ResolvedConn {
	return ResolvedConn{
		Config:   DataSourceConfig{ID: "sls", Name: "SLS", Driver: DriverAliyunSLS, URL: url, Database: "proj", Username: "ak"},
		Password: "sk",
		Timeout:  10 * time.Second,
	}
}

func TestSLSGetLogsPagesWithinLineLimit(t *testing.T) {
	f := &fakeSLS{total: 250}
	srv := httptest.NewServer(f)
	defer srv.Close()
	conn := slsTestConn(srv.URL)

	res, err := queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: "status >= 500", Limit: 250})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 250 {
		t.Fatalf("rows = %d, want 250", res.RowCount)
	}
	var pages []string
	for _, c := range f.calls {
		pages = append(pages, c["offset"]+"+"+c["line"])
		if c["reverse"] != "true" || c["type"] != "log" {
			t.Fatalf("search call params: %v", c)
		}
	}
	if got := strings.Join(pages, ","); got != "0+100,100+100,200+50" {
		t.Fatalf("pages = %s", got)
	}
	if res.TotalHits != 0 {
		t.Fatalf("x-log-count is a page size, not a hit count: TotalHits=%d", res.TotalHits)
	}

	// a short page ends the paging
	f2 := &fakeSLS{total: 120}
	srv2 := httptest.NewServer(f2)
	defer srv2.Close()
	res, err = queryAliyunSLS(context.Background(), slsTestConn(srv2.URL), QueryRequest{Index: "app", Query: "*", Limit: 500})
	if err != nil || res.RowCount != 120 || len(f2.calls) != 2 || res.Truncated {
		t.Fatalf("short page: err=%v rows=%d calls=%d truncated=%v", err, res.RowCount, len(f2.calls), res.Truncated)
	}
}

func TestSLSAnalyticQueryParamsAndDefaultLimit(t *testing.T) {
	f := &fakeSLS{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	conn := slsTestConn(srv.URL)

	res, err := queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: "* | SELECT k, count(*) GROUP BY k", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	c := f.calls[0]
	for _, k := range []string{"line", "offset", "reverse"} {
		if _, ok := c[k]; ok {
			t.Fatalf("analytic statement sent %s=%s (it does not apply to SQL)", k, c[k])
		}
	}
	if res.RowCount != 100 || !res.Truncated || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "LIMIT") {
		t.Fatalf("SQL without LIMIT: rows=%d truncated=%v warnings=%v", res.RowCount, res.Truncated, res.Warnings)
	}

	res, err = queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: "* | SELECT k LIMIT 300", Limit: 500})
	if err != nil || res.RowCount != 300 || res.Truncated {
		t.Fatalf("SQL with LIMIT: err=%v rows=%d truncated=%v %v", err, res.RowCount, res.Truncated, res.Warnings)
	}
}

// Incomplete answers are retried a bounded number of times, and a query
// whose time runs out keeps the partial result instead of failing.
func TestSLSIncompleteRetriesAreBounded(t *testing.T) {
	var calls int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("x-log-progress", "Incomplete")
		fmt.Fprint(w, `[{"__time__":"1765353600","msg":"partial"}]`)
	}))
	defer srv.Close()
	res, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "* | SELECT 1"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != slsIncompleteRetries || !res.Truncated || res.RowCount != 1 {
		t.Fatalf("calls=%d truncated=%v rows=%d", calls, res.Truncated, res.RowCount)
	}

	conn := slsTestConn(srv.URL)
	conn.Timeout = 200 * time.Millisecond // shorter than one retry pause
	calls = 0
	res, err = queryAliyunSLS(context.Background(), conn, QueryRequest{Index: "app", Query: "* | SELECT 1"})
	if err != nil || calls != 1 || !res.Truncated {
		t.Fatalf("out of time: err=%v calls=%d res=%+v", err, calls, res)
	}
}
