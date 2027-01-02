package datasources

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/hedeqiang/crewbase/internal/netproxy"
)

// chMaxResultBytes caps the decoded result payload kept in memory for one
// ClickHouse query (matching the previous 8 MiB HTTP body cap across both
// Native and HTTP protocols).
const chMaxResultBytes = 8 << 20

// buildClickHouseOptions translates a ResolvedConn into official clickhouse-go/v2
// Options supporting both Native (9000/9440) and HTTP (8123/8443) protocols,
// returning a deterministic fingerprint for sqlPoolCache keying.
func buildClickHouseOptions(conn ResolvedConn) (*clickhouse.Options, string, error) {
	cfg := conn.Config
	db := strings.TrimSpace(cfg.Database)
	user := cfg.Username
	pass := conn.Password

	var (
		addr        string
		protocol    clickhouse.Protocol
		httpPath    string
		urlTLS      bool
		explicitTLS bool
	)

	if raw := strings.TrimSpace(cfg.URL); raw != "" {
		if strings.Contains(raw, "://") {
			u, err := url.Parse(raw)
			if err != nil {
				return nil, "", errors.New("invalid ClickHouse URL")
			}
			host := u.Hostname()
			if host == "" {
				return nil, "", errors.New("ClickHouse URL requires a host")
			}
			scheme := strings.ToLower(u.Scheme)
			portStr := u.Port()
			switch scheme {
			case "http":
				protocol = clickhouse.HTTP
				if portStr == "" {
					portStr = "8123"
				}
			case "https":
				protocol = clickhouse.HTTP
				urlTLS = true
				explicitTLS = true
				if portStr == "" {
					portStr = "8443"
				}
			case "clickhouse", "tcp":
				if portStr == "8123" || portStr == "8443" {
					protocol = clickhouse.HTTP
					if portStr == "8443" {
						urlTLS = true
					}
				} else {
					protocol = clickhouse.Native
					if portStr == "" {
						portStr = "9000"
					}
					if portStr == "9440" {
						urlTLS = true
					}
				}
			case "clickhouses":
				protocol = clickhouse.Native
				urlTLS = true
				explicitTLS = true
				if portStr == "" {
					portStr = "9440"
				}
			default:
				return nil, "", fmt.Errorf("unsupported ClickHouse URL scheme %q", u.Scheme)
			}
			addr = net.JoinHostPort(host, portStr)

			q := u.Query()
			if db == "" {
				if protocol == clickhouse.Native {
					if p := strings.TrimPrefix(u.Path, "/"); p != "" {
						db = p
					}
				}
				if db == "" {
					db = strings.TrimSpace(q.Get("database"))
				}
			}
			if protocol == clickhouse.HTTP && u.Path != "" && u.Path != "/" {
				httpPath = u.Path
			}
			if u.User != nil {
				if user == "" {
					user = u.User.Username()
				}
				if pass == "" {
					pass, _ = u.User.Password()
				}
			}
			if sec := strings.ToLower(strings.TrimSpace(q.Get("secure"))); sec == "true" || sec == "1" {
				urlTLS = true
			}
		} else {
			rawNoSlash := strings.TrimRight(raw, "/")
			host, portStr, err := net.SplitHostPort(rawNoSlash)
			if err != nil {
				host = strings.Trim(rawNoSlash, "[]")
				portStr = "8123"
			}
			if host == "" {
				return nil, "", errors.New("ClickHouse URL or host is required")
			}
			addr = net.JoinHostPort(host, portStr)
			if portStr == "9000" || portStr == "9440" {
				protocol = clickhouse.Native
				if portStr == "9440" {
					urlTLS = true
				}
			} else {
				protocol = clickhouse.HTTP
				if portStr == "8443" {
					urlTLS = true
				}
			}
		}
	} else if host := strings.TrimSpace(cfg.Host); host != "" {
		port := cfg.Port
		if port <= 0 {
			port = 8123
		}
		addr = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
		if port == 9000 || port == 9440 {
			protocol = clickhouse.Native
			if port == 9440 {
				urlTLS = true
			}
		} else {
			protocol = clickhouse.HTTP
			if port == 8443 {
				urlTLS = true
			}
		}
	} else {
		return nil, "", errors.New("ClickHouse URL or host is required")
	}

	tlsMode := strings.ToLower(strings.TrimSpace(cfg.TLSMode))
	useTLS := explicitTLS || tlsMode == "require" || tlsMode == "skip-verify" || (urlTLS && tlsMode != "disable")
	var tlsCfg *tls.Config
	if useTLS {
		tlsCfg = &tls.Config{InsecureSkipVerify: tlsMode == "skip-verify"}
	}

	timeout := conn.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	maxExecSec := int(math.Ceil(timeout.Seconds()))
	if maxExecSec <= 0 {
		maxExecSec = 1
	}
	dialTimeout := minDur(timeout, 10*time.Second)

	opts := &clickhouse.Options{
		Protocol: protocol,
		Addr:     []string{addr},
		Auth: clickhouse.Auth{
			Database: db,
			Username: user,
			Password: pass,
		},
		TLS: tlsCfg,
		// Mandatory server-side read-only and execution-time guardrails.
		Settings: clickhouse.Settings{
			"readonly":           1,
			"max_execution_time": maxExecSec,
		},
		DialTimeout:     dialTimeout,
		ReadTimeout:     timeout,
		MaxOpenConns:    4,
		MaxIdleConns:    2,
		ConnMaxLifetime: sqlConnMaxLifetime,
		HttpUrlPath:     httpPath,
	}
	if protocol == clickhouse.HTTP {
		opts.TransportFunc = func(t *http.Transport) (http.RoundTripper, error) {
			t.Proxy = netproxy.Func
			t.MaxIdleConns = 4
			t.MaxIdleConnsPerHost = 4
			return t, nil
		}
	}

	fingerprint := fmt.Sprintf("proto=%s\x00addr=%s\x00path=%s\x00db=%s\x00user=%s\x00pass=%s\x00tls=%t/%s\x00timeout=%d\x00maxexec=%d",
		protocol, addr, httpPath, db, user, pass, useTLS, tlsMode, timeout.Nanoseconds(), maxExecSec)
	return opts, fingerprint, nil
}

