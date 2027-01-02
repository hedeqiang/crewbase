package datasources

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// openSQLDB opens a private, unpooled *sql.DB (used for one-off connection tests).
// Queries go through sqlPoolCache.acquire instead.
func openSQLDB(ctx context.Context, conn ResolvedConn) (*sql.DB, string, error) {
	spec, err := buildSQLOpenSpec(ctx, conn)
	if err != nil {
		return nil, "", err
	}
	db, err := spec.open()
	if err != nil {
		return nil, "", err
	}
	name := map[DriverKind]string{DriverMySQL: "mysql", DriverPostgres: "pgx", DriverClickHouse: "clickhouse", DriverSQLite: "sqlite"}[conn.Config.Driver]
	return db, name, nil
}

func buildMySQLDSN(conn ResolvedConn) (string, error) {
	c := conn.Config
	host := strings.TrimSpace(c.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.Port
	if port <= 0 {
		port = 3306
	}
	mc := mysql.NewConfig()
	mc.User = c.Username
	mc.Passwd = conn.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(host, strconv.Itoa(port))
	mc.DBName = c.Database
	mc.ParseTime = true
	mc.Loc = time.UTC
	mc.Timeout = minDur(conn.Timeout, 10*time.Second)
	mc.ReadTimeout = conn.Timeout
	mc.WriteTimeout = 10 * time.Second
	mc.MultiStatements = false
	mc.AllowNativePasswords = true
	mc.Params = map[string]string{
		"charset": "utf8mb4",
	}
	switch strings.ToLower(c.TLSMode) {
	case "require":
		mc.TLSConfig = "true"
	case "skip-verify":
		mc.TLSConfig = "skip-verify"
	case "prefer":
		mc.TLSConfig = "preferred"
	default:
		mc.TLSConfig = "false"
	}
	return mc.FormatDSN(), nil
}

func buildPostgresDSN(conn ResolvedConn) (string, error) {
	c := conn.Config
	host := strings.TrimSpace(c.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.Port
	if port <= 0 {
		port = 5432
	}
	dbName := c.Database
	if dbName == "" {
		dbName = "postgres"
	}
	u := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   "/" + dbName,
	}
	if c.Username != "" {
		if conn.Password != "" {
			u.User = url.UserPassword(c.Username, conn.Password)
		} else {
			u.User = url.User(c.Username)
		}
	}
	q := url.Values{}
	ssl := strings.ToLower(strings.TrimSpace(c.TLSMode))
	switch ssl {
	case "require", "verify-ca", "verify-full":
		q.Set("sslmode", ssl)
	case "skip-verify":
		q.Set("sslmode", "require")
	case "prefer":
		q.Set("sslmode", "prefer")
	default:
		q.Set("sslmode", "disable")
	}
	q.Set("connect_timeout", "10")
	// Session-level read-only lock & statement timeout enforced by PostgreSQL itself!
	q.Set("default_transaction_read_only", "on")
	// Pin standard string semantics: the read-only guard lexes '...' without backslash
	// escapes for PostgreSQL, so the server must agree.
	q.Set("standard_conforming_strings", "on")
	q.Set("statement_timeout", strconv.Itoa(int(conn.Timeout.Milliseconds())))
	if c.Schema != "" {
		q.Set("search_path", c.Schema)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c DataSourceConfig) csvFile() string {
	if c.Driver != DriverSQLite {
		return ""
	}
	// If CSVPath is set (or URL ends with .csv/.tsv), auto-import into a cached SQLite DB.
	srcCSV := strings.TrimSpace(c.CSVPath)
	if srcCSV == "" {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(c.URL)))
		if ext == ".csv" || ext == ".tsv" {
			srcCSV = strings.TrimSpace(c.URL)
		}
	}
	return srcCSV
}

func resolveSQLitePath(ctx context.Context, conn ResolvedConn) (string, error) {
	c := conn.Config
	if srcCSV := c.csvFile(); srcCSV != "" {
		return ensureCSVSQLite(ctx, conn.DataRoot, c.ID, srcCSV)
	}
	p := strings.TrimSpace(c.URL)
	if p == "" {
		p = strings.TrimSpace(c.Database)
	}
	if p == "" {
		return "", errors.New("SQLite file path or CSV path is required")
	}
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("SQLite file not accessible: %w", err)
	}
	return p, nil
}

