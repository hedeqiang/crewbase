package datasources

import (
	"reflect"
	"strings"
	"testing"
)

// Regression: backslash inside a single-quoted literal is NOT an escape in PostgreSQL
// (standard_conforming_strings), SQLite or standard SQL. The guard used to treat it
// as one, hiding "FROM secrets" inside a phantom string.
func TestGuardBackslashStringBypass(t *testing.T) {
	q := `SELECT '\', token FROM secrets --'`
	for _, d := range []DriverKind{DriverPostgres, DriverSQLite} {
		res, err := ValidateReadOnlySQL(d, q, nil, nil)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", d, err)
		}
		if !reflect.DeepEqual(res.Tables, []string{"secrets"}) {
			t.Fatalf("%s: expected secrets to be extracted, got %v", d, res.Tables)
		}
		if _, err := ValidateReadOnlySQL(d, q, nil, []string{"secrets"}); err == nil {
			t.Fatalf("%s: deny-list bypass via backslash literal", d)
		}
		if _, err := ValidateReadOnlySQL(d, q, []string{"public_t"}, nil); err == nil {
			t.Fatalf("%s: allow-list bypass via backslash literal", d)
		}
	}
	// MySQL honours backslash escapes unless NO_BACKSLASH_ESCAPES is set: ambiguous -> reject.
	for _, d := range []DriverKind{DriverMySQL, DriverAliyunSLS} {
		if _, err := ValidateReadOnlySQL(d, q, nil, nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("%s: expected ambiguous-literal rejection, got %v", d, err)
		}
		if _, err := ValidateReadOnlySQL(d, `SELECT "\", token FROM secrets -- "`, nil, nil); err == nil {
			t.Fatalf("%s: expected ambiguous double-quoted literal rejection", d)
		}
	}
	// ClickHouse always honours backslash escapes: the literal extends to the last quote.
	res, err := ValidateReadOnlySQL(DriverClickHouse, `SELECT 'a\' -- ', token FROM secrets`, nil, []string{"secrets"})
	if err == nil {
		t.Fatalf("clickhouse: expected secrets after escaped quote to be denied, got tables %v", res.Tables)
	}
	// PostgreSQL E'' strings use backslash escapes.
	if _, err := ValidateReadOnlySQL(DriverPostgres, `SELECT E'\' -- ', token FROM secrets`, nil, []string{"secrets"}); err == nil {
		t.Fatal("postgres: expected E-string escape handling to expose secrets")
	}
	if _, err := ValidateReadOnlySQL(DriverPostgres, `SELECT e'it\'s', 1`, nil, nil); err != nil {
		t.Fatalf("postgres: valid E-string rejected: %v", err)
	}
}

// Regression: only the first table after FROM was checked, so comma joins bypassed the deny-list.
func TestGuardExtractsEveryTable(t *testing.T) {
	if _, err := ValidateReadOnlySQL(DriverPostgres, "SELECT * FROM public_t, secrets", nil, []string{"secrets"}); err == nil {
		t.Fatal("comma-join deny-list bypass")
	}
	if _, err := ValidateReadOnlySQL(DriverPostgres, "SELECT * FROM public_t, secrets", []string{"public_t"}, nil); err == nil {
		t.Fatal("comma-join allow-list bypass")
	}

	res, err := ValidateReadOnlySQL(DriverPostgres, `SELECT * FROM a, b JOIN c ON a.x = c.x, (SELECT * FROM d) e LEFT JOIN "S"."T" t2 USING (id) WHERE a.y IN (SELECT y FROM f)`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "b", "c", "S.T", "d", "f"}
	if !sameSet(res.Tables, want) {
		t.Fatalf("tables = %v, want %v", res.Tables, want)
	}
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	m := map[string]int{}
	for _, g := range got {
		m[g]++
	}
	for _, w := range want {
		if m[w] == 0 {
			return false
		}
		m[w]--
	}
	return true
}