// chDatabasePredicate returns a ClickHouse WHERE predicate matching the
// effective database (explicit config Database, else URL-parsed database,
// else currentDatabase() on the server).
func chDatabasePredicate(conn ResolvedConn) string {
	if opts, _, err := buildClickHouseOptions(conn); err == nil && opts.Auth.Database != "" {
		escaped := strings.ReplaceAll(opts.Auth.Database, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `'`, `\'`)
		return fmt.Sprintf("database = '%s'", escaped)
	}
	return "database = currentDatabase()"
}

func testClickHouse(ctx context.Context, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	db, _, err := openSQLDB(tctx, conn)
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	defer db.Close()

	var verRaw any
	if err := db.QueryRowContext(tctx, "SELECT version()").Scan(&verRaw); err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	ver := chAnyString(verRaw)

	tblCount := 0
	var cntRaw any
	q := "SELECT count() FROM system.tables WHERE " + chDatabasePredicate(conn)
	if err := db.QueryRowContext(tctx, q).Scan(&cntRaw); err == nil {
		tblCount = int(chAnyInt64(cntRaw))
	}
	return TestResult{
		OK:            true,
		LatencyMs:     time.Since(start).Milliseconds(),
		Version:       ver,
		TableCount:    tblCount,
		PrivilegeNote: "readonly",
	}
}

func syncClickHouseSchema(ctx context.Context, pools *sqlPoolCache, conn ResolvedConn) (*SchemaSnapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, maxDur(conn.Timeout, 30*time.Second))
	defer cancel()

	db, release, err := pools.acquire(tctx, conn)
	if err != nil {
		return nil, err
	}
	defer release()

	dbPred := chDatabasePredicate(conn)

	tRows, err := db.QueryContext(tctx, fmt.Sprintf(`
		SELECT name, engine, comment, total_rows
		FROM system.tables
		WHERE %s
		ORDER BY name
		LIMIT 300`, dbPred))
	if err != nil {
		return nil, err
	}
	defer tRows.Close()

	var tables []TableSchema
	idxByName := map[string]int{}
	for tRows.Next() {
		var nameRaw, engineRaw, commentRaw, rowsRaw any
		if err := tRows.Scan(&nameRaw, &engineRaw, &commentRaw, &rowsRaw); err != nil {
			return nil, err
		}
		name := chAnyString(nameRaw)
		engine := strings.ToLower(chAnyString(engineRaw))
		kind := "table"
		if strings.Contains(engine, "view") {
			kind = "view"
		}
		comment := chAnyString(commentRaw)
		rc := chAnyInt64(rowsRaw)
		idxByName[name] = len(tables)
		tables = append(tables, TableSchema{Name: name, Kind: kind, Comment: comment, RowCount: rc})
	}
	if err := tRows.Err(); err != nil {
		return nil, err
	}

	cRows, err := db.QueryContext(tctx, fmt.Sprintf(`
		SELECT table, name, type, is_in_primary_key, is_in_sorting_key, comment
		FROM system.columns
		WHERE %s
		ORDER BY table, position`, dbPred))
	if err != nil {
		return nil, err
	}
	defer cRows.Close()

	for cRows.Next() {
		var tnRaw, cnRaw, ctRaw, pkRaw, skRaw, commentRaw any
		if err := cRows.Scan(&tnRaw, &cnRaw, &ctRaw, &pkRaw, &skRaw, &commentRaw); err != nil {
			return nil, err
		}
		tn := chAnyString(tnRaw)
		i, ok := idxByName[tn]
		if !ok {
			continue
		}
		cn := chAnyString(cnRaw)
		ct := chAnyString(ctRaw)
		pk := chAnyBool(pkRaw)
		idx := pk || chAnyBool(skRaw)
		comment := chAnyString(commentRaw)
		if pk {
			tables[i].PrimaryKey = append(tables[i].PrimaryKey, cn)
		}
		tables[i].Columns = append(tables[i].Columns, ColumnSchema{
			Name:       cn,
			Type:       ct,
			Nullable:   strings.HasPrefix(ct, "Nullable("),
			PrimaryKey: pk,
			Indexed:    idx,
			Comment:    comment,
		})
	}
	if err := cRows.Err(); err != nil {
		return nil, err
	}

	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