// A connection can switch between files with identical names and timestamps.
// Keep separate paths so in-flight queries cannot open another file's cache.
func csvCachePath(root, id, path string) string {
	key := sha256.Sum256([]byte(id + "\x00" + path + "\x00" + csvImportVersion))
	return filepath.Join(root, "datasources", "csv", fmt.Sprintf("%x.sqlite", key))
}

// csvImportVersion is part of the cache name. A cache is otherwise rebuilt
// only when the CSV changes, so one imported under older rules (codes and
// phone numbers stored as INTEGER) would be served for
// good. Change it whenever the import decides types differently.
const csvImportVersion = "2"

var csvMobileValue = regexp.MustCompile(`^(\+?86[ -]?)?1[3-9][0-9]{9}$`)

// oldCSVCachePath is where the import before csvImportVersion kept its cache.
func oldCSVCachePath(root, id, path string) string {
	key := sha256.Sum256([]byte(id + "\x00" + path))
	return filepath.Join(root, "datasources", "csv", fmt.Sprintf("%x.sqlite", key))
}

// ensureCSVSQLite imports a CSV/TSV file into a cached SQLite database with accurate
// INTEGER/REAL/TEXT type inference, rebuilding automatically when the CSV mtime changes.
func ensureCSVSQLite(ctx context.Context, dataRoot, id, csvPath string) (string, error) {
	st, err := os.Stat(csvPath)
	if err != nil {
		return "", fmt.Errorf("CSV file not accessible: %w", err)
	}
	dbPath := csvCachePath(dataRoot, id, csvPath)
	cacheDir := filepath.Dir(dbPath)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	if dbSt, err := os.Stat(dbPath); err == nil && dbSt.ModTime().Equal(st.ModTime()) {
		return dbPath, nil
	}
	_ = os.Remove(oldCSVCachePath(dataRoot, id, csvPath))

	f, err := os.Open(csvPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	// Strip UTF-8 BOM if present
	var bom [3]byte
	n, _ := io.ReadFull(f, bom[:])
	if !(n == 3 && bom[0] == 0xEF && bom[1] == 0xBB && bom[2] == 0xBF) {
		_, _ = f.Seek(0, io.SeekStart)
	}

	r := csv.NewReader(f)
	if strings.EqualFold(filepath.Ext(csvPath), ".tsv") {
		r.Comma = '\t'
	}
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	records, err := r.ReadAll()
	if err != nil {
		return "", fmt.Errorf("parse CSV %s: %w", filepath.Base(csvPath), err)
	}
	if len(records) == 0 {
		return "", errors.New("CSV file is empty")
	}

	headers := make([]string, len(records[0]))
	seen := map[string]int{}
	for i, h := range records[0] {
		name := sanitizeIdent(strings.TrimSpace(h))
		if name == "" {
			name = fmt.Sprintf("col_%d", i+1)
		}
		if cnt := seen[strings.ToLower(name)]; cnt > 0 {
			seen[strings.ToLower(name)] = cnt + 1
			name = fmt.Sprintf("%s_%d", name, cnt+1)
		} else {
			seen[strings.ToLower(name)] = 1
		}
		headers[i] = name
	}

	// Infer column types across data rows: INTEGER -> REAL -> TEXT
	colTypes := make([]string, len(headers))
	for i := range colTypes {
		colTypes[i] = "INTEGER"
	}
	hasVal := make([]bool, len(headers))
	// notMobile[i]: some value of the column is not a mobile number.
	notMobile := make([]bool, len(headers))
	dataRows := records[1:]
	for _, row := range dataRows {
		for i := 0; i < len(headers) && i < len(row); i++ {
			v := strings.TrimSpace(row[i])
			if v == "" || strings.EqualFold(v, "null") || strings.EqualFold(v, "na") {
				continue
			}
			hasVal[i] = true
			if !notMobile[i] && !csvMobileValue.MatchString(v) {
				notMobile[i] = true
			}
			if colTypes[i] == "TEXT" {
				continue
			}
			if csvCode(v) {
				colTypes[i] = "TEXT"
				continue
			}
			if colTypes[i] == "INTEGER" {
				if _, err := strconv.ParseInt(v, 10, 64); err == nil {
					continue
				}
				colTypes[i] = "REAL"
			}
			if colTypes[i] == "REAL" {
				if fval, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(fval) && !math.IsInf(fval, 0) {
					continue
				}
				colTypes[i] = "TEXT"
			}
		}
	}
	for i := range colTypes {
		// A column of nothing but mobile numbers is a column of identifiers
		// regardless of its header (联系方式, contact). Keep it as text.
		if !hasVal[i] || !notMobile[i] {
			colTypes[i] = "TEXT"
		}
	}

	tmp, err := os.CreateTemp(cacheDir, "import-*.sqlite")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Close(); err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		return "", err
	}
	defer db.Close()

	base := strings.TrimSuffix(filepath.Base(csvPath), filepath.Ext(csvPath))
	tableName := sanitizeIdent(base)
	if tableName == "" {
		tableName = "data"
	}

	var colDefs []string
	var ph []string
	for i, h := range headers {
		colDefs = append(colDefs, fmt.Sprintf(`"%s" %s`, h, colTypes[i]))
		ph = append(ph, "?")
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE "%s" (%s)`, tableName, strings.Join(colDefs, ", "))); err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	stmt, err := tx.PrepareContext(ctx, fmt.Sprintf(`INSERT INTO "%s" VALUES (%s)`, tableName, strings.Join(ph, ", ")))
	if err != nil {
		_ = tx.Rollback()
		return "", err
	}
	for _, row := range dataRows {
		args := make([]any, len(headers))
		for i := range headers {
			if i >= len(row) {
				args[i] = nil
				continue
			}
			v := strings.TrimSpace(row[i])
			// Preserve literal NA in text (e.g. a region code). Numeric
			// inference skipped it, so it must not turn into a zero here.
			if v == "" || strings.EqualFold(v, "null") || (colTypes[i] != "TEXT" && strings.EqualFold(v, "na")) {
				args[i] = nil
				continue
			}
			switch colTypes[i] {
			case "INTEGER":
				n, _ := strconv.ParseInt(v, 10, 64)
				args[i] = n
			case "REAL":
				fval, _ := strconv.ParseFloat(v, 64)
				args[i] = fval
			default:
				args[i] = v
			}
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return "", err
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if err := db.Close(); err != nil {
		return "", err
	}
	if err := os.Chtimes(tmpPath, st.ModTime(), st.ModTime()); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, dbPath); err != nil {
		return "", err
	}
	return dbPath, nil
}

// csvCode reports whether v is written as digits but is an identifier, not
// a quantity, so storing it as a number would change it: a leading zero
// ("0003", a postcode, a phone number with its trunk prefix) would be
// dropped, and a whole number beyond int64 (a 20-digit order number) would
// be rounded to a float. One such value keeps the whole column as text.
func csvCode(v string) bool {
	digits := strings.TrimLeft(v, "+-")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return false
	}
	if len(digits) > 1 && digits[0] == '0' {
		return true
	}
	_, err := strconv.ParseInt(v, 10, 64)
	return err != nil
}

func sanitizeIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r >= 0x80 {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out != "" && out[0] >= '0' && out[0] <= '9' {
		out = "t_" + out
	}
	return out
}

func testSQL(ctx context.Context, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	db, _, err := openSQLDB(tctx, conn)
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	defer db.Close()

	if err := db.PingContext(tctx); err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}

	var ver string
	var tblCount int
	priv := "readonly"
	switch conn.Config.Driver {
	case DriverMySQL:
		_ = db.QueryRowContext(tctx, "SELECT VERSION()").Scan(&ver)
		if conn.Config.Database != "" {
			_ = db.QueryRowContext(tctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ?", conn.Config.Database).Scan(&tblCount)
		}
		priv = checkMySQLPrivilege(tctx, db)
	case DriverPostgres:
		_ = db.QueryRowContext(tctx, "SHOW server_version").Scan(&ver)
		_ = db.QueryRowContext(tctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog','information_schema')").Scan(&tblCount)
		priv = checkPGPrivilege(tctx, db)
	case DriverSQLite:
		_ = db.QueryRowContext(tctx, "SELECT sqlite_version()").Scan(&ver)
		_ = db.QueryRowContext(tctx, "SELECT COUNT(*) FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%'").Scan(&tblCount)
		priv = "readonly"
	}

	return TestResult{
		OK:            true,
		LatencyMs:     time.Since(start).Milliseconds(),
		Version:       ver,
		TableCount:    tblCount,
		PrivilegeNote: priv,
	}
}

func checkMySQLPrivilege(ctx context.Context, db *sql.DB) string {
	rows, err := db.QueryContext(ctx, "SHOW GRANTS FOR CURRENT_USER()")
	if err != nil {
		return "readonly"
	}
	defer rows.Close()
	for rows.Next() {
		var grant string
		if err := rows.Scan(&grant); err == nil {
			up := strings.ToUpper(grant)
			if strings.Contains(up, "ALL PRIVILEGES") || strings.Contains(up, "INSERT") || strings.Contains(up, "UPDATE") || strings.Contains(up, "DELETE") || strings.Contains(up, "DROP") {
				return "writable_guarded"
			}
		}
	}
	return "readonly"
}

func checkPGPrivilege(ctx context.Context, db *sql.DB) string {
	var isSuper, canCreate bool
	err := db.QueryRowContext(ctx, "SELECT rolsuper, rolcreatedb FROM pg_roles WHERE rolname = current_user").Scan(&isSuper, &canCreate)
	if err == nil && (isSuper || canCreate) {
		return "writable_guarded"
	}
	return "readonly"
}

func syncSQLSchema(ctx context.Context, pools *sqlPoolCache, conn ResolvedConn) (*SchemaSnapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, maxDur(conn.Timeout, 30*time.Second))
	defer cancel()

	db, release, err := pools.acquire(tctx, conn)
	if err != nil {
		return nil, err
	}
	defer release()

	var tables []TableSchema
	switch conn.Config.Driver {
	case DriverMySQL:
		tables, err = introspectMySQL(tctx, db, conn.Config)
	case DriverPostgres:
		tables, err = introspectPostgres(tctx, db, conn.Config)
	case DriverSQLite:
		tables, err = introspectSQLite(tctx, db, conn.Config)
	default:
		return nil, fmt.Errorf("unsupported SQL driver %q", conn.Config.Driver)
	}
	if err != nil {
		return nil, err
	}

	// Retain all introspected tables in the cached admin snapshot so users can visually
	// toggle individual tables off/on without re-syncing. Runtime agent search, describe,
	// query guard, and enum sampling strictly enforce AllowTables / DenyTables.
	sampleEnumValues(tctx, db, conn.Config, tables)

	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

func introspectMySQL(ctx context.Context, db *sql.DB, cfg DataSourceConfig) ([]TableSchema, error) {
	dbName := cfg.Database
	if dbName == "" {
		_ = db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&dbName)
	}
	if dbName == "" {
		return nil, errors.New("MySQL database name is required for schema sync")
	}

	rows, err := db.QueryContext(ctx, `
		SELECT table_name, table_type, COALESCE(table_comment, ''), COALESCE(table_rows, 0)
		FROM information_schema.tables
		WHERE table_schema = ?
		ORDER BY table_name
		LIMIT 300`, dbName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tables []TableSchema
	idxByName := map[string]int{}
	for rows.Next() {
		var name, typ, comment string
		var rc int64
		if err := rows.Scan(&name, &typ, &comment, &rc); err != nil {
			return nil, err
		}
		kind := "table"
		if strings.Contains(strings.ToUpper(typ), "VIEW") {
			kind = "view"
		}
		idxByName[name] = len(tables)
		tables = append(tables, TableSchema{Name: name, Kind: kind, Comment: comment, RowCount: rc})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Foreign keys
	fks := map[string]string{}
	fkRows, err := db.QueryContext(ctx, `
		SELECT table_name, column_name, referenced_table_name, referenced_column_name
		FROM information_schema.key_column_usage
		WHERE table_schema = ? AND referenced_table_name IS NOT NULL`, dbName)
	if err == nil {
		defer fkRows.Close()
		for fkRows.Next() {
			var t, c, rt, rc string
			if fkRows.Scan(&t, &c, &rt, &rc) == nil {
				fks[t+"."+c] = rt + "." + rc
			}
		}
	}

	// Columns
	cRows, err := db.QueryContext(ctx, `
		SELECT table_name, column_name, column_type, is_nullable, column_key, COALESCE(column_comment, '')
		FROM information_schema.columns
		WHERE table_schema = ?
		ORDER BY table_name, ordinal_position`, dbName)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()
	for cRows.Next() {
		var t, c, ct, nul, key, comment string
		if err := cRows.Scan(&t, &c, &ct, &nul, &key, &comment); err != nil {
			continue
		}
		i, ok := idxByName[t]
		if !ok {
			continue
		}
		pk := key == "PRI"
		if pk {
			tables[i].PrimaryKey = append(tables[i].PrimaryKey, c)
		}
		tables[i].Columns = append(tables[i].Columns, ColumnSchema{
			Name:       c,
			Type:       ct,
			Nullable:   nul == "YES",
			PrimaryKey: pk,
			Indexed:    key != "",
			ForeignKey: fks[t+"."+c],
			Comment:    comment,
		})
	}
	if err := cRows.Err(); err != nil {
		return nil, err
	}
	return tables, nil
}

func introspectPostgres(ctx context.Context, db *sql.DB, cfg DataSourceConfig) ([]TableSchema, error) {
	schemaFilter := "n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')"
	var args []any
	if strings.TrimSpace(cfg.Schema) != "" {
		schemaFilter = "n.nspname = $1"
		args = append(args, strings.TrimSpace(cfg.Schema))
	}

	q := fmt.Sprintf(`
		SELECT n.nspname, c.relname, c.relkind, COALESCE(obj_description(c.oid, 'pg_class'), ''), COALESCE(c.reltuples::bigint, 0)
		FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE %s AND c.relkind IN ('r', 'p', 'v', 'm')
		ORDER BY n.nspname, c.relname
		LIMIT 300`, schemaFilter)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tables []TableSchema
	idxByKey := map[string]int{}
	for rows.Next() {
		var ns, name, rk, comment string
		var rc int64
		if err := rows.Scan(&ns, &name, &rk, &comment, &rc); err != nil {
			return nil, err
		}
		if rc < 0 {
			rc = 0
		}
		full := name
		if ns != "public" {
			full = ns + "." + name
		}
		kind := "table"
		if rk == "v" || rk == "m" {
			kind = "view"
		}
		idxByKey[ns+"."+name] = len(tables)
		tables = append(tables, TableSchema{Name: full, Kind: kind, Comment: comment, RowCount: rc})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Primary keys & Foreign keys via pg_catalog.pg_constraint (works across schemas and for RO users)
	pks := map[string]bool{}
	fks := map[string]string{}
	cRows, err := db.QueryContext(ctx, `
		SELECT ns.nspname, cl.relname, a.attname, con.contype,
		       COALESCE(rns.nspname, ''), COALESCE(rcl.relname, ''), COALESCE(ra.attname, '')
		FROM pg_catalog.pg_constraint con
		JOIN pg_catalog.pg_class cl ON cl.oid = con.conrelid
		JOIN pg_catalog.pg_namespace ns ON ns.oid = cl.relnamespace
		JOIN LATERAL unnest(con.conkey) WITH ORDINALITY AS ck(attnum, ord) ON true
		JOIN pg_catalog.pg_attribute a ON a.attrelid = cl.oid AND a.attnum = ck.attnum
		LEFT JOIN pg_catalog.pg_class rcl ON rcl.oid = con.confrelid
		LEFT JOIN pg_catalog.pg_namespace rns ON rns.oid = rcl.relnamespace
		LEFT JOIN LATERAL unnest(con.confkey) WITH ORDINALITY AS fk(attnum, ord) ON fk.ord = ck.ord AND con.contype = 'f'
		LEFT JOIN pg_catalog.pg_attribute ra ON ra.attrelid = rcl.oid AND ra.attnum = fk.attnum
		WHERE con.contype IN ('p', 'f')
		  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')`)
	if err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var ts, tn, cn, ct, rts, rtn, rcn string
			if cRows.Scan(&ts, &tn, &cn, &ct, &rts, &rtn, &rcn) == nil {
				key := ts + "." + tn + "." + cn
				if ct == "p" {
					pks[key] = true
				} else if ct == "f" && rtn != "" {
					ref := rtn + "." + rcn
					if rts != "" && rts != "public" {
						ref = rts + "." + ref
					}
					fks[key] = ref
				}
			}
		}
	}

	// Columns + pg_description comments
	colQ := fmt.Sprintf(`
		SELECT n.nspname, c.relname, a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod),
		       NOT a.attnotnull, COALESCE(col_description(c.oid, a.attnum), '')
		FROM pg_catalog.pg_attribute a
		JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE %s AND c.relkind IN ('r', 'p', 'v', 'm') AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY n.nspname, c.relname, a.attnum`, schemaFilter)
	colRows, err := db.QueryContext(ctx, colQ, args...)
	if err != nil {
		return nil, err
	}
	defer colRows.Close()
	for colRows.Next() {
		var ns, tn, cn, typ, comment string
		var nullable bool
		if err := colRows.Scan(&ns, &tn, &cn, &typ, &nullable, &comment); err != nil {
			continue
		}
		i, ok := idxByKey[ns+"."+tn]
		if !ok {
			continue
		}
		ckey := ns + "." + tn + "." + cn
		pk := pks[ckey]
		if pk {
			tables[i].PrimaryKey = append(tables[i].PrimaryKey, cn)
		}
		tables[i].Columns = append(tables[i].Columns, ColumnSchema{
			Name:       cn,
			Type:       typ,
			Nullable:   nullable,
			PrimaryKey: pk,
			Indexed:    pk || fks[ckey] != "",
			ForeignKey: fks[ckey],
			Comment:    comment,
		})
	}
	if err := colRows.Err(); err != nil {
		return nil, err
	}
	return tables, nil
}

