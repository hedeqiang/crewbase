package datasources

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	sls "github.com/aliyun/aliyun-log-go-sdk"
	"golang.org/x/sync/errgroup"
)

// slsEndpoint builds the scheme + host for an Alibaba Cloud SLS project.
// Supports both standard endpoints ("cn-hangzhou.log.aliyuncs.com") and explicit
// full URLs ("https://my-proj.cn-hangzhou.log.aliyuncs.com" or local test servers).
func slsEndpoint(cfg DataSourceConfig) (baseURL, hostHeader string, err error) {
	project := strings.TrimSpace(cfg.Database)
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		raw = strings.TrimSpace(cfg.Host)
	}
	if raw == "" {
		return "", "", errors.New("Aliyun SLS endpoint is required (e.g. cn-hangzhou.log.aliyuncs.com)")
	}
	if project == "" {
		return "", "", errors.New("Aliyun SLS project name is required")
	}

	if !slsProjectName.MatchString(project) {
		return "", "", errors.New("invalid SLS project name")
	}
	if region := slsRegionHost(raw); region != "" {
		host := project + "." + region
		return "https://" + host, host, nil
	}

	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, perr := url.Parse(raw)
		if perr != nil {
			return "", "", fmt.Errorf("invalid SLS endpoint URL: %w", perr)
		}
		h := u.Host
		// Local test/proxy endpoints keep host as-is; standard aliyuncs.com endpoints prefix project.
		if strings.Contains(h, "aliyuncs.com") && !strings.HasPrefix(strings.ToLower(h), strings.ToLower(project)+".") {
			h = project + "." + h
		}
		return u.Scheme + "://" + h, h, nil
	}

	scheme := "https"
	if strings.EqualFold(cfg.TLSMode, "disable") {
		scheme = "http"
	}
	h := strings.TrimRight(raw, "/")
	if !strings.HasPrefix(strings.ToLower(h), strings.ToLower(project)+".") {
		h = project + "." + h
	}
	return scheme + "://" + h, h, nil
}

func validSLSLogstore(name string) bool {
	return name != "" && name != "." && !strings.ContainsAny(name, " \t\r\n/?&#\\") && !strings.Contains(name, "..")
}

// A key authorized for a single Logstore need not be allowed to list it.
func slsManualTarget(cfg DataSourceConfig, err error) bool {
	return slsListIssue(err) == "denied" && validSLSLogstore(cfg.DefaultLogstore) &&
		CheckTableAccess(cfg.DefaultLogstore, cfg.AllowTables, cfg.DenyTables) == nil
}

