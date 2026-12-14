package datasources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func chBaseURL(cfg DataSourceConfig) (string, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" && cfg.Host != "" {
		scheme := "http"
		if strings.EqualFold(cfg.TLSMode, "require") || strings.EqualFold(cfg.TLSMode, "skip-verify") {
			scheme = "https"
		}
		port := cfg.Port
		if port <= 0 {
			port = 8123
		}
		raw = scheme + "://" + net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(port))
	}
	if raw == "" {
		return "", errors.New("ClickHouse HTTP URL or host is required")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "http://" + raw
	}
	return strings.TrimRight(raw, "/"), nil
}

type chCompactResp struct {
	Meta []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"meta"`
	Data [][]any `json:"data"`
	Rows int     `json:"rows"`
}

func chDoJSON(ctx context.Context, clients *chClientCache, conn ResolvedConn, sqlQuery string) (*chCompactResp, error) {
	base, err := chBaseURL(conn.Config)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("default_format", "JSONCompact")
	q.Set("readonly", "1")
	q.Set("max_execution_time", strconv.Itoa(int(conn.Timeout.Seconds())))
	if conn.Config.Database != "" {
		q.Set("database", conn.Config.Database)
	}
	endpoint := base + "/?" + q.Encode()
	if conn.Timeout > 0 {
		// the per-request bound the old per-query client's Timeout gave
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, conn.Timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBufferString(sqlQuery))
	if err != nil {
		return nil, err
	}
	if conn.Config.Username != "" {
		req.Header.Set("X-ClickHouse-User", conn.Config.Username)
	}
	if conn.Password != "" {
		req.Header.Set("X-ClickHouse-Key", conn.Password)
	}

	client, release := clients.acquire(conn)
	defer release()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 400 {
			msg = msg[:400] + "…"
		}
		return nil, fmt.Errorf("ClickHouse HTTP %d: %s", resp.StatusCode, msg)
	}
	var parsed chCompactResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode ClickHouse JSONCompact: %w", err)
	}
	return &parsed, nil
}

func testClickHouse(ctx context.Context, clients *chClientCache, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	verResp, err := chDoJSON(tctx, clients, conn, "SELECT version()")
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	ver := ""
	if len(verResp.Data) > 0 && len(verResp.Data[0]) > 0 {
		ver = fmt.Sprint(verResp.Data[0][0])
	}
	dbName := conn.Config.Database
	if dbName == "" {
		dbName = "default"
	}
	tblCount := 0
	if cResp, err := chDoJSON(tctx, clients, conn, fmt.Sprintf("SELECT count() FROM system.tables WHERE database = '%s'", strings.ReplaceAll(dbName, "'", "''"))); err == nil && len(cResp.Data) > 0 && len(cResp.Data[0]) > 0 {
		tblCount, _ = strconv.Atoi(fmt.Sprint(cResp.Data[0][0]))
	}
	return TestResult{
		OK:            true,
		LatencyMs:     time.Since(start).Milliseconds(),
		Version:       ver,
		TableCount:    tblCount,
		PrivilegeNote: "readonly",
	}
}

func syncClickHouseSchema(ctx context.Context, clients *chClientCache, conn ResolvedConn) (*SchemaSnapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, maxDur(conn.Timeout, 30*time.Second))
	defer cancel()

	dbName := conn.Config.Database
	if dbName == "" {
		dbName = "default"
	}
	escDB := strings.ReplaceAll(dbName, "'", "''")
	tResp, err := chDoJSON(tctx, clients, conn, fmt.Sprintf(`
		SELECT name, engine, comment, total_rows
		FROM system.tables
		WHERE database = '%s'
		ORDER BY name
		LIMIT 300`, escDB))
	if err != nil {
		return nil, err
	}

	var tables []TableSchema
	idxByName := map[string]int{}
	for _, row := range tResp.Data {
		if len(row) < 4 {
			continue
		}
		name := fmt.Sprint(row[0])
		engine := strings.ToLower(fmt.Sprint(row[1]))
		kind := "table"
		if strings.Contains(engine, "view") {
			kind = "view"
		}
		comment := ""
		if row[2] != nil {
			comment = fmt.Sprint(row[2])
		}
		rc, _ := strconv.ParseInt(fmt.Sprint(row[3]), 10, 64)
		idxByName[name] = len(tables)
		tables = append(tables, TableSchema{Name: name, Kind: kind, Comment: comment, RowCount: rc})
	}

	cResp, err := chDoJSON(tctx, clients, conn, fmt.Sprintf(`
		SELECT table, name, type, is_in_primary_key, is_in_sorting_key, comment
		FROM system.columns
		WHERE database = '%s'
		ORDER BY table, position`, escDB))
	if err != nil {
		return nil, err
	}
	for _, row := range cResp.Data {
		if len(row) < 6 {
			continue
		}
		tn := fmt.Sprint(row[0])
		i, ok := idxByName[tn]
		if !ok {
			continue
		}
		cn := fmt.Sprint(row[1])
		ct := fmt.Sprint(row[2])
		pk := fmt.Sprint(row[3]) == "1"
		idx := pk || fmt.Sprint(row[4]) == "1"
		comment := ""
		if row[5] != nil {
			comment = fmt.Sprint(row[5])
		}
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
			AutoMask:   ResolveMaskMode(conn.Config, tn, cn),
		})
	}

	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

func queryClickHouse(ctx context.Context, clients *chClientCache, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	maxRows := conn.Config.effectiveMaxRows(req.Limit)
	check, err := validateReadOnlySQLForConfig(conn.Config, DriverClickHouse, req.Query)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()

	execSQL := check.Cleaned
	if check.IsWrappable {
		execSQL = WrapSQLLimit(DriverClickHouse, check.Cleaned, maxRows)
	}

	parsed, err := chDoJSON(qctx, clients, conn, execSQL)
	if err != nil {
		return nil, err
	}
	cols := make([]ColumnMeta, len(parsed.Meta))
	for i, m := range parsed.Meta {
		cols[i] = ColumnMeta{Name: m.Name, Type: m.Type}
	}
	truncated := false
	rows := parsed.Data
	if len(rows) > maxRows {
		truncated = true
		rows = rows[:maxRows]
	}
	// Normalize Int64/UInt64/Decimal strings returned by ClickHouse JSONCompact into numbers when safe
	for r := range rows {
		for c := range rows[r] {
			if c >= len(cols) || rows[r][c] == nil {
				continue
			}
			if s, ok := rows[r][c].(string); ok && isClickHouseNumeric(cols[c].Type) {
				if iv, err := strconv.ParseInt(s, 10, 64); err == nil && iv >= -9007199254740991 && iv <= 9007199254740991 {
					rows[r][c] = iv
				} else if fv, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
					rows[r][c] = fv
				}
			}
		}
	}

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         DriverClickHouse,
		Query:          check.Cleaned,
		Columns:        cols,
		Rows:           rows,
		RowCount:       len(rows),
		Truncated:      truncated,
		DurationMs:     time.Since(start).Milliseconds(),
	}
	if truncated {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Result truncated at %d rows. Use SQL aggregation (SUM/COUNT/GROUP BY) instead of summing a truncated sample.", maxRows))
	}
	ApplySQLRowMasking(conn.Config, check, res)
	return res, nil
}

func isClickHouseNumeric(t string) bool {
	up := strings.ToUpper(t)
	return containsAny(up, "INT", "FLOAT", "DECIMAL")
}