func queryClickHouse(ctx context.Context, pools *sqlPoolCache, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	return queryClickHouseWithByteLimit(ctx, pools, conn, req, chMaxResultBytes)
}

func queryClickHouseWithByteLimit(ctx context.Context, pools *sqlPoolCache, conn ResolvedConn, req QueryRequest, maxBytes int64) (*QueryResult, error) {
	maxRows := conn.Config.effectiveMaxRows(req.Limit)
	check, err := validateReadOnlySQLForConfig(conn.Config, DriverClickHouse, req.Query)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()

	db, release, err := pools.acquire(qctx, conn)
	if err != nil {
		return nil, err
	}
	defer release()

	execSQL := check.Cleaned
	if check.IsWrappable {
		execSQL = WrapSQLLimit(DriverClickHouse, check.Cleaned, maxRows)
	}

	rows, err := db.QueryContext(qctx, execSQL)
	if err != nil {
		if check.IsWrappable && shouldRetryUnwrapped(err) {
			rows, err = db.QueryContext(qctx, check.Cleaned)
		}
		if err != nil {
			return nil, fmt.Errorf("ClickHouse query error: %w", err)
		}
	}
	rowsClosed := false
	closeRows := func(abort bool) {
		if rowsClosed {
			return
		}
		rowsClosed = true
		if abort {
			// Cancel qctx BEFORE closing rows so clickhouse-go aborts the
			// remaining HTTP stream / sends Native ClientCancel instead of
			// draining all unread server blocks until EOF/timeout.
			cancel()
		}
		_ = rows.Close()
	}
	defer func() { closeRows(false) }()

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

	outRows := make([][]any, 0)
	truncated := false
	truncatedByBytes := false
	var totalBytes int64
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
		var rowBytes int64
		for i, v := range raw {
			dbType := ""
			if i < len(cols) {
				dbType = cols[i].Type
			}
			cell := normalizeClickHouseValue(v, dbType)
			row[i] = cell
			rowBytes += estimateCellBytes(cell)
		}
		if maxBytes > 0 && totalBytes+rowBytes > maxBytes {
			if len(outRows) == 0 {
				closeRows(true)
				return nil, fmt.Errorf("ClickHouse query result exceeds the %s payload limit on the first row; narrow selected columns or aggregate in SQL", formatByteLimit(maxBytes))
			}
			truncated = true
			truncatedByBytes = true
			break
		}
		totalBytes += rowBytes
		outRows = append(outRows, row)
	}
	if truncated {
		closeRows(true)
	} else {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		closeRows(false)
	}

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         DriverClickHouse,
		Query:          check.Cleaned,
		Columns:        cols,
		Rows:           outRows,
		RowCount:       len(outRows),
		Truncated:      truncated,
		DurationMs:     time.Since(start).Milliseconds(),
	}
	if truncatedByBytes {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Result truncated at %d rows after reaching the %s payload limit. Narrow selected columns or aggregate in SQL.", len(outRows), formatByteLimit(maxBytes)))
	} else if truncated {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Result truncated at %d rows. Use SQL aggregation (SUM/COUNT/GROUP BY) instead of summing a truncated sample.", maxRows))
	}
	return res, nil
}

func formatByteLimit(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n/(1<<20))
	}
	return fmt.Sprintf("%d bytes", n)
}