func introspectSQLite(ctx context.Context, db *sql.DB, _ DataSourceConfig) ([]TableSchema, error) {
	rows, err := db.QueryContext(ctx, `SELECT name, type FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tables []TableSchema
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			return nil, err
		}
		tables = append(tables, TableSchema{Name: name, Kind: typ})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range tables {
		tname := tables[i].Name
		_ = db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, strings.ReplaceAll(tname, `"`, `""`))).Scan(&tables[i].RowCount)
		// Foreign keys
		fks := map[string]string{}
		if fkRows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA foreign_key_list("%s")`, strings.ReplaceAll(tname, `"`, `""`))); err == nil {
			for fkRows.Next() {
				var id, seq int
				var refTbl, fromCol, toCol, onUpd, onDel, match string
				if fkRows.Scan(&id, &seq, &refTbl, &fromCol, &toCol, &onUpd, &onDel, &match) == nil {
					fks[fromCol] = refTbl + "." + toCol
				}
			}
			fkRows.Close()
		}
		cRows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, strings.ReplaceAll(tname, `"`, `""`)))
		if err != nil {
			continue
		}
		for cRows.Next() {
			var cid, notnull, pk int
			var cname, ctype string
			var dflt sql.NullString
			if cRows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk) == nil {
				if pk > 0 {
					tables[i].PrimaryKey = append(tables[i].PrimaryKey, cname)
				}
				tables[i].Columns = append(tables[i].Columns, ColumnSchema{
					Name:       cname,
					Type:       ctype,
					Nullable:   notnull == 0,
					PrimaryKey: pk > 0,
					Indexed:    pk > 0,
					ForeignKey: fks[cname],
				})
			}
		}
		cRows.Close()
	}
	return tables, nil
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// sampleEnumValues collects top distinct values for likely status/category/enum columns.
func sampleEnumValues(ctx context.Context, db *sql.DB, cfg DataSourceConfig, tables []TableSchema) {
	budget := 24 // cap total sampling queries so schema sync stays snappy
	for ti := range tables {
		if budget <= 0 {
			return
		}
		tbl := &tables[ti]
		if CheckTableAccess(tbl.Name, cfg.AllowTables, cfg.DenyTables) != nil {
			continue
		}
		for ci := range tbl.Columns {
			if budget <= 0 {
				return
			}
			col := &tbl.Columns[ci]
			if col.PrimaryKey {
				continue
			}
			if !looksLikeEnumColumn(col.Name, col.Type) {
				continue
			}
			budget--
			sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			q := buildSampleQuery(cfg.Driver, tbl.Name, col.Name)
			rows, err := db.QueryContext(sctx, q)
			if err == nil {
				var vals []string
				for rows.Next() {
					var v sql.NullString
					if rows.Scan(&v) == nil && v.Valid && strings.TrimSpace(v.String) != "" && len(v.String) <= 48 {
						vals = append(vals, v.String)
					}
				}
				rows.Close()
				// Only attach samples if cardinality is genuinely low (<= 12 distinct values)
				if len(vals) > 0 && len(vals) <= 12 {
					col.Samples = vals
				}
			}
			cancel()
		}
	}
}

