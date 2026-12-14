package datasources

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/audit"
)

func TestValidateReadOnlySQL(t *testing.T) {
	allowed := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverMySQL, "SELECT id, name FROM users WHERE status = 'active' ORDER BY id DESC LIMIT 10"},
		{DriverMySQL, "/* comment */ SELECT 'DROP TABLE users' AS txt, COUNT(*) FROM orders;"},
		{DriverPostgres, "WITH active AS (SELECT id, mrr FROM billing.subscriptions WHERE status = 'active') SELECT COUNT(*), SUM(mrr) FROM active"},
		{DriverPostgres, "SELECT $$DELETE FROM users$$ AS literal_text, 1 + 1 AS two"},
		{DriverPostgres, "EXPLAIN SELECT * FROM users WHERE email = 'a@b.com'"},
		{DriverMySQL, "SHOW TABLES"},
		{DriverMySQL, "DESCRIBE orders"},
		{DriverSQLite, "PRAGMA table_info('orders')"},
		{DriverClickHouse, "SELECT toStartOfDay(ts) AS day, count() FROM events GROUP BY day ORDER BY day"},
	}
	for _, tc := range allowed {
		res, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, nil)
		if err != nil {
			t.Errorf("expected allowed for %s %q, got err: %v", tc.driver, tc.sql, err)
		}
		if res.Cleaned == "" {
			t.Errorf("expected non-empty cleaned SQL for %q", tc.sql)
		}
	}

	blocked := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverMySQL, "DROP TABLE users"},
		{DriverMySQL, "DELETE FROM orders WHERE id = 1"},
		{DriverMySQL, "UPDATE users SET role = 'admin'"},
		{DriverMySQL, "INSERT INTO users(name) VALUES('x')"},
		{DriverMySQL, "SELECT 1; DROP TABLE users"},
		{DriverMySQL, "SELECT * FROM users INTO OUTFILE '/tmp/x'"},
		{DriverMySQL, "SELECT * FROM users FOR UPDATE"},
		{DriverMySQL, "SELECT SLEEP(10)"},
		{DriverMySQL, "SELECT /*!50000 DROP TABLE users */ 1"},
		{DriverPostgres, "WITH d AS (DELETE FROM orders RETURNING *) SELECT * FROM d"},
		{DriverPostgres, "SELECT pg_sleep(5)"},
		{DriverPostgres, "COPY users TO '/tmp/u.csv'"},
		{DriverPostgres, "SELECT pg_read_file('/etc/passwd')"},
		{DriverSQLite, "ATTACH DATABASE '/tmp/pwn.db' AS pwn"},
		{DriverSQLite, "PRAGMA writable_schema = ON"},
		{DriverClickHouse, "SELECT * FROM url('http://169.254.169.254/latest/meta-data/')"},
	}
	for _, tc := range blocked {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, nil); err == nil {
			t.Errorf("expected BLOCKED for %s %q, but it was allowed", tc.driver, tc.sql)
		}
	}

	// Allowlist & denylist checks
	if _, err := ValidateReadOnlySQL(DriverMySQL, "SELECT * FROM orders JOIN users ON orders.user_id = users.id", []string{"orders", "users"}, nil); err != nil {
		t.Fatalf("expected allowlist pass, got %v", err)
	}
	if _, err := ValidateReadOnlySQL(DriverMySQL, "SELECT * FROM secret_payroll", []string{"orders", "users"}, nil); err == nil {
		t.Fatalf("expected allowlist block on secret_payroll")
	}
	if _, err := ValidateReadOnlySQL(DriverPostgres, "SELECT * FROM billing.invoices", nil, []string{"*.invoices"}); err == nil {
		t.Fatalf("expected denylist glob block on billing.invoices")
	}
}

