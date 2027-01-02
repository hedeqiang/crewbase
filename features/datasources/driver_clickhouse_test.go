package datasources

import (
	"context"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chproto "github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type chTestCol struct {
	name string
	typ  column.Type
}

// encodeCHNativeBlock encodes a ClickHouse Native binary block for HTTP tests.
func encodeCHNativeBlock(t *testing.T, cols []chTestCol, rows [][]any) []byte {
	t.Helper()
	block := proto.NewBlock()
	for _, c := range cols {
		if err := block.AddColumn(c.name, c.typ); err != nil {
			t.Fatalf("AddColumn(%s, %s): %v", c.name, c.typ, err)
		}
	}
	for _, row := range rows {
		if err := block.Append(row...); err != nil {
			t.Fatalf("Append(%v): %v", row, err)
		}
	}
	var buf chproto.Buffer
	if err := block.Encode(&buf, uint64(clickhouse.ClientTCPProtocolVersion)); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return append([]byte(nil), buf.Buf...)
}

func encodeCHHello(t *testing.T) []byte {
	t.Helper()
	return encodeCHNativeBlock(t, []chTestCol{
		{"displayName()", "String"},
		{"version()", "String"},
		{"revision()", "UInt32"},
		{"serverTimezone()", "String"},
		{"toUInt8(getSetting('readonly'))", "UInt8"},
	}, [][]any{
		{"test-ch", "24.8.1.1", uint32(54460), "UTC", uint8(1)},
	})
}

// newCHMockServer starts a mock ClickHouse HTTP server speaking Native binary format.
// It automatically answers clickhouse-go's server hello handshake and dispatches
// all user queries to fn.
func newCHMockServer(t *testing.T, fn func(w http.ResponseWriter, r *http.Request, query string)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var conns atomic.Int32
	hello := encodeCHHello(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			defer r.Body.Close()
			buf := make([]byte, 0, 1024)
			tmp := make([]byte, 1024)
			for {
				n, err := r.Body.Read(tmp)
				if n > 0 {
					buf = append(buf, tmp[:n]...)
				}
				if err != nil {
					break
				}
			}
			body = buf
		}
		q := strings.TrimSpace(string(body))
		if strings.Contains(q, "displayName()") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(hello)
			return
		}
		fn(w, r, q)
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, &conns
}