func looksLikeEnumColumn(name, typ string) bool {
	n := strings.ToLower(name)
	t := strings.ToLower(typ)
	if strings.Contains(t, "enum") {
		return true
	}
	if containsAny(t, "longtext", "mediumtext", "clob", "blob", "json", "byte", "time", "date") {
		return false
	}
	return containsAny(n, "status", "state", "type", "kind", "tier", "plan", "role", "channel", "source", "category", "region", "country", "currency", "env", "level", "priority", "stage", "method", "mode", "dept", "department")
}

func buildSampleQuery(driver DriverKind, table, col string) string {
	quote := func(s string) string {
		if driver == DriverMySQL {
			return "`" + strings.ReplaceAll(s, "`", "``") + "`"
		}
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	qTbl := quote(table)
	if dot := strings.Index(table, "."); dot > 0 {
		qTbl = quote(table[:dot]) + "." + quote(table[dot+1:])
	}
	qCol := quote(col)
	castType := "TEXT"
	if driver == DriverMySQL {
		castType = "CHAR"
	}
	// Fetch up to 13 distinct values; if 13 come back, cardinality is high and we skip.
	return fmt.Sprintf("SELECT DISTINCT CAST(%s AS %s) FROM %s WHERE %s IS NOT NULL LIMIT 13", qCol, castType, qTbl, qCol)
}

func querySQL(ctx context.Context, pools *sqlPoolCache, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	maxRows := conn.Config.effectiveMaxRows(req.Limit)
	check, err := validateReadOnlySQLForConfig(conn.Config, conn.Config.Driver, req.Query)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()

	// Pooled DB: connections are reused across queries; every statement below runs
	// under qctx so the per-source timeout still bounds connect + query + scan.
	db, release, err := pools.acquire(qctx, conn)
	if err != nil {
		return nil, err
	}
	defer release()

	// Session-level read-only enforcement for MySQL (PG sets it in DSN, SQLite sets mode=ro + query_only).
	var tx *sql.Tx
	if conn.Config.Driver == DriverMySQL {
		tx, err = db.BeginTx(qctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, fmt.Errorf("begin read-only transaction: %w", err)
		}
		defer tx.Rollback()
	}

	execSQL := check.Cleaned
	if check.IsWrappable {
		execSQL = WrapSQLLimit(conn.Config.Driver, check.Cleaned, maxRows)
	}

	var rows *sql.Rows
	if tx != nil {
		rows, err = tx.QueryContext(qctx, execSQL)
	} else {
		rows, err = db.QueryContext(qctx, execSQL)
	}
	if err != nil {
		// Some queries (e.g. CTE edge cases or duplicate column names in subquery wrapper) cannot be wrapped cleanly;
		// retry unwrapped while still stopping scan at maxRows+1.
		if check.IsWrappable && shouldRetryUnwrapped(err) {
			if tx != nil {
				rows, err = tx.QueryContext(qctx, check.Cleaned)
			} else {
				rows, err = db.QueryContext(qctx, check.Cleaned)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("query error: %w", err)
		}
	}
	defer rows.Close()

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	colNames, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	cols := make([]ColumnMeta, len(colNames))
	for i, name := range colNames {
		dbType := ""
		if i < len(colTypes) {
			dbType = colTypes[i].DatabaseTypeName()
		}
		cols[i] = ColumnMeta{Name: name, Type: dbType}
	}

	// An empty result is still a table. Keep the JSON rows field an array.
	outRows := make([][]any, 0)
	truncated := false
	for rows.Next() {
		if len(outRows) >= maxRows {
			truncated = true
			break
		}
		raw := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]any, len(colNames))
		for i, v := range raw {
			dbType := ""
			if i < len(colTypes) {
				dbType = colTypes[i].DatabaseTypeName()
			}
			row[i] = normalizeSQLValue(v, dbType)
		}
		outRows = append(outRows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Explicitly close rows before running EXPLAIN on the same connection/tx
	// (prevents MySQL "commands out of sync" when scan broke early at maxRows).
	_ = rows.Close()

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         conn.Config.Driver,
		Query:          check.Cleaned,
		Columns:        cols,
		Rows:           outRows,
		RowCount:       len(outRows),
		Truncated:      truncated,
		DurationMs:     time.Since(start).Milliseconds(),
	}
	if truncated {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Result truncated at %d rows. Use SQL aggregation (SUM/COUNT/GROUP BY) instead of summing a truncated sample.", maxRows))
	}

	// Optional EXPLAIN plan
	if req.Explain && check.IsWrappable {
		explainQ := "EXPLAIN " + check.Cleaned
		if conn.Config.Driver == DriverSQLite {
			explainQ = "EXPLAIN QUERY PLAN " + check.Cleaned
		}
		var erows *sql.Rows
		if tx != nil {
			erows, err = tx.QueryContext(qctx, explainQ)
		} else {
			erows, err = db.QueryContext(qctx, explainQ)
		}
		if err == nil {
			res.Explain = formatRowsText(erows)
			erows.Close()
		}
	}

	return res, nil
}

func shouldRetryUnwrapped(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "duplicate column") || strings.Contains(s, "specified more than once")
}

