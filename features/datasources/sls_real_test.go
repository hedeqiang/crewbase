package datasources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealAliyunSLS runs the SLS driver against a real Alibaba Cloud
// account. It needs CREWBASE_SLS_AK and CREWBASE_SLS_SK; the project,
// endpoint and logstore are taken from CREWBASE_SLS_PROJECT,
// CREWBASE_SLS_ENDPOINT (e.g. cn-hangzhou.log.aliyuncs.com) and
// CREWBASE_SLS_LOGSTORE, or discovered (ListProject in common regions, the
// first logstore). It logs names and counts only, never keys or log text.
func TestRealAliyunSLS(t *testing.T) {
	ak, sk := os.Getenv("CREWBASE_SLS_AK"), os.Getenv("CREWBASE_SLS_SK")
	if ak == "" || sk == "" {
		t.Skip("set CREWBASE_SLS_AK and CREWBASE_SLS_SK to run against real Alibaba Cloud SLS")
	}
	ctx := context.Background()
	project, endpoint := os.Getenv("CREWBASE_SLS_PROJECT"), os.Getenv("CREWBASE_SLS_ENDPOINT")
	if project == "" {
		project, endpoint = discoverSLSProject(t, ak, sk, endpoint)
	}
	t.Logf("project %q at %s", project, endpoint)

	conn := ResolvedConn{
		Config: DataSourceConfig{
			ID: "real-sls", Name: "real SLS", Driver: DriverAliyunSLS,
			URL: endpoint, Database: project, Username: ak, AutoMaskPII: true,
		},
		Password: sk,
		Timeout:  30 * time.Second,
	}

	logstore := os.Getenv("CREWBASE_SLS_LOGSTORE")
	// A key may be allowed to query logs but not to list logstores or read
	// indexes (RAM policy): those calls then fail with 401 and are skipped.
	denied := func(msg string) bool { return strings.Contains(msg, "HTTP 401") }
	if tr := testAliyunSLS(ctx, conn); tr.OK {
		t.Logf("ListLogStores ok: %d logstores, %d ms", tr.TableCount, tr.LatencyMs)
	} else if denied(tr.Error) && logstore != "" {
		t.Logf("ListLogStores denied by the key's policy (%s); querying %q directly", firstLine(tr.Error), logstore)
	} else {
		t.Fatalf("connection test (ListLogStores): %s", tr.Error)
	}

	if snap, err := syncAliyunSLSSchema(ctx, conn); err == nil {
		for _, tb := range snap.Tables {
			t.Logf("logstore %q: %d columns", tb.Name, len(tb.Columns))
			if logstore == "" && len(tb.Columns) > 3 {
				logstore = tb.Name // one with an index beyond the built-in fields
			}
		}
		if logstore == "" && len(snap.Tables) > 0 {
			logstore = snap.Tables[0].Name
		}
	} else if denied(err.Error()) && logstore != "" {
		t.Logf("schema sync denied by the key's policy: %s", firstLine(err.Error()))
	} else {
		t.Fatalf("schema sync (ListLogStores + GetIndex): %v", err)
	}
	if logstore == "" {
		t.Skip("the project has no logstore to query")
	}
	if body, _, code, err := slsDo(ctx, conn, "GET", "/logstores/"+url.PathEscape(logstore)+"/index", nil, nil); err != nil || code >= 400 {
		t.Logf("GetIndex %q: HTTP %d %v %s", logstore, code, err, firstLine(compactSLSError(body)))
	} else {
		t.Logf("GetIndex %q ok: %d fields indexed", logstore, len(fetchSLSIndexCols(ctx, conn, logstore))-3)
	}

	window := []struct{ from, label string }{{"-1h", "1h"}, {"-24h", "24h"}, {"-7d", "7d"}, {"-30d", "30d"}}
	var from string
	for _, w := range window {
		res, err := queryAliyunSLS(ctx, conn, QueryRequest{Index: logstore, Query: "* | SELECT count(*) AS n", From: w.from})
		if err != nil {
			t.Fatalf("GetLogsV2 SQL count on %q (%s): %v", logstore, w.label, err)
		}
		n := res.Rows[0][0]
		t.Logf("GetLogsV2 SQL count(*) over %s: %v (%d ms, truncated=%v)", w.label, n, res.DurationMs, res.Truncated)
		from = w.from
		if v, ok := n.(int64); ok && v > 150 { // enough to page past 100
			break
		}
	}

	// plain search across a page boundary (> 100 logs → offset paging)
	res, err := queryAliyunSLS(ctx, conn, QueryRequest{Index: logstore, Query: "*", From: from, Limit: 150})
	if err != nil {
		t.Fatalf("GetLogsV2 search: %v", err)
	}
	cols := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		cols[i] = c.Name
	}
	t.Logf("GetLogsV2 search: %d logs (limit 150), %d columns %v, truncated=%v warnings=%v",
		res.RowCount, len(cols), firstN(cols, 8), res.Truncated, res.Warnings)

	// SQL without LIMIT: SLS caps it (meta.limited) and the driver says so
	res, err = queryAliyunSLS(ctx, conn, QueryRequest{Index: logstore, Query: "* | SELECT __time__ AS t", From: from})
	if err != nil {
		t.Fatalf("GetLogsV2 SQL without LIMIT: %v", err)
	}
	t.Logf("GetLogsV2 SQL without LIMIT: %d rows, truncated=%v warnings=%v", res.RowCount, res.Truncated, res.Warnings)

	res, err = queryAliyunSLS(ctx, conn, QueryRequest{Index: logstore, Query: "* | SELECT __time__ AS t LIMIT 150", From: from})
	if err != nil {
		t.Fatalf("GetLogsV2 SQL with LIMIT: %v", err)
	}
	t.Logf("GetLogsV2 SQL LIMIT 150: %d rows, truncated=%v", res.RowCount, res.Truncated)

	// a wrong secret must fail cleanly (signature checked by the service)
	bad := conn
	bad.Password = sk + "x"
	if _, err := queryAliyunSLS(ctx, bad, QueryRequest{Index: logstore, Query: "*", From: "-1h"}); err == nil {
		t.Fatal("a wrong AccessKey Secret was accepted")
	} else {
		t.Logf("wrong secret rejected: %s", firstLine(err.Error()))
	}
}