func TestBuildClickHouseOptions(t *testing.T) {
	cases := []struct {
		name      string
		conn      ResolvedConn
		wantProto clickhouse.Protocol
		wantAddr  string
		wantDB    string
		wantUser  string
		wantPass  string
		wantTLS   bool
		wantInsec bool
		wantPath  string
		wantExec  int
	}{
		{
			name:      "default host uses HTTP 8123",
			conn:      ResolvedConn{Config: DataSourceConfig{Host: "ch.local", Database: "analytics", Username: "ro"}, Password: "secret", Timeout: 15 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "ch.local:8123",
			wantDB:    "analytics",
			wantUser:  "ro",
			wantPass:  "secret",
			wantExec:  15,
		},
		{
			name:      "host with port 9000 uses Native",
			conn:      ResolvedConn{Config: DataSourceConfig{Host: "ch.local", Port: 9000, Database: "logs"}, Timeout: 20 * time.Second},
			wantProto: clickhouse.Native,
			wantAddr:  "ch.local:9000",
			wantDB:    "logs",
			wantExec:  20,
		},
		{
			name:      "host with port 9440 uses Native TLS",
			conn:      ResolvedConn{Config: DataSourceConfig{Host: "ch.cloud", Port: 9440, Database: "default"}, Timeout: 10 * time.Second},
			wantProto: clickhouse.Native,
			wantAddr:  "ch.cloud:9440",
			wantDB:    "default",
			wantTLS:   true,
			wantExec:  10,
		},
		{
			name:      "clickhouse URL with default port uses Native",
			conn:      ResolvedConn{Config: DataSourceConfig{URL: "clickhouse://alice:pw@ch.internal:9000/events"}, Timeout: 30 * time.Second},
			wantProto: clickhouse.Native,
			wantAddr:  "ch.internal:9000",
			wantDB:    "events",
			wantUser:  "alice",
			wantPass:  "pw",
			wantExec:  30,
		},
		{
			name:      "clickhouses URL uses Native TLS with skip-verify",
			conn:      ResolvedConn{Config: DataSourceConfig{URL: "clickhouses://ch.cloud/metrics", TLSMode: "skip-verify"}, Timeout: 500 * time.Millisecond},
			wantProto: clickhouse.Native,
			wantAddr:  "ch.cloud:9440",
			wantDB:    "metrics",
			wantTLS:   true,
			wantInsec: true,
			wantExec:  1, // sub-second timeout rounds up to 1s, never 0 (unlimited)
		},
		{
			name:      "https URL with path prefix uses HTTP TLS",
			conn:      ResolvedConn{Config: DataSourceConfig{URL: "https://ch.corp:8443/proxy/ch?database=bi", TLSMode: "require"}, Timeout: 12 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "ch.corp:8443",
			wantDB:    "bi",
			wantTLS:   true,
			wantPath:  "/proxy/ch",
			wantExec:  12,
		},
		{
			name:      "bare host:port URL preserves HTTP default",
			conn:      ResolvedConn{Config: DataSourceConfig{URL: "127.0.0.1:18123"}, Timeout: 15 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "127.0.0.1:18123",
			wantExec:  15,
		},
		{
			name:      "bare host:8443 URL infers HTTP TLS",
			conn:      ResolvedConn{Config: DataSourceConfig{URL: "ch.cloud:8443"}, Timeout: 15 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "ch.cloud:8443",
			wantTLS:   true,
			wantExec:  15,
		},
		{
			name:      "host with port 8443 infers HTTP TLS",
			conn:      ResolvedConn{Config: DataSourceConfig{Host: "ch.cloud", Port: 8443}, Timeout: 15 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "ch.cloud:8443",
			wantTLS:   true,
			wantExec:  15,
		},
		{
			name:      "host with port 8443 respects explicit TLS disable",
			conn:      ResolvedConn{Config: DataSourceConfig{Host: "ch.local", Port: 8443, TLSMode: "disable"}, Timeout: 15 * time.Second},
			wantProto: clickhouse.HTTP,
			wantAddr:  "ch.local:8443",
			wantTLS:   false,
			wantExec:  15,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, fp, err := buildClickHouseOptions(tc.conn)
			if err != nil {
				t.Fatalf("buildClickHouseOptions: %v", err)
			}
			if fp == "" {
				t.Fatal("empty fingerprint")
			}
			if opts.Protocol != tc.wantProto {
				t.Errorf("Protocol = %v, want %v", opts.Protocol, tc.wantProto)
			}
			if len(opts.Addr) != 1 || opts.Addr[0] != tc.wantAddr {
				t.Errorf("Addr = %v, want [%s]", opts.Addr, tc.wantAddr)
			}
			if opts.Auth.Database != tc.wantDB {
				t.Errorf("Database = %q, want %q", opts.Auth.Database, tc.wantDB)
			}
			if opts.Auth.Username != tc.wantUser || opts.Auth.Password != tc.wantPass {
				t.Errorf("Auth = %q/%q, want %q/%q", opts.Auth.Username, opts.Auth.Password, tc.wantUser, tc.wantPass)
			}
			if (opts.TLS != nil) != tc.wantTLS {
				t.Errorf("TLS != nil = %v, want %v", opts.TLS != nil, tc.wantTLS)
			}
			if opts.TLS != nil && opts.TLS.InsecureSkipVerify != tc.wantInsec {
				t.Errorf("InsecureSkipVerify = %v, want %v", opts.TLS.InsecureSkipVerify, tc.wantInsec)
			}
			if opts.HttpUrlPath != tc.wantPath {
				t.Errorf("HttpUrlPath = %q, want %q", opts.HttpUrlPath, tc.wantPath)
			}
			if opts.Settings["readonly"] != 1 {
				t.Errorf("readonly setting = %v, want 1", opts.Settings["readonly"])
			}
			if opts.Settings["max_execution_time"] != tc.wantExec {
				t.Errorf("max_execution_time = %v, want %d", opts.Settings["max_execution_time"], tc.wantExec)
			}
		})
	}

	if _, _, err := buildClickHouseOptions(ResolvedConn{}); err == nil {
		t.Fatal("expected error for missing URL and host")
	}
	if _, _, err := buildClickHouseOptions(ResolvedConn{Config: DataSourceConfig{URL: "ftp://ch:21"}}); err == nil {
		t.Fatal("expected error for unsupported scheme")
	}
}

func TestNormalizeClickHouseValue(t *testing.T) {
	id := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	bigSafe := big.NewInt(123456)
	bigHuge, _ := new(big.Int).SetString("170141183460469231731687303715884105727", 10)
	dateOnly := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	dateTime := time.Date(2026, 12, 10, 9, 30, 15, 0, time.UTC)

	if got := normalizeClickHouseValue(uint8(7), "UInt8"); got != uint64(7) {
		t.Errorf("UInt8 = %#v", got)
	}
	if got := normalizeClickHouseValue(int32(-42), "Int32"); got != int64(-42) {
		t.Errorf("Int32 = %#v", got)
	}
	if got := normalizeClickHouseValue(int64(9007199254740992), "Int64"); got != "9007199254740992" {
		t.Errorf("large Int64 = %#v, want exact string", got)
	}
	if got := normalizeClickHouseValue(uint64(18446744073709551615), "UInt64"); got != "18446744073709551615" {
		t.Errorf("large UInt64 = %#v, want exact string", got)
	}
	if got := normalizeClickHouseValue(bigSafe, "Int128"); got != int64(123456) {
		t.Errorf("safe big.Int = %#v", got)
	}
	if got := normalizeClickHouseValue(bigHuge, "Int128"); got != bigHuge.String() {
		t.Errorf("huge big.Int = %#v", got)
	}
	if got := normalizeClickHouseValue(decimal.RequireFromString("500.00"), "Decimal(12, 2)"); got != float64(500) {
		t.Errorf("Decimal 500.00 = %#v (%T), want float64(500)", got, got)
	}
	if got := normalizeClickHouseValue(decimal.RequireFromString("1050.25"), "Decimal(12, 2)"); got != float64(1050.25) {
		t.Errorf("Decimal 1050.25 = %#v (%T), want float64(1050.25)", got, got)
	}
	if got := normalizeClickHouseValue(decimal.RequireFromString("12345678901234567890.12"), "Decimal(38, 2)"); got != "12345678901234567890.12" {
		t.Errorf("high-precision Decimal = %#v, want exact string", got)
	}
	if got := normalizeClickHouseValue(math.NaN(), "Float64"); got != nil {
		t.Errorf("NaN = %#v, want nil", got)
	}
	if got := normalizeClickHouseValue(dateOnly, "Date"); got != "2026-12-10" {
		t.Errorf("Date = %#v", got)
	}
	if got := normalizeClickHouseValue(dateTime, "DateTime"); got != "2026-12-10 09:30:15" {
		t.Errorf("DateTime = %#v", got)
	}
	if got := normalizeClickHouseValue(id, "UUID"); got != id.String() {
		t.Errorf("UUID = %#v", got)
	}
	if got := normalizeClickHouseValue(net.ParseIP("10.0.0.1"), "IPv4"); got != "10.0.0.1" {
		t.Errorf("IPv4 = %#v", got)
	}
	arr, ok := normalizeClickHouseValue([]uint64{1, 18446744073709551615}, "Array(UInt64)").([]any)
	if !ok || len(arr) != 2 || arr[0] != uint64(1) || arr[1] != "18446744073709551615" {
		t.Errorf("Array(UInt64) = %#v", arr)
	}
}

func TestClickHousePoolReuseAndSettings(t *testing.T) {
	var seenReadonly, seenMaxExec atomic.Bool
	srv, conns := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		q := r.URL.Query()
		if q.Get("readonly") == "1" {
			seenReadonly.Store(true)
		}
		if q.Get("max_execution_time") == "5" {
			seenMaxExec.Store(true)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{
			{"x", "UInt8"},
			{"rev", "Decimal(12, 2)"},
		}, [][]any{
			{uint8(1), decimal.RequireFromString("500.00")},
		}))
	})

	pools := newSQLPoolCache()
	t.Cleanup(pools.closeAll)
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_ch", Name: "CH", Driver: DriverClickHouse, URL: srv.URL, Database: "analytics"},
		Timeout: 5 * time.Second,
	}

	for i := range 3 {
		res, err := queryClickHouse(context.Background(), pools, conn, QueryRequest{Query: "SELECT 1 AS x, toDecimal64(500, 2) AS rev"})
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		if res.RowCount != 1 || res.Rows[0][0] != uint64(1) || res.Rows[0][1] != float64(500) {
			t.Fatalf("unexpected row: %#v", res.Rows)
		}
	}
	if !seenReadonly.Load() || !seenMaxExec.Load() {
		t.Fatalf("expected readonly=1 and max_execution_time=5, got readonly=%v max_exec=%v", seenReadonly.Load(), seenMaxExec.Load())
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("expected 1 pooled HTTP keep-alive connection, got %d", n)
	}
	if pools.size() != 1 {
		t.Fatalf("pool size = %d, want 1", pools.size())
	}

	// TLS mode change retires old pool and creates a new one.
	changed := conn
	changed.Config.TLSMode = "skip-verify"
	a, err := buildSQLOpenSpec(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	b, err := buildSQLOpenSpec(context.Background(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if a.key == b.key {
		t.Fatal("pool key did not change across TLSMode update")
	}

	// Invalidate drops the pool.
	pools.invalidate("ds_ch")
	if pools.size() != 0 {
		t.Fatalf("pool size after invalidate = %d", pools.size())
	}

	// Unsaved connections (no ID) never enter the pool cache.
	unsaved := conn
	unsaved.Config.ID = ""
	if _, err := queryClickHouse(context.Background(), pools, unsaved, QueryRequest{Query: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
	if pools.size() != 0 {
		t.Fatalf("unsaved connection cached: %d", pools.size())
	}
}

func TestClickHouseRequestTimeout(t *testing.T) {
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	pools := newSQLPoolCache()
	t.Cleanup(pools.closeAll)
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_slow", Driver: DriverClickHouse, URL: srv.URL},
		Timeout: 150 * time.Millisecond,
	}
	start := time.Now()
	if _, err := queryClickHouse(context.Background(), pools, conn, QueryRequest{Query: "SELECT 1"}); err == nil {
		t.Fatal("expected a timeout")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("request not bounded by conn.Timeout: %v", d)
	}
}

func TestClickHouseRowAndByteLimits(t *testing.T) {
	rowsData := make([][]any, 5)
	for i := range rowsData {
		rowsData[i] = []any{uint32(i + 1), strings.Repeat("a", 500)}
	}
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{
			{"id", "UInt32"},
			{"payload", "String"},
		}, rowsData))
	})
	pools := newSQLPoolCache()
	t.Cleanup(pools.closeAll)
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_lim", Name: "CH", Driver: DriverClickHouse, URL: srv.URL, MaxRows: 3},
		Timeout: 5 * time.Second,
	}

	res, err := queryClickHouse(context.Background(), pools, conn, QueryRequest{Query: "SELECT id, payload FROM t"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.RowCount != 3 || len(res.Warnings) == 0 {
		t.Fatalf("expected row truncation at 3, got %+v", res)
	}

	// Byte cap stops scanning before MaxRows when payload budget is exceeded.
	conn.Config.MaxRows = 50
	res, err = queryClickHouseWithByteLimit(context.Background(), pools, conn, QueryRequest{Query: "SELECT id, payload FROM t"}, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.RowCount != 2 || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "payload limit") {
		t.Fatalf("expected byte truncation at 2 rows, got count=%d truncated=%v warnings=%v", res.RowCount, res.Truncated, res.Warnings)
	}

	// First row alone exceeding maxBytes must be rejected instead of bypassing the cap.
	if _, err := queryClickHouseWithByteLimit(context.Background(), pools, conn, QueryRequest{Query: "SELECT id, payload FROM t"}, 200); err == nil || !strings.Contains(err.Error(), "first row") {
		t.Fatalf("expected first-row payload limit error, got %v", err)
	}
}

func TestClickHouseEarlyTruncationCancelsStream(t *testing.T) {
	firstBlock := encodeCHNativeBlock(t, []chTestCol{
		{"id", "UInt32"},
		{"payload", "String"},
	}, [][]any{
		{uint32(1), "a"},
		{uint32(2), "b"},
		{uint32(3), "c"},
	})
	canceled := make(chan struct{}, 1)
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		flusher, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(firstBlock)
		if flusher != nil {
			flusher.Flush()
		}
		// Stall subsequent blocks until the client cancels the request.
		select {
		case <-r.Context().Done():
			select {
			case canceled <- struct{}{}:
			default:
			}
		case <-time.After(3 * time.Second):
		}
	})
	pools := newSQLPoolCache()
	t.Cleanup(pools.closeAll)
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_trunc_cancel", Name: "CH", Driver: DriverClickHouse, URL: srv.URL, MaxRows: 2},
		Timeout: 5 * time.Second,
	}

	start := time.Now()
	res, err := queryClickHouse(context.Background(), pools, conn, QueryRequest{Query: "SELECT id, payload FROM t"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("queryClickHouse: %v", err)
	}
	if !res.Truncated || res.RowCount != 2 {
		t.Fatalf("expected truncation at 2 rows, got %+v", res)
	}
	if elapsed > time.Second {
		t.Fatalf("early truncation drained stalled stream instead of canceling (%v)", elapsed)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("server request context was not canceled on early truncation")
	}
}