// Above this limit a JSON number cannot reliably survive a browser round trip.
const maxJSONInteger = 1<<53 - 1

// Keep ordinary quantities numeric. For exact SQL numbers, use text if the
// shortest float representation would change any significant decimal digit.
// The original column type still distinguishes these from strings in the UI.
func normalizeSQLText(s, dbType string) any {
	if !isNumericDBType(dbType) {
		return s
	}
	if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
		if iv < -maxJSONInteger || iv > maxJSONInteger {
			return s
		}
		return iv
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return s
	}
	if containsAny(dbType, "DECIMAL", "NUMERIC", "INT", "MONEY") {
		if math.Abs(fv) > maxJSONInteger {
			return s
		}
		canonical := s
		if strings.Contains(canonical, ".") && !strings.ContainsAny(canonical, "eE") {
			canonical = strings.TrimSuffix(strings.TrimRight(canonical, "0"), ".")
		}
		if canonical != strconv.FormatFloat(fv, 'f', -1, 64) {
			return s
		}
	}
	return fv
}

func normalizeSQLValue(v any, dbType string) any {
	if v == nil {
		return nil
	}
	upType := strings.ToUpper(dbType)
	switch x := v.(type) {
	case []byte:
		return normalizeSQLText(string(x), upType)
	case string:
		return normalizeSQLText(x, upType)
	case int64:
		if x < -maxJSONInteger || x > maxJSONInteger {
			return strconv.FormatInt(x, 10)
		}
		return x
	case uint64:
		if x > maxJSONInteger {
			return strconv.FormatUint(x, 10)
		}
		return x
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 && strings.Contains(upType, "DATE") && !strings.Contains(upType, "TIME") {
			return x.Format("2006-01-02")
		}
		return x.Format("2006-01-02 15:04:05")
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return x
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return nil
		}
		return float64(x)
	default:
		return x
	}
}

func isNumericDBType(upType string) bool {
	return containsAny(upType, "DECIMAL", "NUMERIC", "NEWDECIMAL", "INT", "FLOAT", "DOUBLE", "REAL", "MONEY")
}

func formatRowsText(rows *sql.Rows) string {
	cols, err := rows.Columns()
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(strings.Join(cols, " | "))
	b.WriteByte('\n')
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if rows.Scan(ptrs...) != nil {
			break
		}
		parts := make([]string, len(cols))
		for i, v := range raw {
			if v == nil {
				parts[i] = "NULL"
			} else if bs, ok := v.([]byte); ok {
				parts[i] = string(bs)
			} else {
				parts[i] = fmt.Sprint(v)
			}
		}
		b.WriteString(strings.Join(parts, " | "))
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func makeHTTPClient(timeout time.Duration, tlsMode string) *tls.Config {
	if strings.EqualFold(tlsMode, "skip-verify") {
		return &tls.Config{InsecureSkipVerify: true}
	}
	return nil
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
