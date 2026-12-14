package datasources

import (
	"fmt"
	"testing"
)

// maskSQL validates q, builds a one-row result with the given column names and
// applies SQL result masking. It returns the per-column modes.
func maskSQL(t *testing.T, cfg DataSourceConfig, driver DriverKind, q string, cols ...string) []MaskMode {
	t.Helper()
	check, err := ValidateReadOnlySQL(driver, q, nil, nil)
	if err != nil {
		t.Fatalf("validate %q: %v", q, err)
	}
	res := &QueryResult{}
	row := make([]any, len(cols))
	for i, c := range cols {
		res.Columns = append(res.Columns, ColumnMeta{Name: c})
		row[i] = fmt.Sprintf("x%d-value", i)
	}
	res.Rows = [][]any{row}
	ApplySQLRowMasking(cfg, check, res)
	out := make([]MaskMode, len(cols))
	for i, c := range res.Columns {
		out[i] = c.Masked
		if out[i] == "" {
			out[i] = MaskNone
		}
		if out[i] != MaskNone && res.Rows[0][i] == fmt.Sprintf("x%d-value", i) {
			t.Fatalf("column %q flagged %s but value not masked", c.Name, out[i])
		}
	}
	return out
}

func TestSQLMaskingFollowsExpressions(t *testing.T) {
	auto := DataSourceConfig{ID: "ds", AutoMaskPII: true}
	cases := []struct {
		name   string
		driver DriverKind
		sql    string
		cols   []string
		want   []MaskMode
	}{
		{"alias", DriverMySQL, "SELECT phone AS p FROM users", []string{"p"}, []MaskMode{MaskPartial}},
		{"implicit alias", DriverMySQL, "SELECT u.phone p, u.id FROM users u", []string{"p", "id"}, []MaskMode{MaskPartial, MaskNone}},
		{"function", DriverMySQL, "SELECT CONCAT(phone, '') FROM users", []string{"CONCAT(phone, '')"}, []MaskMode{MaskPartial}},
		{"pg concat", DriverPostgres, "SELECT phone || '' AS x, upper(email) FROM users", []string{"x", "upper"}, []MaskMode{MaskPartial, MaskPartial}},
		{"cast", DriverPostgres, "SELECT phone::text AS t FROM users", []string{"t"}, []MaskMode{MaskPartial}},
		{"case", DriverPostgres, "SELECT CASE WHEN id > 0 THEN email ELSE '' END AS c FROM users", []string{"c"}, []MaskMode{MaskPartial}},
		{"count prefix alias", DriverMySQL, "SELECT phone AS count_x FROM users", []string{"count_x"}, []MaskMode{MaskPartial}},
		{"count-prefixed column", DriverMySQL, "SELECT country_phone FROM users", []string{"country_phone"}, []MaskMode{MaskPartial}},
		{"count exempt", DriverMySQL, "SELECT COUNT(DISTINCT phone) AS phone_count, COUNT(*) FROM users", []string{"phone_count", "COUNT(*)"}, []MaskMode{MaskNone, MaskNone}},
		{"max not exempt", DriverMySQL, "SELECT MAX(phone) FROM users", []string{"MAX(phone)"}, []MaskMode{MaskPartial}},
		{"string literal", DriverMySQL, "SELECT 'phone' AS label, id FROM users", []string{"label", "id"}, []MaskMode{MaskNone, MaskNone}},
		{"select star", DriverMySQL, "SELECT * FROM users", []string{"id", "phone"}, []MaskMode{MaskNone, MaskPartial}},
		{"star with suffix", DriverMySQL, "SELECT *, phone AS z FROM users", []string{"id", "name", "z"}, []MaskMode{MaskNone, MaskNone, MaskPartial}},
		{"derived alias", DriverPostgres, "SELECT p FROM (SELECT phone AS p FROM users) t", []string{"p"}, []MaskMode{MaskPartial}},
		{"derived qualified", DriverPostgres, "SELECT t.p FROM (SELECT phone AS p FROM users) t", []string{"p"}, []MaskMode{MaskPartial}},
		{"derived column list", DriverPostgres, "SELECT a FROM (SELECT phone FROM users) AS t(a)", []string{"a"}, []MaskMode{MaskPartial}},
		{"cte star", DriverPostgres, "WITH c AS (SELECT phone AS p, id FROM users) SELECT * FROM c", []string{"p", "id"}, []MaskMode{MaskPartial, MaskNone}},
		{"cte column list", DriverPostgres, "WITH c(x, y) AS (SELECT id, phone FROM users) SELECT y, x FROM c", []string{"y", "x"}, []MaskMode{MaskPartial, MaskNone}},
		{"nested derived", DriverPostgres, "SELECT q FROM (SELECT z AS q FROM (SELECT lower(email) AS z FROM users) a) b", []string{"q"}, []MaskMode{MaskPartial}},
		{"anonymous expression under star", DriverPostgres, "SELECT * FROM (SELECT upper(phone) FROM users) t", []string{"upper"}, []MaskMode{MaskPartial}},
		{"union branch", DriverPostgres, "SELECT name FROM users UNION SELECT phone FROM users", []string{"name"}, []MaskMode{MaskPartial}},
		{"paren union", DriverPostgres, "(SELECT id, name FROM users) UNION ALL (SELECT id, email FROM users)", []string{"id", "name"}, []MaskMode{MaskNone, MaskPartial}},
		{"whole row", DriverPostgres, "SELECT to_jsonb(u) AS j, u.id FROM users u", []string{"j", "id"}, []MaskMode{MaskRedact, MaskNone}},
		{"whole row star in function", DriverPostgres, "SELECT row_to_json(u.*) FROM users u", []string{"row_to_json"}, []MaskMode{MaskRedact}},
		{"table-named column", DriverPostgres, "SELECT status FROM status", []string{"status"}, []MaskMode{MaskNone}},
		{"unaliased whole row in function", DriverPostgres, "SELECT to_json(users) FROM users", []string{"to_json"}, []MaskMode{MaskRedact}},
		{"scalar subquery", DriverPostgres, "SELECT (SELECT max(phone) FROM users) AS m", []string{"m"}, []MaskMode{MaskPartial}},
		{"strictest wins", DriverMySQL, "SELECT CONCAT(phone, api_key) AS x FROM users", []string{"x"}, []MaskMode{MaskRedact}},
		{"clickhouse", DriverClickHouse, "SELECT channel, count() AS pv, any(user_email) AS e FROM page_views GROUP BY channel", []string{"channel", "pv", "e"}, []MaskMode{MaskNone, MaskNone, MaskPartial}},
		{"explain is name based", DriverPostgres, "EXPLAIN SELECT phone FROM users", []string{"QUERY PLAN"}, []MaskMode{MaskNone}},
	}
	for _, tc := range cases {
		got := maskSQL(t, auto, tc.driver, tc.sql, tc.cols...)
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Errorf("%s: %q column %q = %s, want %s", tc.name, tc.sql, tc.cols[i], got[i], tc.want[i])
			}
		}
	}
}

