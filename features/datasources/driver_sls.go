package datasources

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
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

// slsStringToSign builds the V1 signature message (Alibaba Cloud SLS
// "request signatures"): VERB, Content-MD5, Content-Type and Date each on
// a line, then every x-log-* / x-acs-* header as "key:value" sorted by key,
// one per line, then the path and the query sorted by key with raw values
// ("/logstores?logstoreName=&offset=0&size=1000").
func slsStringToSign(method, path string, query map[string]string, headers map[string]string) string {
	var logKeys []string
	normHeaders := make(map[string]string, len(headers))
	for k, v := range headers {
		low := strings.ToLower(k)
		normHeaders[low] = strings.TrimSpace(v)
		if strings.HasPrefix(low, "x-log-") || strings.HasPrefix(low, "x-acs-") {
			logKeys = append(logKeys, low)
		}
	}
	sort.Strings(logKeys)
	var b strings.Builder
	b.WriteString(strings.ToUpper(method))
	b.WriteByte('\n')
	b.WriteString(normHeaders["content-md5"])
	b.WriteByte('\n')
	b.WriteString(normHeaders["content-type"])
	b.WriteByte('\n')
	b.WriteString(normHeaders["date"])
	b.WriteByte('\n')
	for _, k := range logKeys {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(normHeaders[k])
		b.WriteByte('\n')
	}
	b.WriteString(path)
	if len(query) > 0 {
		qKeys := make([]string, 0, len(query))
		for k := range query {
			qKeys = append(qKeys, k)
		}
		sort.Strings(qKeys)
		for i, k := range qKeys {
			if i == 0 {
				b.WriteByte('?')
			} else {
				b.WriteByte('&')
			}
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(query[k])
		}
	}
	return b.String()
}

// signSLSRequest returns the Authorization header ("LOG <AccessKeyId>:<sig>",
// sig = base64(HMAC-SHA1(AccessKeySecret, slsStringToSign(...)))).
func signSLSRequest(method, path string, query map[string]string, headers map[string]string, accessKeyID, accessKeySecret string) string {
	mac := hmac.New(sha1.New, []byte(accessKeySecret))
	mac.Write([]byte(slsStringToSign(method, path, query, headers)))
	return "LOG " + accessKeyID + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func slsDo(ctx context.Context, conn ResolvedConn, method, path string, query map[string]string) ([]byte, http.Header, int, error) {
	baseURL, hostHeader, err := slsEndpoint(conn.Config)
	if err != nil {
		return nil, nil, 0, err
	}
	ak := strings.TrimSpace(conn.Config.Username)
	sk := conn.Password
	if ak == "" || sk == "" {
		return nil, nil, 0, errors.New("Aliyun SLS AccessKey ID and AccessKey Secret are required")
	}

	dateStr := time.Now().UTC().Format(http.TimeFormat)
	hdrs := map[string]string{
		"Date":                  dateStr,
		"x-log-apiversion":      "0.6.0",
		"x-log-signaturemethod": "hmac-sha1",
		"x-log-bodyrawsize":     "0",
	}
	// Optional STS SecurityToken stored via Schema field if provided
	if sts := strings.TrimSpace(conn.Config.Schema); sts != "" {
		hdrs["x-acs-security-token"] = sts
	}
	auth := signSLSRequest(method, path, query, hdrs, ak, sk)

	fullURL := baseURL + path
	if len(query) > 0 {
		qv := url.Values{}
		for k, v := range query {
			qv.Set(k, v)
		}
		fullURL += "?" + qv.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Host = hostHeader
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")

	tr := &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: makeHTTPClient(conn.Timeout, conn.Config.TLSMode),
	}
	defer tr.CloseIdleConnections() // a transport per call: never leave its connections behind
	client := &http.Client{Timeout: conn.Timeout, Transport: tr}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, err
	}
	return body, resp.Header, resp.StatusCode, nil
}