func testAliyunSLS(ctx context.Context, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	client, err := newSLSClient(tctx, conn)
	if err != nil {
		return TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	defer client.close()
	stores, cnt, err := client.listStores(0, 200)
	if slsManualTarget(conn.Config, err) {
		// Only an explicit connection test probes query permission. Return no log contents.
		now := time.Now().Unix()
		_, err := client.getLogs(conn.Config.DefaultLogstore, sls.GetLogRequest{From: now - 1, To: now, Query: "* | SELECT count(*) AS n"})
		if err != nil {
			return TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
		}
		return TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds(), Version: "SLS 0.6.0 (" + conn.Config.DefaultLogstore + ")", TableCount: 1, PrivilegeNote: "readonly"}
	}
	if err != nil {
		return TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	if cnt == 0 {
		cnt = len(stores)
	}
	return TestResult{
		OK:            true,
		LatencyMs:     time.Since(start).Milliseconds(),
		Version:       "SLS 0.6.0 (" + conn.Config.Database + ")",
		TableCount:    cnt,
		PrivilegeNote: "readonly",
	}
}

func syncAliyunSLSSchema(ctx context.Context, conn ResolvedConn) (*SchemaSnapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, maxDur(conn.Timeout, 30*time.Second))
	defer cancel()

	client, err := newSLSClient(tctx, conn)
	if err != nil {
		return nil, err
	}
	defer client.close()
	stores, _, err := client.listStores(0, 200)
	if slsManualTarget(conn.Config, err) {
		stores = []string{conn.Config.DefaultLogstore}
	} else if err != nil {
		return nil, err
	}
	sort.Strings(stores)

	if len(stores) > 200 {
		stores = stores[:200]
	}
	// One GetIndex per logstore, a few at a time: one after another, a
	// project with ~80 logstores used up the whole sync timeout and the
	// rest silently lost their indexed fields.
	tables := make([]TableSchema, len(stores))
	var g errgroup.Group
	g.SetLimit(slsIndexConcurrency)
	for i, ls := range stores {
		g.Go(func() error {
			cols, _ := client.indexCols(ls)
			tables[i] = TableSchema{Name: ls, Kind: "logstore", Columns: cols}
			return nil
		})
	}
	_ = g.Wait()
	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

// Interactive discovery must distinguish built-in defaults from verified indexes.
func readSLSIndexCols(ctx context.Context, conn ResolvedConn, logstore string) ([]ColumnSchema, bool) {
	client, err := newSLSClient(ctx, conn)
	if err != nil {
		return nil, false
	}
	defer client.close()
	return client.indexCols(logstore)
}

func (c *slsClient) indexCols(logstore string) ([]ColumnSchema, bool) {
	// Standard built-in SLS metadata fields always exist on every logstore.
	cols := []ColumnSchema{
		{Name: "__time__", Type: "timestamp", Indexed: true, Comment: "Log timestamp (Unix seconds)"},
		{Name: "__source__", Type: "text", Indexed: true, Comment: "Log source IP / host"},
		{Name: "__topic__", Type: "text", Indexed: true, Comment: "Log topic"},
	}
	idx, err := c.index(logstore)
	if err != nil {
		return cols, false
	}

	var keys []string
	for k := range idx.Keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		meta := idx.Keys[k]
		comment := meta.Alias
		if meta.DocValue {
			if comment != "" {
				comment += " · SQL analytics enabled"
			} else {
				comment = "SQL analytics enabled (doc_value)"
			}
		} else {
			if comment != "" {
				comment += " · search only"
			} else {
				comment = "full-text search only"
			}
		}
		cols = append(cols, ColumnSchema{
			Name:    k,
			Type:    meta.Type,
			Indexed: meta.DocValue,
			Comment: comment,
		})
		if len(meta.JsonKeys) > 0 {
			var jkeys []string
			for jk := range meta.JsonKeys {
				jkeys = append(jkeys, jk)
			}
			sort.Strings(jkeys)
			for _, jk := range jkeys {
				jm := meta.JsonKeys[jk]
				if jm == nil {
					continue
				}
				jc := jm.Alias
				if jm.DocValue {
					if jc != "" {
						jc += " · SQL analytics enabled"
					} else {
						jc = "SQL analytics enabled (doc_value)"
					}
				}
				cols = append(cols, ColumnSchema{
					Name:    k + "." + jk,
					Type:    jm.Type,
					Indexed: jm.DocValue,
					Comment: jc,
				})
			}
		}
	}
	return cols, true
}

// slsLocation is the zone of a time written without one, and the zone
// __time__ is shown in: the machine's, as the SLS console does. Left in UTC,
// "today 10:00" from a person in +08:00 searched eight hours late and every
// log line read eight hours early, with nothing saying so.
var slsLocation = time.Local

// slsZone names slsLocation's offset at t, e.g. "UTC+08:00".
func slsZone(t time.Time) string {
	return "UTC" + t.In(slsLocation).Format("-07:00")
}

// parseSLSTime accepts relative shortcuts ("-15m", "-1h", "-24h", "-7d", "now"),
// Unix seconds, RFC3339 timestamps, or a date and time without a zone
// (taken as local, see slsLocation).
func parseSLSTime(raw string, fallback time.Time) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback.Unix(), nil
	}
	if strings.EqualFold(s, "now") {
		return time.Now().Unix(), nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		// Milliseconds -> seconds guard
		if n > 1_000_000_000_000 {
			n /= 1000
		}
		return n, nil
	}
	if strings.HasPrefix(s, "-") {
		rest := s[1:]
		if strings.HasSuffix(rest, "d") {
			if days, err := strconv.Atoi(strings.TrimSuffix(rest, "d")); err == nil && days >= 0 {
				return time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix(), nil
			}
		}
		if d, err := time.ParseDuration(rest); err == nil && d >= 0 {
			return time.Now().Add(-d).Unix(), nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix(), nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, slsLocation); err == nil {
			return t.Unix(), nil
		}
	}
	return 0, fmt.Errorf("invalid SLS time %q (use e.g. '-1h', '-24h', '-7d', RFC3339, '2006-01-02 15:04:05' in %s, or Unix seconds)", raw, slsZone(time.Now()))
}