// normalizeClickHouseValue converts ClickHouse Native/HTTP decoded Go values
// into JSON-safe values consistent with the tabular SQL drivers.
func normalizeClickHouseValue(v any, dbType string) any {
	if v == nil {
		return nil
	}
	upType := strings.ToUpper(dbType)
	// Handle pointers (including typed-nil pointers from nested Nullable(...)
	// elements) BEFORE matching fmt.Stringer so calling a value-receiver
	// String() on a typed-nil pointer never panics and *time.Time keeps its
	// canonical date/time formatting.
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		switch x := v.(type) {
		case *big.Int:
			if x.IsInt64() {
				v64 := x.Int64()
				if v64 >= -maxJSONInteger && v64 <= maxJSONInteger {
					return v64
				}
			}
			return x.String()
		case *time.Time:
			return normalizeClickHouseValue(*x, dbType)
		}
		elem := rv.Elem().Interface()
		if _, ok := elem.(fmt.Stringer); ok {
			return normalizeClickHouseValue(elem, dbType)
		}
		if s, ok := v.(fmt.Stringer); ok {
			return normalizeClickHouseString(s.String(), upType)
		}
		return normalizeClickHouseValue(elem, dbType)
	}
	switch x := v.(type) {
	case bool:
		return x
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case int:
		v64 := int64(x)
		if v64 < -maxJSONInteger || v64 > maxJSONInteger {
			return strconv.FormatInt(v64, 10)
		}
		return v64
	case int64:
		if x < -maxJSONInteger || x > maxJSONInteger {
			return strconv.FormatInt(x, 10)
		}
		return x
	case uint8:
		return uint64(x)
	case uint16:
		return uint64(x)
	case uint32:
		return uint64(x)
	case uint:
		v64 := uint64(x)
		if v64 > maxJSONInteger {
			return strconv.FormatUint(v64, 10)
		}
		return v64
	case uint64:
		if x > maxJSONInteger {
			return strconv.FormatUint(x, 10)
		}
		return x
	case *big.Int:
		if x == nil {
			return nil
		}
		if x.IsInt64() {
			v64 := x.Int64()
			if v64 >= -maxJSONInteger && v64 <= maxJSONInteger {
				return v64
			}
		}
		return x.String()
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		return f
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return x
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 &&
			strings.Contains(upType, "DATE") && !strings.Contains(upType, "TIME") {
			return x.Format("2006-01-02")
		}
		return x.Format("2006-01-02 15:04:05")
	case []byte:
		return normalizeClickHouseString(string(x), upType)
	case string:
		return normalizeClickHouseString(x, upType)
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])
	case fmt.Stringer:
		return normalizeClickHouseString(x.String(), upType)
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		return normalizeClickHouseValue(rv.Elem().Interface(), dbType)
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = normalizeClickHouseValue(rv.Index(i).Interface(), "")
		}
		return out
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			out[k] = normalizeClickHouseValue(iter.Value().Interface(), "")
		}
		return out
	default:
		return v
	}
}

func normalizeClickHouseString(s, upType string) any {
	if strings.Contains(upType, "DECIMAL") {
		return normalizeClickHouseDecimal(s)
	}
	return normalizeSQLText(s, upType)
}

// normalizeClickHouseDecimal converts Decimal text to float64 when it round-trips
// without losing any significant decimal digit, keeping exact strings otherwise.
func normalizeClickHouseDecimal(s string) any {
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) || math.Abs(fv) > maxJSONInteger {
		return s
	}
	canonical := s
	if strings.Contains(canonical, ".") && !strings.ContainsAny(canonical, "eE") {
		canonical = strings.TrimSuffix(strings.TrimRight(canonical, "0"), ".")
	}
	if canonical == "-0" {
		canonical = "0"
	}
	if canonical != strconv.FormatFloat(fv, 'f', -1, 64) {
		return s
	}
	return fv
}

func estimateCellBytes(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 4
	case bool:
		return 5
	case int64, uint64, float64:
		return 16
	case string:
		return int64(len(x)) + 2
	case []any:
		n := int64(2)
		for _, elem := range x {
			n += estimateCellBytes(elem) + 1
		}
		return n
	case map[string]any:
		n := int64(2)
		for k, val := range x {
			n += int64(len(k)) + estimateCellBytes(val) + 4
		}
		return n
	default:
		return int64(len(fmt.Sprint(x))) + 2
	}
}

func chAnyString(v any) string {
	if v == nil {
		return ""
	}
	if bs, ok := v.([]byte); ok {
		return string(bs)
	}
	return fmt.Sprint(v)
}

func chAnyInt64(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case int64:
		return x
	case int32:
		return int64(x)
	case int16:
		return int64(x)
	case int8:
		return int64(x)
	case int:
		return int64(x)
	case uint64:
		return int64(x)
	case uint32:
		return int64(x)
	case uint16:
		return int64(x)
	case uint8:
		return int64(x)
	case uint:
		return int64(x)
	case float64:
		return int64(x)
	default:
		n, _ := strconv.ParseInt(chAnyString(v), 10, 64)
		return n
	}
}

func chAnyBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	default:
		return chAnyInt64(v) != 0
	}
}