func TestSQLMaskingTableScopedRules(t *testing.T) {
	cfg := DataSourceConfig{ID: "ds", MaskRules: map[string]MaskMode{"users.phone": MaskHash}}
	got := maskSQL(t, cfg, DriverPostgres, "SELECT u.phone AS a, o.phone AS b FROM users u JOIN orders o ON o.uid = u.id", "a", "b")
	if got[0] != MaskHash || got[1] != MaskNone {
		t.Fatalf("table-scoped rule: got %v", got)
	}
	// Unqualified column: either table could own it -> mask conservatively.
	got = maskSQL(t, cfg, DriverPostgres, "SELECT phone FROM users JOIN orders ON orders.uid = users.id", "phone")
	if got[0] != MaskHash {
		t.Fatalf("unqualified ambiguous column: got %v", got)
	}
	// Whole-row reference to a table with a rule.
	got = maskSQL(t, cfg, DriverPostgres, "SELECT u FROM users u", "u")
	if got[0] != MaskHash {
		t.Fatalf("whole-row reference: got %v", got)
	}
	got = maskSQL(t, cfg, DriverPostgres, "SELECT o FROM orders o", "o")
	if got[0] != MaskNone {
		t.Fatalf("whole-row reference to unmasked table: got %v", got)
	}
	// Masking disabled entirely: nothing changes.
	got = maskSQL(t, DataSourceConfig{ID: "ds"}, DriverPostgres, "SELECT phone FROM users", "phone")
	if got[0] != MaskNone {
		t.Fatalf("masking disabled: got %v", got)
	}
}