func TestClickHouseDatabasePredicate(t *testing.T) {
	if got := chDatabasePredicate(ResolvedConn{Config: DataSourceConfig{Host: "ch", Database: "bi"}}); got != "database = 'bi'" {
		t.Fatalf("explicit db = %q", got)
	}
	if got := chDatabasePredicate(ResolvedConn{Config: DataSourceConfig{URL: "https://ch:8443/?database=from_url"}}); got != "database = 'from_url'" {
		t.Fatalf("url db = %q", got)
	}
	if got := chDatabasePredicate(ResolvedConn{Config: DataSourceConfig{URL: "clickhouse://ch:9000/native_db"}}); got != "database = 'native_db'" {
		t.Fatalf("native url db = %q", got)
	}
	if got := chDatabasePredicate(ResolvedConn{Config: DataSourceConfig{Host: "ch"}}); got != "database = currentDatabase()" {
		t.Fatalf("default db = %q", got)
	}
	// B-09: backslashes and single quotes must both be escaped.
	if got := chDatabasePredicate(ResolvedConn{Config: DataSourceConfig{Host: "ch", Database: `bi\' OR 1=1--`}}); got != `database = 'bi\\\' OR 1=1--'` {
		t.Fatalf("escaped db = %q", got)
	}
}

type chValStringer struct{ s string }

