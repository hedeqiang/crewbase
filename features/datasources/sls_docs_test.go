package datasources

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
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

// fakeSLS serves GetLogsV2 (POST /logstores/{logstore}/logs) like SLS:
// it checks Content-MD5 against the JSON body, rejects line outside 0–100
// ("Maximum value: 100"), pages with offset, wants line and offset 0 for
// analytic statements, and caps SQL without LIMIT at 100 rows (meta.limited).
// gzip, when set, answers compressed (x-log-compresstype: gzip).
type fakeSLS struct {
	mu    sync.Mutex
	total int // matching logs for search queries
	gzip  bool
	calls []slsGetLogsRequest
}

var fakeSQLLimit = regexp.MustCompile(`(?i)\blimit\s+\d`)

func (f *fakeSLS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"errorCode": "ParameterInvalid", "errorMessage": msg})
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/logs") {
		fail(http.StatusNotFound, "want POST /logstores/{logstore}/logs, got "+r.Method+" "+r.URL.Path)
		return
	}
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("Content-Type") != "application/json" ||
		r.Header.Get("Content-MD5") != fmt.Sprintf("%X", md5.Sum(body)) ||
		r.Header.Get("x-log-bodyrawsize") != strconv.Itoa(len(body)) {
		fail(http.StatusBadRequest, "body headers do not match the body")
		return
	}
	var req slsGetLogsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		fail(http.StatusBadRequest, "bad JSON body")
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()

	type meta struct {
		Progress string   `json:"progress"`
		HasSQL   bool     `json:"hasSQL"`
		Count    int      `json:"count"`
		Limited  int      `json:"limited"`
		Keys     []string `json:"keys"`
	}
	var out struct {
		Meta meta                `json:"meta"`
		Data []map[string]string `json:"data"`
	}
	out.Meta.Progress = "Complete"
	if _, sql, analytic := splitSLSQuery(req.Query); analytic {
		if req.Line != 0 || req.Offset != 0 {
			fail(http.StatusBadRequest, "set line and offset to 0 for analytic statements")
			return
		}
		n := 300
		out.Meta.HasSQL = true
		out.Meta.Keys = []string{"k"}
		if !fakeSQLLimit.MatchString(sql) {
			n, out.Meta.Limited = 100, 100
		}
		for i := range n {
			// as real SLS does, every SQL row also carries __time__ and __source__
			out.Data = append(out.Data, map[string]string{"k": strconv.Itoa(i), "__time__": "1765353600", "__source__": ""})
		}
	} else {
		if req.Line < 0 || req.Line > 100 {
			fail(http.StatusBadRequest, "line must be in [0, 100]")
			return
		}
		for i := req.Offset; i < f.total && len(out.Data) < req.Line; i++ {
			out.Data = append(out.Data, map[string]string{"__time__": strconv.Itoa(1765353600 + i), "n": strconv.Itoa(i)})
		}
	}
	out.Meta.Count = len(out.Data)
	raw, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	if f.gzip && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		// as real SLS does: labelled gzip, but a zlib stream (78 9c…)
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		w.Header().Set("x-log-compresstype", "gzip")
		w.Header().Set("x-log-bodyrawsize", strconv.Itoa(len(raw)))
		_, _ = w.Write(buf.Bytes())
		return
	}
	_, _ = w.Write(raw)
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
		pages = append(pages, fmt.Sprintf("%d+%d", c.Offset, c.Line))
		if !c.Reverse || c.Query != "status >= 500" || c.To <= c.From {
			t.Fatalf("search call body: %+v", c)
		}
	}
	if got := strings.Join(pages, ","); got != "0+100,100+100,200+50" {
		t.Fatalf("pages = %s", got)
	}
	if res.TotalHits != 0 {
		t.Fatalf("meta.count is a page size, not a hit count: TotalHits=%d", res.TotalHits)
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
	if c := f.calls[0]; c.Line != 0 || c.Offset != 0 || c.Reverse {
		t.Fatalf("analytic statement body %+v: line, offset and reverse do not apply to SQL", c)
	}
	if len(res.Columns) != 1 || res.Columns[0].Name != "k" || res.Rows[0][0] != int64(0) {
		t.Fatalf("SQL result columns must be meta.keys, without the added __time__/__source__: %+v %v", res.Columns, res.Rows[0])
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
		fmt.Fprint(w, `{"meta":{"progress":"Incomplete","hasSQL":true,"count":1},"data":[{"__time__":"1765353600","msg":"partial"}]}`)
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

// Responses SLS compresses with gzip (asked for with Accept-Encoding) are
// decompressed, and x-log-bodyrawsize is checked.
func TestSLSGzipResponse(t *testing.T) {
	f := &fakeSLS{total: 30, gzip: true}
	srv := httptest.NewServer(f)
	defer srv.Close()
	res, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: "*", Limit: 50})
	if err != nil || res.RowCount != 30 {
		t.Fatalf("gzip response: err=%v res=%+v", err, res)
	}

	h := http.Header{}
	h.Set("x-log-compresstype", "gzip")
	h.Set("x-log-bodyrawsize", "999")
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"meta":{},"data":[]}`))
	_ = zw.Close()
	if _, err := slsDecompress(buf.Bytes(), h); err == nil {
		t.Fatal("a body whose size differs from x-log-bodyrawsize must be rejected")
	}
	// a true gzip stream under the gzip label is read too
	h.Set("x-log-bodyrawsize", strconv.Itoa(len(`{"meta":{},"data":[]}`)))
	if out, err := slsDecompress(buf.Bytes(), h); err != nil || string(out) != `{"meta":{},"data":[]}` {
		t.Fatalf("real gzip stream: %q %v", out, err)
	}
	h.Set("x-log-compresstype", "lz4")
	if _, err := slsDecompress([]byte("x"), h); err == nil {
		t.Fatal("lz4 (never asked for) must be reported, not parsed")
	}
}

// A Logstore with only a full-text index has no field SQL can select; the
// error says so and gives the search that returns the same lines.
func TestSLSUnresolvedColumnPointsToTheSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/index") {
			_, _ = w.Write([]byte(`{"keys":{"level":{"type":"text","doc_value":true},"msg":{"type":"text","doc_value":false}}}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorCode":"ParameterInvalid","errorMessage":"line 1:70: Column 'content' cannot be resolved; please add the column in the index attribute"}`))
	}))
	defer srv.Close()

	_, err := queryAliyunSLS(context.Background(), slsTestConn(srv.URL), QueryRequest{Index: "app", Query: `e1250ddaba37 | SELECT __time__, content ORDER BY __time__ LIMIT 200`})
	if err == nil {
		t.Fatal("want the SLS error")
	}
	got := err.Error()
	for _, want := range []string{"Column 'content' cannot be resolved", `without "| SELECT" (query: "e1250ddaba37")`, "Fields SQL can use here: __time__, __source__, __topic__, level."} {
		if !strings.Contains(got, want) {
			t.Errorf("error lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "msg") {
		t.Errorf("a search-only field is offered to SQL:\n%s", got)
	}

	// any other SLS error is passed on as it is
	plain := errors.New("SLS GetLogsV2 HTTP 400: ParameterInvalid: syntax error")
	if out := slsUnresolvedColumn(context.Background(), slsTestConn(srv.URL), "app", "* | SELECT 1", plain); out != plain {
		t.Errorf("unrelated error rewritten: %v", out)
	}
}