func TestValueBasedPIIMasking(t *testing.T) {
	cfg := DataSourceConfig{ID: "ds", AutoMaskPII: true}
	check, err := ValidateReadOnlySQL(DriverMySQL, "SELECT contact, note, n FROM leads", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := &QueryResult{
		Columns: []ColumnMeta{{Name: "contact"}, {Name: "note"}, {Name: "n"}},
		Rows: [][]any{
			{"13812345678", "hello", int64(13812345678)},
			{"bob@example.com", "11010519491231002X is mine", int64(1)},
			{"11010519491231002X", "ok", int64(2)},
		},
	}
	ApplySQLRowMasking(cfg, check, res)
	if res.Columns[0].Masked != MaskPartial || res.Columns[1].Masked != "" || res.Columns[2].Masked != "" {
		t.Fatalf("unexpected column flags: %+v", res.Columns)
	}
	if res.Rows[0][0] != "138****5678" || res.Rows[1][0] != "b***@example.com" || res.Rows[2][0] != "110****02X" {
		t.Fatalf("unexpected masked values: %v", res.Rows)
	}
	if len(res.MaskedColumns) != 1 || res.MaskedColumns[0] != "contact" {
		t.Fatalf("unexpected MaskedColumns: %v", res.MaskedColumns)
	}

	// Value-based detection is part of AutoMaskPII only.
	res2 := &QueryResult{Columns: []ColumnMeta{{Name: "contact"}}, Rows: [][]any{{"13812345678"}}}
	ApplySQLRowMasking(DataSourceConfig{ID: "ds", MaskRules: map[string]MaskMode{"x": MaskHash}}, check, res2)
	if res2.Rows[0][0] != "13812345678" {
		t.Fatalf("value masking must require AutoMaskPII, got %v", res2.Rows[0][0])
	}
}

func TestNameBasedMaskingAggregateExemption(t *testing.T) {
	cfg := DataSourceConfig{ID: "ds", AutoMaskPII: true}
	res := &QueryResult{
		Columns: []ColumnMeta{{Name: "count(phone)"}, {Name: "country_phone"}, {Name: "count_phone"}, {Name: "count(x) || (phone)"}},
		Rows:    [][]any{{int64(3), "13812345678", "13812345678", "x"}},
	}
	ApplyRowMasking(cfg, []string{"users"}, res)
	want := []MaskMode{"", MaskPartial, MaskPartial, MaskPartial}
	for i, w := range want {
		if res.Columns[i].Masked != w {
			t.Errorf("column %q masked=%q want %q", res.Columns[i].Name, res.Columns[i].Masked, w)
		}
	}
}

func TestTableMaskOverridesRespectSourceAndAliases(t *testing.T) {
	cfg := DataSourceConfig{AutoMaskPII: true, MaskRules: map[string]MaskMode{
		"assets.token":        MaskNone,
		"assets.native_token": MaskNone,
		"assets.email":        MaskHash,
		"assets.phone":        MaskRedact,
	}}
	for _, tc := range []struct {
		query string
		name  string
		want  MaskMode
	}{
		{"SELECT token FROM assets", "token", MaskNone},
		{"SELECT * FROM assets", "token", MaskNone},
		{"SELECT native_token FROM assets", "native_token", MaskNone},
		{"SELECT UPPER(a.token) AS symbol FROM app.assets a", "symbol", MaskNone},
		{"SELECT a.token FROM assets a JOIN prices p ON p.id = a.id", "token", MaskNone},
		{"SELECT a.token AS symbol FROM assets a JOIN sessions s ON s.id = a.id", "symbol", MaskNone},
		{"SELECT s.token AS symbol FROM assets a JOIN sessions s ON s.id = a.id", "symbol", MaskRedact},
		{"SELECT token FROM sessions", "token", MaskRedact},
		{"SELECT token FROM assets UNION ALL SELECT token FROM sessions", "token", MaskRedact},
		{"SELECT a.token AS symbol FROM assets a UNION ALL SELECT a.token FROM sessions a", "symbol", MaskRedact},
		{"WITH coins AS (SELECT token FROM assets) SELECT c.token FROM coins c", "token", MaskNone},
		{"SELECT token FROM assets JOIN sessions ON sessions.id = assets.id", "token", MaskRedact},
		{"SELECT access_token AS token FROM assets", "token", MaskRedact},
		{"SELECT CONCAT(token, api_token) AS symbol FROM assets", "symbol", MaskRedact},
		{"SELECT token AS session_token FROM assets", "session_token", MaskRedact},
		{"SELECT token FROM (SELECT refresh_token AS token FROM assets) a", "token", MaskRedact},
		{"SELECT email FROM assets", "email", MaskHash},
		{"SELECT phone FROM assets", "phone", MaskRedact},
		{"SELECT 'value' AS token", "token", MaskRedact},
	} {
		if mode := maskSQL(t, cfg, DriverMySQL, tc.query, tc.name)[0]; mode != tc.want {
			t.Errorf("%s: mask = %q, want %q", tc.query, mode, tc.want)
		}
	}
}

func TestTableMaskOverrideDoesNotDisableValueChecks(t *testing.T) {
	cfg := DataSourceConfig{AutoMaskPII: true, MaskRules: map[string]MaskMode{"assets.token": MaskNone}}
	for _, tables := range [][]string{{"assets"}, {"sessions"}, {"assets", "sessions"}, nil} {
		res := &QueryResult{
			Columns: []ColumnMeta{{Name: "token"}, {Name: "auth_token"}},
			Rows:    [][]any{{"USDC", "credential"}, {"alice@example.com", nil}},
		}
		ApplyRowMasking(cfg, tables, res)
		want := "[REDACTED]"
		if len(tables) == 1 && tables[0] == "assets" {
			want = "USDC"
			if res.Rows[1][0] != "a***@example.com" {
				t.Errorf("value masking lost: %v", res.Rows)
			}
		}
		if res.Rows[0][0] != want || res.Rows[0][1] != "[REDACTED]" {
			t.Errorf("tables %v: unexpected row %v", tables, res.Rows[0])
		}
	}
}