func compactSLSError(body []byte) string {
	var e struct {
		ErrorCode    string `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
	}
	if json.Unmarshal(body, &e) == nil && (e.ErrorCode != "" || e.ErrorMessage != "") {
		if e.ErrorCode != "" && e.ErrorMessage != "" {
			return e.ErrorCode + ": " + e.ErrorMessage
		}
		if e.ErrorMessage != "" {
			return e.ErrorMessage
		}
		return e.ErrorCode
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func testAliyunSLS(ctx context.Context, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	body, _, code, err := slsDo(tctx, conn, "GET", "/logstores", map[string]string{
		"offset": "0",
		"size":   "200",
	})
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	if code >= 400 {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: fmt.Sprintf("SLS HTTP %d: %s", code, compactSLSError(body))}
	}
	var resp struct {
		Count     int      `json:"count"`
		Total     int      `json:"total"`
		Logstores []string `json:"logstores"`
	}
	_ = json.Unmarshal(body, &resp)
	cnt := resp.Total
	if cnt == 0 {
		cnt = len(resp.Logstores)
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

	body, _, code, err := slsDo(tctx, conn, "GET", "/logstores", map[string]string{
		"offset": "0",
		"size":   "200",
	})
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, fmt.Errorf("SLS ListLogStores HTTP %d: %s", code, compactSLSError(body))
	}
	var listResp struct {
		Logstores []string `json:"logstores"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return nil, fmt.Errorf("decode SLS logstores: %w", err)
	}
	sort.Strings(listResp.Logstores)

	var tables []TableSchema
	for _, ls := range listResp.Logstores {
		cols := fetchSLSIndexCols(tctx, conn, ls)
		for i := range cols {
			cols[i].AutoMask = ResolveMaskMode(conn.Config, ls, cols[i].Name)
		}
		tables = append(tables, TableSchema{
			Name:    ls,
			Kind:    "logstore",
			Columns: cols,
		})
		if len(tables) >= 200 {
			break
		}
	}
	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

func fetchSLSIndexCols(ctx context.Context, conn ResolvedConn, logstore string) []ColumnSchema {
	// Standard built-in SLS metadata fields always exist on every logstore.
	cols := []ColumnSchema{
		{Name: "__time__", Type: "timestamp", Indexed: true, Comment: "Log timestamp (Unix seconds)"},
		{Name: "__source__", Type: "text", Indexed: true, Comment: "Log source IP / host"},
		{Name: "__topic__", Type: "text", Indexed: true, Comment: "Log topic"},
	}
	body, _, code, err := slsDo(ctx, conn, "GET", "/logstores/"+url.PathEscape(logstore)+"/index", nil)
	if err != nil || code >= 400 {
		return cols
	}
	var idx struct {
		Keys map[string]struct {
			Type     string `json:"type"`
			DocValue bool   `json:"doc_value"`
			Alias    string `json:"alias"`
			JSONKeys map[string]struct {
				Type     string `json:"type"`
				DocValue bool   `json:"doc_value"`
				Alias    string `json:"alias"`
			} `json:"json_keys"`
		} `json:"keys"`
	}
	if json.Unmarshal(body, &idx) != nil {
		return cols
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
		if len(meta.JSONKeys) > 0 {
			var jkeys []string
			for jk := range meta.JSONKeys {
				jkeys = append(jkeys, jk)
			}
			sort.Strings(jkeys)
			for _, jk := range jkeys {
				jm := meta.JSONKeys[jk]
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
	return cols
}

// parseSLSTime accepts relative shortcuts ("-15m", "-1h", "-24h", "-7d", "now"),
// Unix seconds, or RFC3339 timestamps.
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
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix(), nil
		}
	}
	return 0, fmt.Errorf("invalid SLS time %q (use e.g. '-1h', '-24h', '-7d', RFC3339, or Unix seconds)", raw)
}

func queryAliyunSLS(ctx context.Context, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	logstore := strings.TrimSpace(req.Index)
	if logstore == "" {
		return nil, errors.New("SLS logstore name is required in the index field")
	}
	if strings.ContainsAny(logstore, "/?&#\\") || strings.Contains(logstore, "..") {
		return nil, fmt.Errorf("invalid SLS logstore name %q", logstore)
	}
	if err := CheckTableAccess(logstore, conn.Config.AllowTables, conn.Config.DenyTables); err != nil {
		return nil, err
	}

	slsQuery := strings.TrimSpace(req.Query)
	if slsQuery == "" {
		slsQuery = "*"
	}
	// An analytic statement is the SQL after the first '|' that is not
	// inside a quoted string; it must be strictly read-only.
	_, sqlPart, isAnalytic := splitSLSQuery(slsQuery)
	if isAnalytic {
		if _, err := ValidateReadOnlySQL(DriverAliyunSLS, sqlPart, nil, nil); err != nil {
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

	base := map[string]string{
		"type":  "log",
		"from":  strconv.FormatInt(fromUnix, 10),
		"to":    strconv.FormatInt(toUnix, 10),
		"query": slsQuery,
	}
	var rawLogs []map[string]any
	incomplete := false
	if isAnalytic {
		// line, offset and reverse do not apply to analytic statements
		// (the SQL's LIMIT and ORDER BY do), so none is sent.
		page, done, err := slsGetLogs(qctx, conn, logstore, base)
		if err != nil {
			return nil, err
		}
		rawLogs, incomplete = page, !done
	} else {
		// GetLogs returns at most 100 logs per call (line: 0–100): page
		// with offset until maxRows logs or a short page.
		for offset := 0; offset < maxRows; offset += slsMaxLine {
			line := min(slsMaxLine, maxRows-offset)
			params := maps.Clone(base)
			params["line"] = strconv.Itoa(line)
			params["offset"] = strconv.Itoa(offset)
			params["reverse"] = "true"
			page, done, err := slsGetLogs(qctx, conn, logstore, params)
			if err != nil {
				return nil, err
			}
			rawLogs = append(rawLogs, page...)
			if !done {
				incomplete = true
			}
			if len(page) < line {
				break
			}
		}
	}

	// Build stable column order: __time__ first (if present), then non-internal fields sorted, then __source__/__topic__.
	colSet := map[string]bool{}
	for _, doc := range rawLogs {
		for k := range doc {
			colSet[k] = true
		}
	}
	var headCols, midCols, tailCols []string
	for k := range colSet {
		switch k {
		case "__time__":
			headCols = append(headCols, k)
		case "__source__", "__topic__":
			tailCols = append(tailCols, k)
		default:
			midCols = append(midCols, k)
		}
	}
	sort.Strings(midCols)
	sort.Strings(tailCols)
	colNames := append(append(headCols, midCols...), tailCols...)

	cols := make([]ColumnMeta, len(colNames))
	for i, name := range colNames {
		cols[i] = ColumnMeta{Name: name}
	}

	rows := make([][]any, 0, len(rawLogs))
	for _, doc := range rawLogs {
		if len(rows) >= maxRows {
			break
		}
		row := make([]any, len(colNames))
		for c, name := range colNames {
			row[c] = normalizeSLSValue(name, doc[name], isAnalytic)
		}
		rows = append(rows, row)
	}

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         DriverAliyunSLS,
		Query:          slsQuery,
		Index:          logstore,
		Columns:        cols,
		Rows:           rows,
		RowCount:       len(rows),
		DurationMs:     time.Since(start).Milliseconds(),
	}
	// x-log-count is the number of logs in one response, not the number
	// of matches, so it is not reported as TotalHits.
	switch {
	case incomplete:
		res.Truncated = true
		res.Warnings = append(res.Warnings, "SLS returned x-log-progress: Incomplete (partial shard scan). Narrow the time window or re-run for complete results.")
	case !isAnalytic && len(rows) >= maxRows:
		res.Truncated = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("Showing latest %d logs. Append '| SELECT ...' for exact SLS SQL aggregation.", maxRows))
	case isAnalytic && len(rows) >= slsDefaultSQLRows && !slsSQLHasLimit(sqlPart):
		res.Truncated = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("SLS returns at most %d rows for SQL without a LIMIT clause; add LIMIT n to get more.", slsDefaultSQLRows))
	}

	ApplyRowMasking(conn.Config, []string{logstore}, res)
	return res, nil
}