var errSLSProjectSwitch = errors.New("agent is not authorized to switch SLS projects on this connection. Check ds_list for a separate authorized datasource matching that project and omit project there. Otherwise report the coverage gap")

// A saved connection is the default target. Switching projects must never
// inherit its Logstore, change the saved schema or redirect the credentials.
func slsQueryTarget(cfg DataSourceConfig, req QueryRequest, agentID string) (QueryRequest, error) {
	req.Project = strings.TrimSpace(req.Project)
	req.Index = strings.TrimSpace(req.Index)
	if req.Project == "" {
		req.Project = cfg.Database
	}
	if !slsProjectName.MatchString(req.Project) {
		return req, errors.New("invalid SLS project name")
	}
	if req.Project != cfg.Database {
		if agentID != "" && !cfg.AllowAgentTargetSwitch {
			return req, errSLSProjectSwitch
		}
		if slsConfigRegion(cfg) == "" {
			return req, errors.New("switching SLS projects requires a regional Aliyun endpoint")
		}
		if req.Index == "" {
			return req, errors.New("select a logstore for the chosen SLS project")
		}
	} else if req.Index == "" {
		req.Index = cfg.DefaultLogstore
	}
	return req, nil
}

func queryAliyunSLS(ctx context.Context, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	logstore := strings.TrimSpace(req.Index)
	if logstore == "" {
		return nil, errors.New("SLS logstore name is required in the index field")
	}
	if !validSLSLogstore(logstore) {
		return nil, fmt.Errorf("invalid SLS logstore name %q", logstore)
	}
	if err := CheckTableAccess(logstore, conn.Config.AllowTables, conn.Config.DenyTables); err != nil {
		return nil, err
	}

	slsQuery := strings.TrimSpace(req.Query)
	if slsQuery == "" {
		slsQuery = "*"
	}
	slsQuery = slsPureSQL(slsQuery)
	// An analytic statement is the SQL after the first '|' that is not
	// inside a quoted string; it must be strictly read-only.
	searchPart, sqlPart, isAnalytic := splitSLSQuery(slsQuery)
	if slsHasPolicy(conn.Config) && slsReads.MatchString(slsUnquoted(searchPart)) {
		return nil, errors.New("query cannot be verified against this data source's table access policy (SELECT ... FROM in the search part); write \"search | SELECT ...\", or put text to search for in double quotes")
	}
	if isAnalytic {
		if err := checkSLSSQL(conn.Config, logstore, sqlPart); err != nil {
			return nil, fmt.Errorf("SLS analytic SQL blocked: %w", err)
		}
	}

	now := time.Now()
	fromUnix, err := parseSLSTime(req.From, now.Add(-1*time.Hour))
	if err != nil {
		return nil, err
	}
	toUnix, err := parseSLSTime(req.To, now)
	if err != nil {
		return nil, err
	}
	if toUnix <= fromUnix {
		return nil, errors.New("SLS query 'to' timestamp must be after 'from'")
	}

	maxRows := conn.Config.effectiveMaxRows(req.Limit)
	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()

	client, err := newSLSClient(qctx, conn)
	if err != nil {
		return nil, err
	}
	defer client.close()
	reqBody := sls.GetLogRequest{From: fromUnix, To: toUnix, Query: slsQuery}
	var rawLogs []map[string]string
	incomplete := false
	sqlLimited := int64(0) // rows SLS caps an analytic statement without LIMIT at
	var sqlCols []string   // an analytic statement's selected columns, in order
	if isAnalytic {
		// line, offset and reverse do not apply to analytic statements
		// (the SQL's LIMIT and ORDER BY do); GetLogsV2 says to leave them 0.
		page, err := client.getLogs(logstore, reqBody)
		if err != nil {
			return nil, client.queryHint(conn.Config, logstore, slsQuery, err)
		}
		rawLogs, incomplete = page.Logs, slsIncomplete(page)
		if page.Meta.HasSQL || page.Meta.Limited > 0 {
			sqlLimited = page.Meta.Limited
		}
		if page.Meta.HasSQL {
			sqlCols = page.Meta.Keys
		}
	} else {
		// GetLogsV2 returns at most 100 logs per call (line: 0–100): page
		// with offset until maxRows logs or a short page.
		for offset := 0; offset < maxRows; offset += slsMaxLine {
			b := reqBody
			b.Lines = int64(min(slsMaxLine, maxRows-offset))
			b.Offset = int64(offset)
			b.Reverse = true
			page, err := client.getLogs(logstore, b)
			if err != nil {
				return nil, client.queryHint(conn.Config, logstore, slsQuery, err)
			}
			rawLogs = append(rawLogs, page.Logs...)
			if slsIncomplete(page) {
				incomplete = true
			}
			if int64(len(page.Logs)) < b.Lines {
				break
			}
		}
	}

	// Raw results and CSV: put event time and application fields before
	// collection metadata. Never reorder an explicit SQL projection below.
	colSet := map[string]bool{}
	for _, doc := range rawLogs {
		for k := range doc {
			colSet[k] = true
		}
	}
	var headCols, midCols, tailCols []string
	for k := range colSet {
		switch {
		case k == "__time__":
			headCols = append(headCols, k)
		case k == "__source__", k == "__topic__", strings.HasPrefix(k, "__tag__:"):
			tailCols = append(tailCols, k)
		default:
			midCols = append(midCols, k)
		}
	}
	sort.Strings(midCols)
	sort.Strings(tailCols)
	colNames := append(append(headCols, midCols...), tailCols...)
	if len(sqlCols) > 0 {
		// SQL results: the selected columns in SELECT order, without the
		// __time__/__source__ SLS adds to every row unless selected.
		colNames = slices.Compact(slices.Clone(sqlCols))
	}

	cols := make([]ColumnMeta, len(colNames))
	for i, name := range colNames {
		cols[i] = ColumnMeta{Name: name}
		if name == "__time__" {
			cols[i].Type = "datetime " + slsZone(now)
		}
	}

	rows := make([][]any, 0, len(rawLogs))
	for _, doc := range rawLogs {
		if len(rows) >= maxRows {
			break
		}
		row := make([]any, len(colNames))
		for c, name := range colNames {
			if v, ok := doc[name]; ok {
				row[c] = normalizeSLSValue(name, v, isAnalytic)
			}
		}
		rows = append(rows, row)
	}

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         DriverAliyunSLS,
		Query:          slsQuery,
		Project:        conn.Config.Database,
		Index:          logstore,
		Columns:        cols,
		Rows:           rows,
		RowCount:       len(rows),
		DurationMs:     time.Since(start).Milliseconds(),
	}
	// meta.count is the number of logs in one response, not the number of
	// matches, so it is not reported as TotalHits.
	switch {
	case incomplete:
		res.Truncated = true
		res.Warnings = append(res.Warnings, "SLS reported progress Incomplete (partial shard scan). Narrow the time window or re-run for complete results.")
	case !isAnalytic && len(rows) >= maxRows:
		res.Truncated = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("Showing latest %d logs. Append '| SELECT ...' for exact SLS SQL aggregation.", maxRows))
	case isAnalytic && len(rawLogs) > len(rows):
		// the SQL's own LIMIT asked for more than this connection returns
		res.Truncated = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("Result truncated at %d of %d rows. Aggregate in the SQL (count, sum, GROUP BY) instead of summing a truncated sample.", len(rows), len(rawLogs)))
	case isAnalytic && sqlLimited > 0 && int64(len(rows)) >= sqlLimited:
		res.Truncated = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("SLS returns at most %d rows for SQL without a LIMIT clause; add LIMIT n to get more.", sqlLimited))
	case !isAnalytic && len(rows) == 0:
		// An empty answer is read as "no such log". Most often the log is
		// only older than the window, which defaults to the last hour and
		// is otherwise not in the result at all.
		res.Warnings = append(res.Warnings, fmt.Sprintf("No logs matched %s in Logstore %q. This is not proof the log does not exist%s.", slsWindow(req, fromUnix, toUnix), logstore, slsWiden(fromUnix, toUnix)))
	case isAnalytic && emptyAggregate(rows):
		// count(*) = 0 and sum = NULL are also what a wrong keyword gives
		res.Warnings = append(res.Warnings, fmt.Sprintf("The statistics are empty or zero: probably no log matched the search part %s in Logstore %q. Before reporting zero, check that the search terms and filter values occur in this Logstore (send the search part alone, without \"| SELECT\")%s.", slsWindow(req, fromUnix, toUnix), logstore, slsWiden(fromUnix, toUnix)))
	}

	return res, nil
}