// discoverSLSProject finds the first project the key can see (ListProject,
// GET / on the region endpoint) in common regions.
func discoverSLSProject(t *testing.T, ak, sk, endpoint string) (project, _ string) {
	t.Helper()
	if endpoint != "" { // the region is known: look there only
		return discoverSLSProjectAt(t, ak, sk, []string{strings.TrimSuffix(endpoint, ".log.aliyuncs.com")})
	}
	return discoverSLSProjectAt(t, ak, sk, []string{"cn-hangzhou", "cn-shanghai", "cn-beijing", "cn-shenzhen", "cn-zhangjiakou", "cn-qingdao",
		"cn-hongkong", "ap-southeast-1", "us-west-1", "us-east-1", "eu-central-1", "ap-northeast-1",
		"cn-chengdu", "cn-huhehaote", "cn-wulanchabu", "cn-guangzhou", "ap-southeast-5", "ap-southeast-3", "eu-west-1"})
}

func discoverSLSProjectAt(t *testing.T, ak, sk string, regions []string) (project, endpoint string) {
	t.Helper()
	for _, region := range regions {
		ep := region + ".log.aliyuncs.com"
		conn := ResolvedConn{Config: DataSourceConfig{Username: ak}, Password: sk, Timeout: 10 * time.Second}
		body, code, err := slsListProjects(context.Background(), conn, ep)
		if err != nil {
			t.Logf("%s: %v", region, firstLine(err.Error()))
			continue
		}
		if code >= 400 {
			t.Logf("%s: HTTP %d %s", region, code, firstLine(compactSLSError(body)))
			continue
		}
		var lp struct {
			Total    int `json:"total"`
			Projects []struct {
				Name string `json:"projectName"`
			} `json:"projects"`
		}
		_ = json.Unmarshal(body, &lp)
		t.Logf("%s: %d project(s)", region, lp.Total)
		if len(lp.Projects) > 0 {
			return lp.Projects[0].Name, ep
		}
	}
	t.Skip("no SLS project visible to this key in the probed regions; set CREWBASE_SLS_PROJECT and CREWBASE_SLS_ENDPOINT")
	return "", ""
}

func slsListProjects(ctx context.Context, conn ResolvedConn, host string) ([]byte, int, error) {
	// ListProject lives on the bare region endpoint, not <project>.<endpoint>.
	body, _, code, err := slsDoAt(ctx, conn, "https://"+host, host, "GET", "/", map[string]string{"offset": "0", "size": "100"}, nil)
	return body, code, err
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return append(s[:n:n], fmt.Sprintf("…+%d", len(s)-n))
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