const (
	// slsMaxLine is GetLogs' maximum line (logs per call) for query statements.
	slsMaxLine = 100
	// slsDefaultSQLRows is how many rows SLS returns for an analytic
	// statement that has no LIMIT clause.
	slsDefaultSQLRows = 100
	// slsIncompleteRetries bounds repeated calls while x-log-progress is
	// Incomplete (each repeat costs query CUs).
	slsIncompleteRetries = 3
)

// slsGetLogs calls GetLogs (GET /logstores/{logstore}?type=log…) and
// repeats it while SLS reports x-log-progress: Incomplete. done is false
// when the last answer was still incomplete.
func slsGetLogs(ctx context.Context, conn ResolvedConn, logstore string, params map[string]string) (logs []map[string]any, done bool, err error) {
	var body []byte
	for attempt := 0; ; attempt++ {
		var hdr http.Header
		var code int
		body, hdr, code, err = slsDo(ctx, conn, "GET", "/logstores/"+url.PathEscape(logstore), params)
		if err != nil {
			return nil, false, err
		}
		if code >= 400 {
			return nil, false, fmt.Errorf("SLS GetLogs HTTP %d: %s", code, compactSLSError(body))
		}
		done = !strings.EqualFold(hdr.Get("x-log-progress"), "Incomplete")
		if done || attempt+1 >= slsIncompleteRetries {
			break
		}
		select {
		case <-ctx.Done():
			// out of time: keep the partial answer we have
		case <-time.After(350 * time.Millisecond):
			continue
		}
		break
	}
	if err := json.Unmarshal(body, &logs); err != nil {
		return nil, false, fmt.Errorf("decode SLS logs: %w", err)
	}
	return logs, done, nil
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

var slsLimitRe = regexp.MustCompile(`(?i)\blimit\s+\d`)

// slsSQLHasLimit reports whether an analytic statement has a LIMIT clause.
func slsSQLHasLimit(sql string) bool { return slsLimitRe.MatchString(sql) }

func normalizeSLSValue(col string, v any, isAnalytic bool) any {
	if v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return v
	}
	if col == "__time__" {
		if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0).UTC().Format("2006-01-02 15:04:05")
		}
	}
	// SLS analytic SQL returns numbers as JSON strings; convert cleanly when numeric for charts & sorting.
	if isAnalytic && s != "" && s != "null" && (s == "0" || !strings.HasPrefix(s, "0") || strings.HasPrefix(s, "0.")) {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil && iv >= -9007199254740991 && iv <= 9007199254740991 {
			return iv
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
			return fv
		}
	}
	return s
}