func TestValidateESRequestAndFlattenAggs(t *testing.T) {
	if _, _, err := ValidateESRequest("../_cluster/settings", `{}`, 100, nil, nil); err == nil {
		t.Fatal("expected ES path traversal to be blocked")
	}
	if _, _, err := ValidateESRequest("logs-2026", `{"script_fields":{"x":{"script":"1"}}}`, 100, nil, nil); err == nil {
		t.Fatal("expected script_fields to be blocked")
	}
	idx, body, err := ValidateESRequest("api-logs-*", `{"size":9999,"query":{"match_all":{}}}`, 200, []string{"api-logs-*"}, nil)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if idx != "api-logs-*" {
		t.Fatalf("unexpected idx %q", idx)
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if m["size"] != float64(200) {
		t.Fatalf("expected size capped to 200, got %v", m["size"])
	}

	// Test nested bucket + metric aggregation flattening
	sampleAggs := map[string]any{
		"by_service": map[string]any{
			"buckets": []any{
				map[string]any{
					"key":       "checkout",
					"doc_count": float64(120),
					"avg_ms":    map[string]any{"value": float64(42.5)},
					"p95_ms":    map[string]any{"values": map[string]any{"95.0": float64(180.0)}},
				},
				map[string]any{
					"key":       "search",
					"doc_count": float64(80),
					"avg_ms":    map[string]any{"value": float64(15.2)},
					"p95_ms":    map[string]any{"values": map[string]any{"95.0": float64(55.0)}},
				},
			},
		},
	}
	cols, rows := flattenESAggregations(sampleAggs, 100)
	if len(rows) != 2 || len(cols) < 4 {
		t.Fatalf("expected 2 rows & >=4 cols, got %d rows, %d cols", len(rows), len(cols))
	}
}

func TestPIIMaskingAndHashConsistency(t *testing.T) {
	if DetectPIIMode("user_phone") != MaskPartial {
		t.Fatalf("expected user_phone -> mask")
	}
	if DetectPIIMode("api_key") != MaskRedact {
		t.Fatalf("expected api_key -> redact")
	}
	if got := ApplyMask(MaskPartial, "ds1", "13812345678"); got != "138****5678" {
		t.Fatalf("expected 138****5678, got %v", got)
	}
	if got := ApplyMask(MaskPartial, "ds1", "alice@company.com"); got != "a***@company.com" {
		t.Fatalf("expected a***@company.com, got %v", got)
	}
	h1 := ApplyMask(MaskHash, "ds1", "13812345678")
	h2 := ApplyMask(MaskHash, "ds1", "13812345678")
	h3 := ApplyMask(MaskHash, "ds1", "13900000000")
	if h1 != h2 || h1 == h3 || !strings.HasPrefix(h1.(string), "h_") {
		t.Fatalf("unexpected hash outputs: %v %v %v", h1, h2, h3)
	}
}

func TestCSVAndSQLiteEndToEnd(t *testing.T) {
	root := t.TempDir()
	creds := credentials.New()
	audLog, err := audit.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer audLog.Close()

	svc, err := NewService(root, creds, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Create a UTF-8 BOM CSV with numbers, decimals, and PII column
	csvPath := filepath.Join(root, "q4_budget.csv")
	csvContent := "\xef\xbb\xbfdepartment,region,budget_usd,headcount,owner_email\n" +
		"Engineering,CN,125000.50,12,lead@acme.com\n" +
		"Sales,CN,84000.25,8,sales@acme.com\n" +
		"Engineering,US,210000.00,15,vp@acme.com\n"
	if err := os.WriteFile(csvPath, []byte(csvContent), 0o600); err != nil {
		t.Fatal(err)
	}

	created, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:        "Q4 财务预算表",
			Driver:      DriverSQLite,
			Env:         "local",
			CSVPath:     csvPath,
			AutoMaskPII: true,
			Glossary: []GlossaryTerm{
				{Term: "中国区总预算", Definition: "region = 'CN' 的 SUM(budget_usd)", Tables: []string{"q4_budget"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}

	ctx := context.Background()
	tr := svc.Test(ctx, SaveRequest{DataSourceConfig: created.DataSourceConfig})
	if !tr.OK || tr.TableCount != 1 {
		t.Fatalf("test failed: %+v", tr)
	}

	snap, err := svc.SyncSchema(ctx, created.ID)
	if err != nil || len(snap.Tables) != 1 {
		t.Fatalf("sync schema failed: %v, snap=%+v", err, snap)
	}
	tbl := snap.Tables[0]
	if tbl.Name != "q4_budget" || tbl.RowCount != 3 {
		t.Fatalf("unexpected table meta: %+v", tbl)
	}
	// Verify inferred types: budget_usd=REAL, headcount=INTEGER, owner_email auto-masked!
	typeByCol := map[string]ColumnSchema{}
	for _, c := range tbl.Columns {
		typeByCol[c.Name] = c
	}
	if typeByCol["budget_usd"].Type != "REAL" || typeByCol["headcount"].Type != "INTEGER" {
		t.Fatalf("bad CSV type inference: budget=%s headcount=%s", typeByCol["budget_usd"].Type, typeByCol["headcount"].Type)
	}
	if typeByCol["owner_email"].AutoMask != MaskPartial {
		t.Fatalf("expected owner_email auto-masked, got %s", typeByCol["owner_email"].AutoMask)
	}

	// Verify exact SQL aggregation on REAL numbers + PII masking on detail rows
	res, err := svc.ExecuteQuery(ctx, created.ID, QueryRequest{
		Query: "SELECT region, ROUND(SUM(budget_usd), 2) AS total_budget, SUM(headcount) AS total_hc FROM q4_budget GROUP BY region ORDER BY total_budget DESC",
	}, "user:test", "", "", "")
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if res.RowCount != 2 {
		t.Fatalf("expected 2 regions, got %d", res.RowCount)
	}
	// US = 210000, CN = 209000.75
	if res.Rows[0][0] != "US" || res.Rows[0][1] != float64(210000) || res.Rows[1][0] != "CN" || res.Rows[1][1] != 209000.75 {
		t.Fatalf("unexpected aggregation results: %+v", res.Rows)
	}

	// Verify PII masking on email column
	det, err := svc.ExecuteQuery(ctx, created.ID, QueryRequest{
		Query: "SELECT department, owner_email FROM q4_budget ORDER BY department LIMIT 1",
	}, "agent:analyst", "analyst", "s1", root)
	if err != nil {
		t.Fatalf("detail query failed: %v", err)
	}
	if len(det.MaskedColumns) != 1 || det.MaskedColumns[0] != "owner_email" {
		t.Fatalf("expected owner_email masked, got %v", det.MaskedColumns)
	}
	if det.Rows[0][1] != "l***@acme.com" {
		t.Fatalf("expected masked email l***@acme.com, got %v", det.Rows[0][1])
	}

	// Verify semantic search finds both table & Chinese glossary term
	hit := SearchSchema(created.DataSourceConfig, snap, "中国区 预算 budget", 5)
	if len(hit.Tables) == 0 || len(hit.Glossary) == 0 {
		t.Fatalf("expected schema + glossary match, got %+v", hit)
	}

	// Verify native SQLite file read-only protection
	sqFile := filepath.Join(root, "ops.sqlite")
	rawDB, err := sql.Open("sqlite", sqFile)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = rawDB.Exec(`CREATE TABLE tickets(id INTEGER PRIMARY KEY, status TEXT, amount REAL); INSERT INTO tickets VALUES(1,'open',99.5),(2,'closed',150.25);`)
	_ = rawDB.Close()

	sqDS, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "Ops SQLite", Driver: DriverSQLite, URL: sqFile}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteQuery(ctx, sqDS.ID, QueryRequest{Query: "DELETE FROM tickets"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected DELETE on SQLite to be blocked")
	}
	sqRes, err := svc.ExecuteQuery(ctx, sqDS.ID, QueryRequest{Query: "SELECT COUNT(*) AS n, SUM(amount) AS total FROM tickets"}, "agent:a", "", "", "")
	if err != nil || sqRes.Rows[0][0] != int64(2) || sqRes.Rows[0][1] != 249.75 {
		t.Fatalf("unexpected SQLite query result: err=%v res=%+v", err, sqRes)
	}
	empty, err := svc.ExecuteQuery(ctx, sqDS.ID, QueryRequest{Query: "SELECT id FROM tickets WHERE 1 = 0"}, "agent:a", "", "", "")
	if err != nil || empty.Rows == nil || len(empty.Rows) != 0 || empty.RowCount != 0 || len(empty.Columns) != 1 {
		t.Fatalf("expected a table with an empty row array: err=%v res=%+v", err, empty)
	}
}

func TestPerTableDisableToggle(t *testing.T) {
	root := t.TempDir()
	sqFile := filepath.Join(root, "multi.sqlite")
	rawDB, err := sql.Open("sqlite", sqFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE orders(id INTEGER PRIMARY KEY, amount REAL);
		CREATE TABLE products(id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE salaries(id INTEGER PRIMARY KEY, base REAL);
		CREATE TABLE audit_logs(id INTEGER PRIMARY KEY, action TEXT);
		INSERT INTO orders VALUES (1, 100.0);
		INSERT INTO products VALUES (1, 'Pro');
		INSERT INTO salaries VALUES (1, 50000.0);
		INSERT INTO audit_logs VALUES (1, 'login');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	svc, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{
		Name:   "Multi Table DB",
		Driver: DriverSQLite,
		URL:    sqFile,
	}})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil || len(snap.Tables) != 4 {
		t.Fatalf("expected 4 synced tables, got err=%v n=%d", err, len(snap.Tables))
	}

	// Disable 2 out of 4 tables (salaries + audit_logs) without re-syncing
	updated, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: DataSourceConfig{
		Name:       ds.Name,
		Driver:     ds.Driver,
		URL:        ds.URL,
		Enabled:    true,
		DenyTables: []string{"salaries", "audit_logs"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if updated.TableCount != 2 || updated.TotalTableCount != 4 {
		t.Fatalf("expected active TableCount=2 and TotalTableCount=4 after disabling 2/4 tables, got %d/%d", updated.TableCount, updated.TotalTableCount)
	}
	if DetectPIIMode("api_token") != MaskRedact || DetectPIIMode("oauth_token") != MaskRedact || DetectPIIMode("bank_account") != MaskPartial {
		t.Fatalf("expected api_token/oauth_token/bank_account to auto-detect PII")
	}

	// Snapshot still keeps all 4 tables for admin UI toggle
	_, cachedSnap, ok := svc.Get(ds.ID)
	if !ok || cachedSnap == nil || len(cachedSnap.Tables) != 4 {
		t.Fatalf("expected cached admin snapshot to retain all 4 tables, got %+v", cachedSnap)
	}

	// Agent schema search (including fallback on non-matching query) only returns the 2 enabled tables
	hit := SearchSchema(updated.DataSourceConfig, cachedSnap, "", 10)
	if len(hit.Tables) != 2 {
		t.Fatalf("expected SearchSchema to return 2 enabled tables, got %+v", hit.Tables)
	}
	for _, tbl := range hit.Tables {
		if tbl.Name == "salaries" || tbl.Name == "audit_logs" {
			t.Fatalf("disabled table %q leaked into SearchSchema", tbl.Name)
		}
	}
	fallbackHit := SearchSchema(updated.DataSourceConfig, cachedSnap, "nonexistent_keyword_xyz", 2)
	if len(fallbackHit.Tables) != 2 {
		t.Fatalf("expected fallback SearchSchema to fill 2 enabled tables, got %d", len(fallbackHit.Tables))
	}

	// Querying a disabled table is blocked; querying an enabled table succeeds
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT * FROM salaries"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected query against disabled table 'salaries' to be blocked")
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT o.id FROM orders o JOIN audit_logs a ON o.id = a.id"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected JOIN against disabled table 'audit_logs' to be blocked")
	}
	okRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT COUNT(*) AS n FROM orders"}, "agent:a", "", "", "")
	if err != nil || okRes.Rows[0][0] != int64(1) {
		t.Fatalf("expected enabled table query to succeed, err=%v res=%+v", err, okRes)
	}

	// Re-enabling salaries immediately restores TableCount=3 and query access without re-syncing
	reEnabled, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: DataSourceConfig{
		Name:       ds.Name,
		Driver:     ds.Driver,
		URL:        ds.URL,
		Enabled:    true,
		DenyTables: []string{"audit_logs"},
	}})
	if err != nil || reEnabled.TableCount != 3 {
		t.Fatalf("expected TableCount=3 after re-enabling salaries, err=%v count=%d", err, reEnabled.TableCount)
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT base FROM salaries"}, "agent:a", "", "", ""); err != nil {
		t.Fatalf("expected re-enabled table 'salaries' to be queryable, got %v", err)
	}
}

func TestMaskPolicyUpdatesCachedSchemaAndQueries(t *testing.T) {
	svc, ds, path := newSQLiteFixture(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("CREATE TABLE assets(token TEXT, currency TEXT, access_token TEXT); INSERT INTO assets VALUES ('USDC','USD','private')"); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	original, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil {
		t.Fatal(err)
	}
	column := func(snap *SchemaSnapshot, name string) ColumnSchema {
		t.Helper()
		for _, table := range snap.Tables {
			if table.Name == "assets" {
				for _, col := range table.Columns {
					if col.Name == name {
						return col
					}
				}
			}
		}
		t.Fatalf("missing column %s", name)
		return ColumnSchema{}
	}
	if column(original, "token").AutoMask != MaskRedact || len(column(original, "currency").Samples) == 0 {
		t.Fatal("expected default token protection and an unmasked currency sample")
	}
	cfg := ds.DataSourceConfig
	cfg.MaskRules = map[string]MaskMode{"assets.token": MaskNone, "assets.currency": MaskRedact}
	if _, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	if column(original, "token").AutoMask != MaskRedact || len(column(original, "currency").Samples) == 0 {
		t.Fatal("changed a previously published schema")
	}
	verify := func(s *Service) {
		t.Helper()
		_, snap, ok := s.Get(ds.ID)
		if !ok || snap == nil || column(snap, "token").AutoMask != MaskNone || column(snap, "currency").AutoMask != MaskRedact || len(column(snap, "currency").Samples) > 0 {
			t.Fatal("cached schema does not match the current mask policy")
		}
		res, err := s.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT token, currency, access_token AS value FROM assets"}, "user:test", "", "", "")
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != "USDC" || res.Rows[0][1] != "[REDACTED]" || res.Rows[0][2] != "[REDACTED]" || len(res.MaskedColumns) != 2 {
			t.Fatalf("query does not match the current mask policy, err=%v", err)
		}
	}
	verify(svc)
	reloaded, err := NewService(svc.root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	verify(reloaded)
}

func TestSQLBrowserPrecision(t *testing.T) {
	for _, tt := range []struct {
		typ      string
		in, want any
	}{
		{"DECIMAL", []byte("123.450000000000000000"), 123.45},
		{"NUMERIC", "0.000000000000000001", 1e-18},
		{"DECIMAL", []byte("0.123456789012345678"), "0.123456789012345678"},
		{"NUMERIC", "-1.000000000000000001", "-1.000000000000000001"},
		{"DECIMAL", "9007199254740993.00", "9007199254740993.00"},
		{"BIGINT", int64(9007199254740991), int64(9007199254740991)},
		{"INT8", int64(-9007199254740993), "-9007199254740993"},
		{"BIGINT UNSIGNED", uint64(18446744073709551615), "18446744073709551615"},
		{"UNSIGNED BIGINT", []byte("18446744073709551615"), "18446744073709551615"},
		{"VARCHAR", []byte("000123"), "000123"},
		{"DOUBLE", "1.5e-4", 0.00015},
		{"NUMERIC", nil, nil},
	} {
		if got := normalizeSQLValue(tt.in, tt.typ); got != tt.want {
			t.Errorf("%s %v: got %T %v, want %T %v", tt.typ, tt.in, got, got, tt.want, tt.want)
		}
	}
}