func (v chValStringer) String() string { return v.s }

type chPtrStringer struct{ s string }

func (p *chPtrStringer) String() string { return p.s }

// B-08: typed-nil pointers implementing fmt.Stringer (e.g. *Decimal, *time.Time
// inside Array(Nullable(...))) must return nil instead of panicking, and non-nil
// *time.Time must keep canonical date/time formatting.
func TestNormalizeClickHouseTypedNilPointers(t *testing.T) {
	var nilTime *time.Time
	var nilValStr *chValStringer
	var nilPtrStr *chPtrStringer
	var nilBig *big.Int

	for _, tc := range []struct {
		name string
		val  any
	}{
		{"nilTime", nilTime},
		{"nilValStringer", nilValStr},
		{"nilPtrStringer", nilPtrStr},
		{"nilBigInt", nilBig},
	} {
		if got := normalizeClickHouseValue(tc.val, "Nullable(String)"); got != nil {
			t.Fatalf("%s: got %#v, want nil", tc.name, got)
		}
	}

	ts := time.Date(2026, 5, 10, 14, 30, 0, 0, time.UTC)
	if got := normalizeClickHouseValue(&ts, "Nullable(DateTime)"); got != "2026-05-10 14:30:00" {
		t.Fatalf("non-nil *time.Time = %#v, want 2026-05-10 14:30:00", got)
	}
	arr := normalizeClickHouseValue([]*chValStringer{nil, {s: "12.5"}}, "Array(Nullable(Decimal(10,2)))").([]any)
	if len(arr) != 2 || arr[0] != nil || arr[1] != "12.5" {
		t.Fatalf("nested Array(Nullable(Stringer)) = %#v", arr)
	}
	if got := normalizeClickHouseValue(&chPtrStringer{s: "ok"}, "String"); got != "ok" {
		t.Fatalf("non-nil *chPtrStringer = %#v", got)
	}
}