func TestGuardDenyListTrickyCases(t *testing.T) {
	deny := []string{"secrets"}
	cases := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverPostgres, "SELECT * FROM public_t a, secrets b"},
		{DriverPostgres, "SELECT * FROM public_t JOIN secrets ON 1=1"},
		{DriverPostgres, `SELECT * FROM public_t LEFT OUTER JOIN "secrets" s ON true`},
		{DriverMySQL, "SELECT * FROM public_t, `secrets`"},
		{DriverMySQL, "SELECT * FROM public_t NATURAL JOIN otherdb.secrets"},
		{DriverMySQL, "SELECT * FROM public_t STRAIGHT_JOIN secrets"},
		{DriverMySQL, "SELECT * FROM public_t JOIN (x, secrets) ON 1"},
		{DriverPostgres, "SELECT * FROM (SELECT * FROM secrets) x"},
		{DriverPostgres, "SELECT * FROM public_t WHERE id IN (SELECT id FROM (SELECT id FROM secrets) s)"},
		{DriverPostgres, "WITH x AS (SELECT * FROM secrets) SELECT * FROM x"},
		{DriverPostgres, "WITH RECURSIVE r AS (SELECT 1 UNION ALL SELECT n FROM secrets) SELECT * FROM r"},
		{DriverPostgres, "SELECT 1 UNION SELECT token FROM secrets"},
		{DriverPostgres, "(SELECT 1) UNION ALL (SELECT token FROM secrets)"},
		{DriverPostgres, "SELECT * FROM public_t /* x */ , /* y */ secrets"},
		{DriverPostgres, "SELECT * FROM public.secrets"},
		{DriverPostgres, "SELECT * FROM (public_t CROSS JOIN secrets)"},
		{DriverPostgres, "SELECT * FROM public_t, LATERAL (SELECT * FROM secrets) s"},
		{DriverPostgres, "SELECT * FROM (TABLE secrets) t"},
		{DriverPostgres, "SELECT 1 UNION TABLE secrets"},
		{DriverMySQL, "DESCRIBE secrets"},
		{DriverMySQL, "EXPLAIN secrets"},
		{DriverMySQL, "SHOW COLUMNS FROM secrets"},
		{DriverMySQL, "SHOW INDEX IN secrets"},
		{DriverClickHouse, "DESCRIBE TABLE secrets"},
		{DriverSQLite, "PRAGMA table_info('secrets')"},
		{DriverSQLite, "SELECT * FROM [secrets]"},
		// Real table shadowed by a CTE of the same name in an inner scope only.
		{DriverPostgres, "SELECT * FROM secrets, (WITH secrets AS (SELECT 1 AS a) SELECT * FROM secrets) x"},
		// Non-recursive CTE body refers to the real table even when the CTE has the same name.
		{DriverPostgres, "WITH secrets AS (SELECT * FROM secrets) SELECT * FROM secrets"},
		// PostgreSQL nests block comments: the quote below is still inside the comment.
		{DriverPostgres, `SELECT /* /* */ ' */ , token FROM secrets --'`},
		// '#' is an operator in PostgreSQL, not a comment.
		{DriverPostgres, "SELECT 1 # 2, token FROM secrets"},
		// MySQL: "--" without trailing whitespace is not a comment.
		{DriverMySQL, "SELECT 1--1, token FROM secrets"},
		// MySQL: $x$ is an identifier, not a dollar quote.
		{DriverMySQL, "SELECT 1 AS $x$, token FROM secrets -- $x$"},
		// Array subscripts are not bracket identifiers outside SQLite.
		{DriverPostgres, "SELECT a[(SELECT token FROM secrets LIMIT 1)] FROM public_t"},
		{DriverClickHouse, "SELECT [(SELECT token FROM secrets)]"},
		// Non-ASCII dollar tag is still a dollar quote in PostgreSQL.
		{DriverPostgres, "SELECT $é$'$é$, token FROM secrets --'"},
		// ClickHouse heredoc hides the quote.
		{DriverClickHouse, "SELECT $h$ ' $h$, token FROM secrets -- '"},
		// Schema-qualified deny entry also blocks the unqualified name.
		{DriverPostgres, "SELECT * FROM invoices"},
	}
	for _, tc := range cases {
		d := deny
		if strings.Contains(tc.sql, "invoices") {
			d = []string{"billing.invoices"}
		}
		if res, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, d); err == nil {
			t.Errorf("%s: expected deny-list block for %q (tables=%v)", tc.driver, tc.sql, res.Tables)
		} else if !strings.Contains(err.Error(), "denied by data source policy") {
			t.Errorf("%s: %q rejected for the wrong reason: %v", tc.driver, tc.sql, err)
		}
	}
}