// slsWindow names the time range a query searched.
func slsWindow(req QueryRequest, from, to int64) string {
	const layout = "2006-01-02 15:04:05"
	window := fmt.Sprintf("between %s and %s (%s)", time.Unix(from, 0).In(slsLocation).Format(layout), time.Unix(to, 0).In(slsLocation).Format(layout), slsZone(time.Now()))
	if strings.TrimSpace(req.From) == "" {
		window = "in the last 1 hour, the default window, " + window
	}
	return window
}

// slsWiden suggests the next wider window, if there is a sensible one.
func slsWiden(from, to int64) string {
	const day = 24 * 60 * 60
	wider := ""
	switch span := to - from; {
	case span < day:
		wider = "-24h"
	case span < 7*day:
		wider = "-7d"
	case span < 30*day:
		wider = "-30d"
	default:
		return ""
	}
	return fmt.Sprintf(": widen the window (e.g. from: %q) before concluding", wider)
}

// emptyAggregate: no rows, or a single one with nothing but 0 and NULL.
func emptyAggregate(rows [][]any) bool {
	if len(rows) > 1 {
		return false
	}
	for _, row := range rows {
		for _, v := range row {
			if v != nil && v != "" && v != int64(0) && v != float64(0) {
				return false
			}
		}
	}
	return true
}