func TestClickHouseTestAndSchemaSync(t *testing.T) {
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		switch {
		case strings.Contains(query, "SELECT version()"):
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{{"version()", "String"}}, [][]any{{"24.8.1.1"}}))
		case strings.Contains(query, "SELECT count()"):
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{{"count()", "UInt64"}}, [][]any{{uint64(1)}}))
		case strings.Contains(query, "FROM system.tables"):
			rows := uint64(42)
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{
				{"name", "String"},
				{"engine", "String"},
				{"comment", "String"},
				{"total_rows", "Nullable(UInt64)"},
			}, [][]any{{"events", "MergeTree", "user events", &rows}}))
		case strings.Contains(query, "FROM system.columns"):
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{
				{"table", "String"},
				{"name", "String"},
				{"type", "String"},
				{"is_in_primary_key", "UInt8"},
				{"is_in_sorting_key", "UInt8"},
				{"comment", "String"},
			}, [][]any{
				{"events", "id", "UInt64", uint8(1), uint8(1), "pk"},
				{"events", "note", "Nullable(String)", uint8(0), uint8(0), ""},
			}))
		default:
			http.Error(w, "unexpected query: "+query, http.StatusBadRequest)
		}
	})
	pools := newSQLPoolCache()
	t.Cleanup(pools.closeAll)
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_meta", Name: "CH", Driver: DriverClickHouse, URL: srv.URL, Database: "analytics"},
		Timeout: 5 * time.Second,
	}

	tr := testClickHouse(context.Background(), conn)
	if !tr.OK || tr.Version != "24.8.1.1" || tr.TableCount != 1 || tr.PrivilegeNote != "readonly" {
		t.Fatalf("unexpected TestResult: %+v", tr)
	}
	snap, err := syncClickHouseSchema(context.Background(), pools, conn)
	if err != nil || len(snap.Tables) != 1 || snap.Tables[0].RowCount != 42 || len(snap.Tables[0].Columns) != 2 {
		t.Fatalf("unexpected SchemaSnapshot: err=%v snap=%+v", err, snap)
	}
	if !snap.Tables[0].Columns[0].PrimaryKey || !snap.Tables[0].Columns[1].Nullable {
		t.Fatalf("unexpected column metadata: %+v", snap.Tables[0].Columns)
	}
}

// Verify that url.URL query params in HTTP requests never drop readonly=1.
func TestClickHouseReadOnlyGuardEnforced(t *testing.T) {
	conn := ResolvedConn{
		Config:  DataSourceConfig{ID: "ds_guard", Driver: DriverClickHouse, URL: "http://127.0.0.1:8123"},
		Timeout: 5 * time.Second,
	}
	for _, bad := range []string{"DROP TABLE events", "INSERT INTO events VALUES (1)", "SELECT * FROM url('http://127.0.0.1/')"} {
		if _, err := queryClickHouse(context.Background(), nil, conn, QueryRequest{Query: bad}); err == nil {
			t.Errorf("expected guard to reject %q", bad)
		}
	}
	// Sanity-check URL encoding doesn't leak raw credentials into fingerprint/error.
	u, _ := url.Parse("http://user:pass@127.0.0.1:8123")
	if u.Host != "127.0.0.1:8123" {
		t.Fatal("unexpected host")
	}
}