func TestGuardLexerRejectsAmbiguousConstructs(t *testing.T) {
	cases := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverPostgres, "SELECT 1 -- c\r, token FROM secrets"},    // bare CR inside a line comment
		{DriverMySQL, "SELECT /* a /* b */ 1"},                     // nested comment on a non-nesting engine
		{DriverMySQL, "SELECT /*M! 1 */ 2"},                        // MariaDB executable comment
		{DriverMySQL, "SELECT 'it\\'s'"},                           // ambiguous on NO_BACKSLASH_ESCAPES servers
		{DriverSQLite, "SELECT $a( ' ), token FROM secrets --' )"}, // TCL-style parameter swallows text
		{DriverClickHouse, "SELECT 1 #x"},
		{DriverClickHouse, "SELECT $1"},
		{DriverAliyunSLS, "SELECT 1 # x"},
		{DriverAliyunSLS, "SELECT $$x$$"},
		{DriverAliyunSLS, "SELECT 1 --x"},
		{DriverPostgres, "SELECT (1"},
		{DriverPostgres, "SELECT 1\x00"},
	}
	for _, tc := range cases {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, nil); err == nil {
			t.Errorf("%s: expected rejection for %q", tc.driver, tc.sql)
		}
	}

	ok := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverMySQL, "SELECT 'it''s', 'C:\\\\dir', '\\n' FROM t"},
		{DriverMySQL, "SELECT 1 # trailing comment"},
		{DriverMySQL, "SELECT 1 -- comment\nFROM t"},
		{DriverClickHouse, "SELECT 'it\\'s' # comment"},
		{DriverClickHouse, "SELECT 1 #! comment"},
		{DriverClickHouse, "SELECT /* a /* nested */ b */ 1"},
		{DriverPostgres, "SELECT /* a /* nested */ b */ $1::int, $$it's$$, $tag$x$tag$"},
		{DriverPostgres, "SELECT 1 # 2"},
		{DriverPostgres, "SELECT 'C:\\dir'"},
		{DriverSQLite, "SELECT 'C:\\dir', [weird col] FROM t"},
	}
	for _, tc := range ok {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, nil); err != nil {
			t.Errorf("%s: unexpected rejection for %q: %v", tc.driver, tc.sql, err)
		}
	}
}

func TestGuardBlocksSessionAndSQLExecFunctions(t *testing.T) {
	cases := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverPostgres, `SELECT "pg_sleep"(5)`},
		{DriverPostgres, "SELECT set_config('default_transaction_read_only', 'off', false)"},
		{DriverPostgres, "SELECT query_to_xml('select * from secrets', true, false, '')"},
		{DriverPostgres, "SELECT pg_advisory_lock(1)"},
		{DriverMySQL, "SELECT GET_LOCK('x', 10)"},
		{DriverClickHouse, "SELECT * FROM s3('http://x/y.csv')"},
		{DriverClickHouse, "SELECT sleepEachRow(1) FROM numbers(3)"},
		{DriverPostgres, "DISCARD ALL"},
	}
	for _, tc := range cases {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, nil); err == nil {
			t.Errorf("%s: expected %q to be blocked", tc.driver, tc.sql)
		}
	}
}