var (
	// slsSQLStart allows for what SLS skips before a statement: comments,
	// brackets and semicolons.
	slsSQLStart = regexp.MustCompile(`(?is)^(?:[\s(;]|--[^\n]*\n|/\*.*?\*/)*(?:select|with)\b`)
	// slsReads finds a statement that reads a table; slsCalls one without
	// FROM, which reads the Logstore the query is sent to.
	slsReads = regexp.MustCompile(`(?is)\bselect\b.*\bfrom\b`)
	slsCalls = regexp.MustCompile(`(?is)\bselect\s.*\w\(`)
	// slsHyphens is a Logstore name SLS accepts unquoted, unlike other SQL.
	slsHyphens = regexp.MustCompile(`(?i)(\b(?:from|join)\s+)(\w+(?:-\w+)+)`)
	slsQuoted  = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

func slsHasPolicy(cfg DataSourceConfig) bool {
	return len(cfg.AllowTables) > 0 || len(cfg.DenyTables) > 0
}

// slsUnquoted blanks quoted text, so words in it are not taken for SQL. Where
// the quotes cannot be paired reliably, everything counts as unquoted.
func slsUnquoted(q string) string {
	if strings.Contains(q, "--") || strings.Contains(q, "/*") || strings.Contains(q, `\`) {
		return q
	}
	if out := slsQuoted.ReplaceAllString(q, " "); !strings.ContainsAny(out, `'"`) {
		return out
	}
	return q
}

// slsOwnTable: "log" and the Logstore's own name both mean the Logstore the
// query is sent to.
func slsOwnTable(name, logstore string) bool {
	return strings.EqualFold(name, "log") || strings.EqualFold(name, logstore)
}

// checkSLSSQL validates an analytic statement. Its FROM and JOIN can name
// other Logstores of the Project, so those need the table policy too.
func checkSLSSQL(cfg DataSourceConfig, logstore, sql string) error {
	var tables []string
	policy := slsHasPolicy(cfg)
	// Check hyphenated names as plain words, which unlike added quotes cannot
	// change where a string in the statement ends.
	word, hyphenated := "logstore_", map[string]string{}
	for strings.Contains(strings.ToLower(sql), word) {
		word += "_"
	}
	sql = slsHyphens.ReplaceAllStringFunc(sql, func(m string) string {
		part := slsHyphens.FindStringSubmatch(m)
		key := word + strconv.Itoa(len(hyphenated))
		hyphenated[key] = part[2]
		return part[1] + key
	})
	if policy {
		// refuses what cannot be parsed for tables; the names are checked below
		tables = []string{"*"}
	}
	res, err := ValidateReadOnlySQL(DriverAliyunSLS, sql, tables, nil)
	if err != nil || !policy {
		return err
	}
	for _, name := range res.Tables {
		if full, ok := hyphenated[strings.ToLower(name)]; ok {
			name = full
		}
		if slsOwnTable(name, logstore) {
			continue
		}
		if err := checkQueryTableAccess(name, cfg.AllowTables, cfg.DenyTables); err != nil {
			return err
		}
	}
	return nil
}

// slsPureSQL puts "* | " in front of a statement sent without a search part.
// SLS runs one as SQL either way, on whichever Logstore it names, but only
// the "search | SQL" form is validated here and shown as SQL.
func slsPureSQL(q string) string {
	if !slsSQLStart.MatchString(q) {
		return q
	}
	if text := slsUnquoted(q); !slsReads.MatchString(text) && !slsCalls.MatchString(text) {
		return q // a search for the word
	}
	if _, sql, analytic := splitSLSQuery(q); analytic && slsSQLStart.MatchString(sql) {
		return q // the search part merely begins with the word
	}
	return "* | " + q
}

const (
	// slsMaxLine is GetLogsV2's maximum line (logs per call) for query statements.
	slsMaxLine = 100
	// slsIndexConcurrency is how many GetIndex calls schema sync runs at once.
	slsIndexConcurrency = 8
	// slsIncompleteRetries bounds repeated calls while meta.progress is
	// Incomplete (each repeat costs query CUs).
	slsIncompleteRetries = 3
)

var (
	slsUnresolved = regexp.MustCompile(`Column '([^']+)' cannot be resolved`)
	slsNoKeyIndex = regexp.MustCompile(`key \(([^)]+)\) is not config as key value config`)
)

// queryHint adds the way out to the SLS errors a model cannot act on
// by itself. Other errors pass through unchanged.
func (c *slsClient) queryHint(cfg DataSourceConfig, logstore, query string, err error) error {
	if strings.Contains(err.Error(), "cannot use phrase query among with sql") || strings.Contains(err.Error(), "unexpected NUMBER_SIGN") {
		return fmt.Errorf("%w. Use exact phrase search (#\"text\") without SQL. For counts use an indexed level field or a keyword search with SQL. Label keyword hits as such, not exact matches", err)
	}
	if strings.Contains(err.Error(), "LogStoreNotExist") {
		return c.similarLogstores(cfg, logstore, err)
	}
	if m := slsNoKeyIndex.FindStringSubmatch(err.Error()); m != nil {
		return c.noFieldIndex(logstore, m[1], err)
	}
	return c.unresolvedColumn(logstore, query, err)
}

// similarLogstores names the Logstores whose name shares a word with the
// one that does not exist ("payment" → "payment-pro").
func (c *slsClient) similarLogstores(cfg DataSourceConfig, logstore string, err error) error {
	stores, _, lerr := c.listStores(0, 500)
	if lerr != nil {
		return err
	}
	words := func(name string) []string {
		return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '-' || r == '_' })
	}
	want := words(logstore)
	type hit struct {
		name  string
		score int
	}
	var hits []hit
	for _, name := range stores {
		if CheckTableAccess(name, cfg.AllowTables, cfg.DenyTables) != nil {
			continue
		}
		score := 0
		for _, w := range words(name) {
			if slices.Contains(want, w) {
				score++
			}
		}
		if strings.HasPrefix(strings.ToLower(name), strings.ToLower(logstore)) {
			score += len(want) + 1
		}
		if score > 0 {
			hits = append(hits, hit{name, score})
		}
	}
	if len(hits) == 0 {
		return fmt.Errorf("%w. ds_list_targets with kind \"logstores\" lists the names", err)
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	var names []string
	for _, h := range hits[:min(len(hits), 8)] {
		names = append(names, h.name)
	}
	return fmt.Errorf("%w. Logstores with a similar name in this Project: %s", err, strings.Join(names, ", "))
}

