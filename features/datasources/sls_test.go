package datasources

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sls "github.com/aliyun/aliyun-log-go-sdk"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
)

func TestAliyunSLSSignatureAndEndToEnd(t *testing.T) {
	const testAK = "LTAI5tTestAccessKey"
	const testSK = "SuperSecretKeyForSLSTest123"
	var incompleteCount atomic.Int32

	// Verify the SDK signed the actual request body, query and routing headers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Method == http.MethodPost {
			body, _ = io.ReadAll(r.Body)
		}
		if r.Header.Get("x-log-project") != "prod-k8s-logs" || r.Header.Get("x-acs-security-token") != "test-sts" || r.Header.Get("x-log-signaturemethod") != "hmac-sha256" {
			t.Error("missing SLS routing, STS or signature method")
		}
		headers := map[string]string{}
		for _, k := range []string{"Date", "Content-Type", "x-log-apiversion", "x-log-bodyrawsize", "x-log-project", "x-acs-security-token"} {
			headers[k] = r.Header.Get(k)
		}
		if err := sls.NewSignerV1(testAK, testSK).Sign(r.Method, r.URL.RequestURI(), headers, body); err != nil || headers["Authorization"] != r.Header.Get("Authorization") {
			t.Error("invalid SLS signature")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/logstores":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"count":     2,
				"total":     2,
				"logstores": []string{"app-gateway", "audit-internal"},
			})
		case "/logstores/app-gateway/index":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": map[string]any{
					"service":    map[string]any{"type": "text", "doc_value": true, "alias": "微服务名"},
					"status":     map[string]any{"type": "long", "doc_value": true},
					"latency_ms": map[string]any{"type": "double", "doc_value": true},
					"user_phone": map[string]any{"type": "text", "doc_value": false},
					"payload": map[string]any{
						"type": "json",
						"json_keys": map[string]any{
							"region": map[string]any{"type": "text", "doc_value": true},
						},
					},
				},
			})
		case "/logstores/app-gateway/logs":
			if r.Method != http.MethodPost || r.Header.Get("Content-MD5") != fmt.Sprintf("%X", md5.Sum(body)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var req struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(body, &req)
			if strings.Contains(req.Query, "|") {
				// Simulate 1 Incomplete poll followed by Complete
				progress := "Complete"
				if incompleteCount.Add(1) == 1 {
					progress = "Incomplete"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"meta": map[string]any{"progress": progress, "hasSQL": true, "count": 2},
					"data": []map[string]any{
						{"service": "checkout", "cnt": "42", "err_rate": "0.15", "avg_ms": "128.5"},
						{"service": "search", "cnt": "100", "err_rate": "0", "avg_ms": "18.2"},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"progress": "Complete", "count": 1},
				"data": []map[string]any{{
					"__time__":         "1765353600",
					"__source__":       "10.0.1.12",
					"__tag__:__path__": "/var/log/service.log",
					"content":          "upstream timeout",
					"service":          "checkout",
					"status":           "502",
					"user_phone":       "13812345678",
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	creds := credentials.New()
	v, err := credentials.OpenVault(root)
	if err != nil {
		t.Fatal(err)
	}
	creds.UseVault(v)
	svc, err := NewService(root, creds, nil)
	if err != nil {
		t.Fatal(err)
	}

	ds, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:       "生产网关日志 SLS",
			Driver:     DriverAliyunSLS,
			Env:        "prod",
			URL:        srv.URL,
			Database:   "prod-k8s-logs",
			Username:   testAK,
			Schema:     "test-sts",
			DenyTables: []string{"audit-*"},
		},
		Password: testSK,
	})
	if err != nil {
		t.Fatalf("create SLS ds failed: %v", err)
	}

	ctx := context.Background()
	tr := svc.Test(ctx, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	if !tr.OK || tr.TableCount != 2 {
		t.Fatalf("SLS test failed: %+v", tr)
	}

	// SyncSchema retains all 2 logstores in admin cache so UI can toggle them on/off;
	// enabled TableCount & SearchSchema strictly filter out audit-internal via DenyTables!
	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil || len(snap.Tables) != 2 {
		t.Fatalf("unexpected SLS schema: err=%v snap=%+v", err, snap)
	}
	vAfterSync, _, _ := svc.Get(ds.ID)
	if vAfterSync.TableCount != 1 {
		t.Fatalf("expected enabled TableCount=1, got %d", vAfterSync.TableCount)
	}
	hit := SearchSchema(vAfterSync.DataSourceConfig, snap, "", 10)
	if len(hit.Tables) != 1 || hit.Tables[0].Name != "app-gateway" {
		t.Fatalf("expected SearchSchema to only expose app-gateway, got %+v", hit.Tables)
	}
	colByName := map[string]ColumnSchema{}
	for _, c := range hit.Tables[0].Columns {
		colByName[c.Name] = c
	}
	if !colByName["service"].Indexed || colByName["user_phone"].Type != "text" || colByName["user_phone"].Indexed || colByName["payload.region"].Type != "text" {
		t.Fatalf("unexpected SLS columns: %+v", colByName)
	}

	// 1. Raw log search: verify __time__ formatted & user_phone unchanged
	rawRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Index: "app-gateway",
		Query: "status >= 500",
		From:  "-24h",
		To:    "now",
	}, "agent:a", "", "", "")
	if err != nil || rawRes.RowCount != 1 {
		t.Fatalf("SLS raw query failed: err=%v res=%+v", err, rawRes)
	}
	idx := map[string]int{}
	for i, c := range rawRes.Columns {
		idx[c.Name] = i
	}
	if idx["__time__"] != 0 || idx["content"] != 1 || idx["__tag__:__path__"] <= idx["user_phone"] ||
		rawRes.Rows[0][idx["content"]] != "upstream timeout" || rawRes.Rows[0][idx["__tag__:__path__"]] != "/var/log/service.log" {
		t.Fatalf("expected log time and application fields before collection metadata: %+v", rawRes.Columns)
	}
	if rawRes.Rows[0][idx["user_phone"]] != "13812345678" {
		t.Fatalf("expected original SLS phone, got %v", rawRes.Rows[0][idx["user_phone"]])
	}
	if !strings.HasPrefix(rawRes.Rows[0][idx["__time__"]].(string), "2025-12-10") {
		t.Fatalf("expected formatted __time__, got %v", rawRes.Rows[0][idx["__time__"]])
	}

	// 2. Analytic SQL query: verify Incomplete auto-retry + exact numeric parsing (int, 0.15, 0, 128.5)
	sqlRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Index: "app-gateway",
		Query: "* | SELECT service, count(*) AS cnt, avg(latency_ms) AS avg_ms GROUP BY service",
		From:  "-1h",
	}, "agent:a", "", "", "")
	if err != nil || sqlRes.RowCount != 2 || sqlRes.Truncated {
		t.Fatalf("SLS analytic query failed: err=%v res=%+v", err, sqlRes)
	}
	if incompleteCount.Load() != 2 {
		t.Fatalf("expected 1 retry after Incomplete header, got %d requests", incompleteCount.Load())
	}
	sidx := map[string]int{}
	for i, c := range sqlRes.Columns {
		sidx[c.Name] = i
	}
	if sqlRes.Rows[0][sidx["cnt"]] != int64(42) || math.Abs(sqlRes.Rows[0][sidx["err_rate"]].(float64)-0.15) > 1e-6 || sqlRes.Rows[1][sidx["err_rate"]] != int64(0) {
		t.Fatalf("SLS numeric parsing mismatch: %+v", sqlRes.Rows)
	}

	// 3. Guardrails: denylist logstore & mutating SQL after '|' blocked!
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Index: "audit-internal", Query: "*"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected denylisted logstore to be blocked")
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Index: "app-gateway", Query: "* | DROP TABLE logs"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected mutating SLS analytic SQL to be blocked")
	}
}

// B-28: 64-bit integers beyond ±2^53-1 must be preserved as exact strings,
// never falling through to lossy float64.
func TestNormalizeSLSValueLargeInt64(t *testing.T) {
	for _, s := range []string{
		"9007199254740992",
		"9007199254740993",
		"1234567890123456789",
		"-9007199254740993",
		"18446744073709551615",
		"99999999999999999999999999",
		"-99999999999999999999999999",
	} {
		got := normalizeSLSValue("order_id", s, true)
		if gotStr, ok := got.(string); !ok || gotStr != s {
			t.Fatalf("normalizeSLSValue(%q) = %#v (%T), want exact string", s, got, got)
		}
	}
	if got := normalizeSLSValue("cnt", "9007199254740991", true); got != int64(9007199254740991) {
		t.Fatalf("safe int64 = %#v (%T)", got, got)
	}
	if got := normalizeSLSValue("rate", "12.5", true); got != float64(12.5) {
		t.Fatalf("float64 = %#v (%T)", got, got)
	}
}