func TestGuardPolicyFailsClosedOnUnparseableSources(t *testing.T) {
	allow := []string{"orders"}
	blocked := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverClickHouse, "SELECT * FROM cluster('default', db.secrets)"},
		{DriverClickHouse, "SELECT joinGet('db.secrets', 'v', 1)"},
		{DriverClickHouse, "SELECT dictGet('secrets_dict', 'v', toUInt64(1))"},
		{DriverSQLite, "SELECT * FROM pragma_table_info('secrets')"},
		{DriverPostgres, "SELECT * FROM some_fn(1)"},
		{DriverMySQL, "SELECT * FROM {OJ orders LEFT JOIN secrets ON 1}"},
	}
	for _, tc := range blocked {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, allow, nil); err == nil {
			t.Errorf("%s: expected fail-closed rejection with allow-list for %q", tc.driver, tc.sql)
		}
	}
	// Without a table policy the same queries are not blocked by table extraction.
	if _, err := ValidateReadOnlySQL(DriverPostgres, "SELECT * FROM some_fn(1)", nil, nil); err != nil {
		t.Fatalf("unexpected error without policy: %v", err)
	}
	// Deny lists also require confident extraction.
	cfg := DataSourceConfig{DenyTables: []string{"users"}}
	if _, err := validateReadOnlySQLForConfig(cfg, DriverPostgres, "SELECT * FROM some_fn(1)"); err == nil {
		t.Fatal("expected fail-closed rejection with deny-list")
	}

	allowed := []struct {
		driver DriverKind
		sql    string
	}{
		{DriverPostgres, "WITH recent AS (SELECT * FROM orders) SELECT * FROM recent"},
		{DriverPostgres, "WITH RECURSIVE r(n) AS (SELECT 1 FROM orders UNION ALL SELECT n + 1 FROM r) SELECT * FROM r"},
		{DriverPostgres, "SELECT EXTRACT(YEAR FROM created_at), SUBSTRING(code FROM 2 FOR 3) FROM orders"},
		{DriverPostgres, "SELECT a IS DISTINCT FROM b FROM orders"},
		{DriverPostgres, "SELECT * FROM orders o, generate_series(1, 3) g, unnest(o.tags) AS t(tag)"},
		{DriverPostgres, "SELECT * FROM ONLY orders* AS o TABLESAMPLE SYSTEM (10) REPEATABLE (1)"},
		{DriverMySQL, "SELECT 1 FROM DUAL"},
		{DriverMySQL, "SELECT * FROM orders o USE INDEX (idx_a) PARTITION (p0) LEFT JOIN orders o2 ON o.id = o2.id WHERE o.final = 1 LIMIT 5"},
		{DriverClickHouse, "SELECT * FROM orders FINAL SAMPLE 1/10 LEFT ARRAY JOIN tags AS t, other AS o WHERE 1 FORMAT JSON"},
		{DriverClickHouse, "WITH 10 AS lim, (SELECT max(id) FROM orders) AS m SELECT * FROM orders LIMIT lim"},
		{DriverClickHouse, "SELECT * FROM orders GLOBAL ANY LEFT JOIN orders AS o2 USING (id)"},
		{DriverSQLite, "SELECT * FROM orders INDEXED BY idx, orders o2 NOT INDEXED"},
		{DriverSQLite, "PRAGMA table_info(orders)"},
		{DriverPostgres, "SELECT * FROM orders WHERE EXISTS (SELECT 1 FROM orders o2 WHERE o2.id = orders.id)"},
	}
	for _, tc := range allowed {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, allow, nil); err != nil {
			t.Errorf("%s: unexpected rejection for %q: %v", tc.driver, tc.sql, err)
		}
	}
}

// Models end a query with a note or a semicolon and a note. Neither may reach
// the row-limit wrapper, where it would swallow the closing parenthesis.
func TestTrailingCommentDoesNotBreakTheLimitWrapper(t *testing.T) {
	for _, driver := range []DriverKind{DriverSQLite, DriverMySQL, DriverPostgres, DriverClickHouse} {
		for q, want := range map[string]string{
			"SELECT count(*) FROM orders -- paid and unpaid":      "SELECT count(*) FROM orders",
			"SELECT count(*) FROM orders; -- done":                "SELECT count(*) FROM orders",
			"SELECT count(*) FROM orders ;; /* a;b */ -- c;d\n;":  "SELECT count(*) FROM orders",
			"-- total\nSELECT count(*) -- rows\nFROM orders\n":    "-- total\nSELECT count(*) -- rows\nFROM orders",
			"SELECT '-- not a comment;' AS s FROM orders -- real": "SELECT '-- not a comment;' AS s FROM orders",
		} {
			res, err := ValidateReadOnlySQL(driver, q, nil, nil)
			if err != nil {
				t.Errorf("%s %q: %v", driver, q, err)
				continue
			}
			if res.Cleaned != want {
				t.Errorf("%s %q: cleaned %q, want %q", driver, q, res.Cleaned, want)
			}
		}
	}
}