// noFieldIndex explains "key (x) is not config as key value config": a
// search written "x: value" needs a field index on x. A Logstore with only
// a full-text index has none (so "content: abc" fails where "abc" finds the
// line), and text that merely contains a colon (a URL, 10:00:01) is read as
// a field search unless it is quoted.
func (c *slsClient) noFieldIndex(logstore, key string, err error) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%v. %q has no field index in Logstore %q, so it cannot be searched as \"%s: value\". ", err, key, logstore, key)
	fmt.Fprintf(&b, "Search the value as full text, without the \"%s:\" prefix (e.g. query: \"e1250ddaba37\" or \"ERROR and timeout\"); if the colon is part of the text you are looking for, wrap that text in double quotes.", key)
	if cols, ok := c.indexCols(logstore); ok {
		var names []string
		for _, c := range cols {
			if !strings.HasPrefix(c.Name, "__") {
				names = append(names, c.Name)
			}
		}
		const most = 40
		more := ""
		if len(names) > most {
			more = fmt.Sprintf(" and %d more (ds_describe lists them)", len(names)-most)
			names = names[:most]
		}
		if len(names) == 0 {
			b.WriteString(" This Logstore has no field index at all: only full-text search works.")
		} else {
			fmt.Fprintf(&b, " Fields with an index here: %s%s.", strings.Join(names, ", "), more)
		}
	}
	return errors.New(b.String())
}

// unresolvedColumn adds the way out to SLS's "Column 'x' cannot be
// resolved; please add the column in the index attribute". SQL reads only
// fields that have a field index with analytics on, and a Logstore with
// just a full-text index (most container logs: content) has none, so
// "search | SELECT content" can never work there while the search alone
// returns the same lines. Other errors pass through unchanged.
func (c *slsClient) unresolvedColumn(logstore, query string, err error) error {
	m := slsUnresolved.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	search, sql, _ := splitSLSQuery(query)
	if search == "" {
		search = "*"
	}
	// SLS SQL reads "ERROR" as a column and 'ERROR' as a string. A string
	// quoted the MySQL way is this same error, with a different way out.
	if strings.Contains(sql, `"`+m[1]+`"`) {
		return fmt.Errorf("%v. In SLS SQL double quotes name a column and single quotes a string: if %s is a value, write '%s', not \"%s\"; keep double quotes only for field names (e.g. \"__tag__:_pod_name_\")", err, m[1], m[1], m[1])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%v. SQL after \"|\" reads only fields with a field index and analytics enabled; %q is not one in Logstore %q. ", err, m[1], logstore)
	fmt.Fprintf(&b, "To read the log lines, send the search alone, without \"| SELECT\" (query: %q): it returns every field of each log, newest first.", search)
	if cols, ok := c.indexCols(logstore); ok {
		var names []string
		for _, c := range cols {
			if c.Indexed {
				names = append(names, c.Name)
			}
		}
		const most = 40
		more := ""
		if len(names) > most {
			more = fmt.Sprintf(" and %d more (ds_describe lists them)", len(names)-most)
			names = names[:most]
		}
		fmt.Fprintf(&b, " Fields SQL can use here: %s%s.", strings.Join(names, ", "), more)
	}
	return errors.New(b.String())
}

// splitSLSQuery splits "search | sql" at the first '|' outside a quoted
// string ('…' or "…", backslash escapes honoured), as SLS does.
func splitSLSQuery(q string) (search, sql string, analytic bool) {
	var quote byte
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case quote != 0 && c == '\\':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
		case c == '"' || c == '\'':
			quote = c
		case c == '|':
			sql = strings.TrimSpace(q[i+1:])
			return strings.TrimSpace(q[:i]), sql, sql != ""
		}
	}
	return strings.TrimSpace(q), "", false
}

func normalizeSLSValue(col, s string, isAnalytic bool) any {
	if col == "__time__" {
		if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0).In(slsLocation).Format("2006-01-02 15:04:05")
		}
	}
	if isAnalytic && s == "null" {
		return nil // how SLS SQL writes NULL
	}
	// SLS analytic SQL returns numbers as JSON strings; convert cleanly when numeric for charts & sorting.
	if isAnalytic && s != "" && (s == "0" || !strings.HasPrefix(s, "0") || strings.HasPrefix(s, "0.")) {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			if iv >= -maxJSONInteger && iv <= maxJSONInteger {
				return iv
			}
			return s
		}
		if _, err := strconv.ParseUint(s, 10, 64); err == nil {
			return s
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
			return fv
		}
	}
	return s
}