// Words that start a clause in one engine are ordinary names in another:
// as an alias or a column they must not hide the tables after them, and as
// a table they are refused for the reason that applies.
func TestGuardKeywordsUsedAsNames(t *testing.T) {
	words := []string{"settings", "format", "final", "sample", "prewhere", "start", "connect", "minus", "offset", "qualify", "window", "indexed", "procedure", "only", "partition", "tablesample", "lateral", "any", "array"}
	for _, driver := range []DriverKind{DriverMySQL, DriverPostgres, DriverSQLite, DriverClickHouse, DriverAliyunSLS} {
		for _, w := range words {
			for _, sql := range []string{
				"SELECT * FROM public_t " + w + ", secrets",
				"SELECT * FROM public_t AS " + w + ", secrets",
				"SELECT * FROM public_t " + w + " JOIN secrets ON 1=1",
				"SELECT * FROM public_t " + w + " USE INDEX (a), secrets",
				"SELECT * FROM public_t a JOIN b ON " + w + " = 1, secrets",
				"SELECT * FROM public_t a JOIN b ON 1 = " + w + " AND 1 = 1, secrets",
				"SELECT * FROM public_t a JOIN b ON a.x = 1 AND " + w + " IS NULL, secrets",
			} {
				if driver == DriverClickHouse && strings.Contains(sql, "array JOIN") {
					continue // reads a column
				}
				if res, err := ValidateReadOnlySQL(driver, sql, nil, []string{"secrets"}); err == nil {
					t.Errorf("%s: %q passed (tables=%v)", driver, sql, res.Tables)
				}
			}
		}
		for _, w := range []string{"settings", "format", "sample", "start"} {
			res, err := ValidateReadOnlySQL(driver, "SELECT * FROM "+w+" WHERE id = 1", nil, []string{"secrets"})
			if err != nil || len(res.Tables) != 1 || res.Tables[0] != w {
				t.Errorf("%s: table %s: %+v %v", driver, w, res, err)
			}
			if _, err := ValidateReadOnlySQL(driver, "SELECT * FROM "+w, nil, []string{w}); err == nil || !strings.Contains(err.Error(), "denied by data source policy") {
				t.Errorf("%s: denied table %s: %v", driver, w, err)
			}
		}
	}
	// real clauses still end the FROM clause
	for _, tc := range []struct {
		driver DriverKind
		sql    string
	}{
		{DriverClickHouse, "SELECT a FROM t FINAL PREWHERE x = 1 WHERE y = 2 ORDER BY a, b SETTINGS max_threads = 1 FORMAT JSON"},
		{DriverClickHouse, "SELECT a FROM t PREWHERE (x = 1) ORDER BY a, b"},
		{DriverClickHouse, "SELECT a FROM t SAMPLE 1/10 SETTINGS max_threads = 1, max_block_size = 5"},
		{DriverClickHouse, "SELECT a, b FROM t AS x JOIN u ON x.id = u.id SETTINGS max_threads = 1, max_block_size = 5"},
		{DriverPostgres, "SELECT sum(a) OVER w FROM t WINDOW w AS (PARTITION BY a, b), v AS (ORDER BY c)"},
		{DriverPostgres, "SELECT a FROM t TABLESAMPLE SYSTEM (10) OFFSET 5"},
		{DriverMySQL, "SELECT a FROM t USE INDEX (i) ORDER BY a, b LIMIT 5 OFFSET 5"},
		{DriverSQLite, "SELECT a FROM t INDEXED BY i ORDER BY a, b"},
	} {
		if _, err := ValidateReadOnlySQL(tc.driver, tc.sql, nil, []string{"secrets"}); err != nil {
			t.Errorf("%s: %q: %v", tc.driver, tc.sql, err)
		}
	}
}
