package datasources

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// slsDo sends one signed SLS API request. A non-nil body is sent as JSON
// with Content-MD5 and x-log-bodyrawsize, as the V1 signature requires.
// Responses SLS compresses (x-log-compresstype gzip/deflate, asked for with
// Accept-Encoding: gzip; the body is a zlib stream either way) come back
// decompressed.
func slsDo(ctx context.Context, conn ResolvedConn, method, path string, query map[string]string, body []byte) ([]byte, http.Header, int, error) {
	baseURL, hostHeader, err := slsEndpoint(conn.Config)
	if err != nil {
		return nil, nil, 0, err
	}
	return slsDoAt(ctx, conn, baseURL, hostHeader, method, path, query, body)
}

// slsDoAt is slsDo against an explicit base URL and Host.
func slsDoAt(ctx context.Context, conn ResolvedConn, baseURL, hostHeader, method, path string, query map[string]string, body []byte) ([]byte, http.Header, int, error) {
	ak := strings.TrimSpace(conn.Config.Username)
	sk := conn.Password
	if ak == "" || sk == "" {
		return nil, nil, 0, errors.New("Aliyun SLS AccessKey ID and AccessKey Secret are required")
	}

	hdrs := map[string]string{
		"Date":                  time.Now().UTC().Format(http.TimeFormat),
		"x-log-apiversion":      "0.6.0",
		"x-log-signaturemethod": "hmac-sha1",
		"x-log-bodyrawsize":     strconv.Itoa(len(body)),
	}
	if body != nil {
		hdrs["Content-Type"] = "application/json"
		hdrs["Content-MD5"] = fmt.Sprintf("%X", md5.Sum(body))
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

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, rd)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Host = hostHeader
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")

	tr := &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: makeHTTPClient(conn.Timeout, conn.Config.TLSMode),
	}
	defer tr.CloseIdleConnections() // a transport per call: never leave its connections behind
	client := &http.Client{Timeout: conn.Timeout, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // SLS signatures and STS tokens are scoped to this host.
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, slsMaxResponse))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, err
	}
	out, err := slsDecompress(raw, resp.Header)
	if err != nil {
		return nil, resp.Header, resp.StatusCode, err
	}
	return out, resp.Header, resp.StatusCode, nil
}

// slsMaxResponse bounds a response body, compressed or not.
const slsMaxResponse = 8 << 20

// slsDecompress undoes the compression SLS names in x-log-compresstype (or
// Content-Encoding); x-log-bodyrawsize, when sent, is the expected size.
func slsDecompress(body []byte, h http.Header) ([]byte, error) {
	kind := strings.ToLower(strings.TrimSpace(h.Get("x-log-compresstype")))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(h.Get("Content-Encoding")))
	}
	var r io.Reader
	switch kind {
	case "", "identity", "none":
		return body, nil
	case "gzip", "deflate":
		// SLS sends a zlib stream (78 9c…) under both names, even "gzip";
		// a real gzip stream (1f 8b…) is accepted too.
		var zr io.ReadCloser
		var err error
		if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
			zr, err = gzip.NewReader(bytes.NewReader(body))
		} else {
			zr, err = zlib.NewReader(bytes.NewReader(body))
		}
		if err != nil {
			return nil, fmt.Errorf("SLS %s response: %w", kind, err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("SLS response compressed with unsupported %q", kind)
	}
	out, err := io.ReadAll(io.LimitReader(r, slsMaxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("SLS %s response: %w", kind, err)
	}
	if len(out) > slsMaxResponse {
		return nil, fmt.Errorf("SLS response larger than %d bytes", slsMaxResponse)
	}
	if n, err := strconv.Atoi(h.Get("x-log-bodyrawsize")); err == nil && n != len(out) {
		return nil, fmt.Errorf("SLS %s response: %d bytes, x-log-bodyrawsize says %d", kind, len(out), n)
	}
	return out, nil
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

func validSLSLogstore(name string) bool {
	return name != "" && name != "." && !strings.ContainsAny(name, " \t\r\n/?&#\\") && !strings.Contains(name, "..")
}

// A key authorized for a single Logstore need not be allowed to list it.
func slsManualTarget(cfg DataSourceConfig, code int, body []byte) bool {
	return slsListIssue(code, body) == "denied" && validSLSLogstore(cfg.DefaultLogstore) &&
		CheckTableAccess(cfg.DefaultLogstore, cfg.AllowTables, cfg.DenyTables) == nil
}

func testAliyunSLS(ctx context.Context, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	body, _, code, err := slsDo(tctx, conn, "GET", "/logstores", map[string]string{
		"offset": "0",
		"size":   "200",
	}, nil)
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	if slsManualTarget(conn.Config, code, body) {
		// Only an explicit connection test probes query permission. Return no log contents.
		now := time.Now().Unix()
		_, err := slsGetLogs(tctx, conn, conn.Config.DefaultLogstore, slsGetLogsRequest{From: now - 1, To: now, Query: "* | SELECT count(*) AS n"})
		if err != nil {
			return TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
		}
		return TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds(), Version: "SLS 0.6.0 (" + conn.Config.DefaultLogstore + ")", TableCount: 1, PrivilegeNote: "readonly"}
	}
	if code >= 300 {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: fmt.Sprintf("SLS HTTP %d: %s", code, compactSLSError(body))}
	}
	var resp struct {
		Count     int      `json:"count"`
		Total     int      `json:"total"`
		Logstores []string `json:"logstores"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: "invalid SLS ListLogStores response"}
	}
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
	}, nil)
	if err != nil {
		return nil, err
	}
	var listResp struct {
		Logstores []string `json:"logstores"`
	}
	switch {
	case slsManualTarget(conn.Config, code, body):
		listResp.Logstores = []string{conn.Config.DefaultLogstore}
	case code >= 300:
		return nil, fmt.Errorf("SLS ListLogStores HTTP %d: %s", code, compactSLSError(body))
	default:
		if err := json.Unmarshal(body, &listResp); err != nil {
			return nil, fmt.Errorf("decode SLS logstores: %w", err)
		}
	}
	sort.Strings(listResp.Logstores)

	if len(listResp.Logstores) > 200 {
		listResp.Logstores = listResp.Logstores[:200]
	}
	// One GetIndex per logstore, a few at a time: one after another, a
	// project with ~80 logstores used up the whole sync timeout and the
	// rest silently lost their indexed fields.
	tables := make([]TableSchema, len(listResp.Logstores))
	sem := make(chan struct{}, slsIndexConcurrency)
	var wg sync.WaitGroup
	for i, ls := range listResp.Logstores {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cols := fetchSLSIndexCols(tctx, conn, ls)
			tables[i] = TableSchema{Name: ls, Kind: "logstore", Columns: cols}
		}()
	}
	wg.Wait()
	return &SchemaSnapshot{
		DatasourceID: conn.Config.ID,
		SyncedAt:     time.Now().UTC().Format(time.RFC3339),
		Tables:       tables,
	}, nil
}

func fetchSLSIndexCols(ctx context.Context, conn ResolvedConn, logstore string) []ColumnSchema {
	cols, _ := readSLSIndexCols(ctx, conn, logstore)
	return cols
}

// Background sync tolerates unavailable indexes. Interactive discovery must
// distinguish built-in defaults from verified field metadata.
func readSLSIndexCols(ctx context.Context, conn ResolvedConn, logstore string) ([]ColumnSchema, bool) {
	// Standard built-in SLS metadata fields always exist on every logstore.
	cols := []ColumnSchema{
		{Name: "__time__", Type: "timestamp", Indexed: true, Comment: "Log timestamp (Unix seconds)"},
		{Name: "__source__", Type: "text", Indexed: true, Comment: "Log source IP / host"},
		{Name: "__topic__", Type: "text", Indexed: true, Comment: "Log topic"},
	}
	body, _, code, err := slsDo(ctx, conn, "GET", "/logstores/"+url.PathEscape(logstore)+"/index", nil, nil)
	if err != nil || code >= 300 {
		return cols, false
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
			return req, errors.New("agent is not authorized to switch SLS projects on this connection")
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

	reqBody := slsGetLogsRequest{From: fromUnix, To: toUnix, Query: slsQuery}
	var rawLogs []map[string]any
	incomplete := false
	sqlLimited := int64(0) // rows SLS caps an analytic statement without LIMIT at
	var sqlCols []string   // an analytic statement's selected columns, in order
	if isAnalytic {
		// line, offset and reverse do not apply to analytic statements
		// (the SQL's LIMIT and ORDER BY do); GetLogsV2 says to leave them 0.
		page, err := slsGetLogs(qctx, conn, logstore, reqBody)
		if err != nil {
			return nil, slsQueryHint(qctx, conn, logstore, slsQuery, err)
		}
		rawLogs, incomplete = page.Data, !page.complete()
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
			b.Line = min(slsMaxLine, maxRows-offset)
			b.Offset = offset
			b.Reverse = true
			page, err := slsGetLogs(qctx, conn, logstore, b)
			if err != nil {
				return nil, slsQueryHint(qctx, conn, logstore, slsQuery, err)
			}
			rawLogs = append(rawLogs, page.Data...)
			if !page.complete() {
				incomplete = true
			}
			if len(page.Data) < b.Line {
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
			row[c] = normalizeSLSValue(name, doc[name], isAnalytic)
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

// slsGetLogsRequest is the GetLogsV2 request body.
type slsGetLogsRequest struct {
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Query    string `json:"query"`
	Line     int    `json:"line"`
	Offset   int    `json:"offset"`
	Reverse  bool   `json:"reverse"`
	PowerSQL bool   `json:"powerSql"`
	Topic    string `json:"topic"`
}

// slsGetLogsResponse is the GetLogsV2 response.
type slsGetLogsResponse struct {
	Meta struct {
		Progress string `json:"progress"` // Complete | Incomplete
		HasSQL   bool   `json:"hasSQL"`
		Count    int64  `json:"count"`
		// Limited is the row cap SLS applied to an analytic statement
		// without a LIMIT clause.
		Limited int64 `json:"limited"`
		// Keys are the result's columns in order; for an analytic statement
		// exactly the selected ones (data rows also carry __time__ and
		// __source__, which SLS adds).
		Keys []string `json:"keys"`
	} `json:"meta"`
	Data []map[string]any `json:"data"`
}

func (r *slsGetLogsResponse) complete() bool {
	return !strings.EqualFold(r.Meta.Progress, "Incomplete")
}

// slsGetLogs calls GetLogsV2 (POST /logstores/{logstore}/logs) and repeats
// it while SLS reports meta.progress Incomplete, keeping the last answer
// (still incomplete when retries or time run out).
func slsGetLogs(ctx context.Context, conn ResolvedConn, logstore string, reqBody slsGetLogsRequest) (*slsGetLogsResponse, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	var res slsGetLogsResponse
	for attempt := 0; ; attempt++ {
		body, _, code, err := slsDo(ctx, conn, "POST", "/logstores/"+url.PathEscape(logstore)+"/logs", nil, payload)
		if err != nil {
			return nil, err
		}
		if code >= 300 {
			return nil, fmt.Errorf("SLS GetLogsV2 HTTP %d: %s", code, compactSLSError(body))
		}
		res = slsGetLogsResponse{}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, fmt.Errorf("decode SLS GetLogsV2 response: %w", err)
		}
		if res.complete() || attempt+1 >= slsIncompleteRetries {
			return &res, nil
		}
		select {
		case <-ctx.Done():
			return &res, nil // out of time: keep the partial answer
		case <-time.After(350 * time.Millisecond):
		}
	}
}

var (
	slsUnresolved = regexp.MustCompile(`Column '([^']+)' cannot be resolved`)
	slsNoKeyIndex = regexp.MustCompile(`key \(([^)]+)\) is not config as key value config`)
)

// slsQueryHint adds the way out to the SLS errors a model cannot act on
// by itself. Other errors pass through unchanged.
func slsQueryHint(ctx context.Context, conn ResolvedConn, logstore, query string, err error) error {
	if strings.Contains(err.Error(), "LogStoreNotExist") {
		return slsSimilarLogstores(ctx, conn, logstore, err)
	}
	if m := slsNoKeyIndex.FindStringSubmatch(err.Error()); m != nil {
		return slsNoFieldIndex(ctx, conn, logstore, m[1], err)
	}
	return slsUnresolvedColumn(ctx, conn, logstore, query, err)
}

// slsSimilarLogstores names the Logstores whose name shares a word with the
// one that does not exist ("payment" → "payment-pro").
func slsSimilarLogstores(ctx context.Context, conn ResolvedConn, logstore string, err error) error {
	body, _, code, lerr := slsDo(ctx, conn, "GET", "/logstores", map[string]string{"offset": "0", "size": "500"}, nil)
	var list struct {
		Logstores []string `json:"logstores"`
	}
	if lerr != nil || code >= 300 || json.Unmarshal(body, &list) != nil {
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
	for _, name := range list.Logstores {
		if CheckTableAccess(name, conn.Config.AllowTables, conn.Config.DenyTables) != nil {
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

// slsNoFieldIndex explains "key (x) is not config as key value config": a
// search written "x: value" needs a field index on x. A Logstore with only
// a full-text index has none (so "content: abc" fails where "abc" finds the
// line), and text that merely contains a colon (a URL, 10:00:01) is read as
// a field search unless it is quoted.
func slsNoFieldIndex(ctx context.Context, conn ResolvedConn, logstore, key string, err error) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%v. %q has no field index in Logstore %q, so it cannot be searched as \"%s: value\". ", err, key, logstore, key)
	fmt.Fprintf(&b, "Search the value as full text, without the \"%s:\" prefix (e.g. query: \"e1250ddaba37\" or \"ERROR and timeout\"); if the colon is part of the text you are looking for, wrap that text in double quotes.", key)
	if cols, ok := readSLSIndexCols(ctx, conn, logstore); ok {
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

// slsUnresolvedColumn adds the way out to SLS's "Column 'x' cannot be
// resolved; please add the column in the index attribute". SQL reads only
// fields that have a field index with analytics on, and a Logstore with
// just a full-text index (most container logs: content) has none, so
// "search | SELECT content" can never work there while the search alone
// returns the same lines. Other errors pass through unchanged.
func slsUnresolvedColumn(ctx context.Context, conn ResolvedConn, logstore, query string, err error) error {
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
	if cols, ok := readSLSIndexCols(ctx, conn, logstore); ok {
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
			return time.Unix(sec, 0).In(slsLocation).Format("2006-01-02 15:04:05")
		}
	}
	if isAnalytic && s == "null" {
		return nil // how SLS SQL writes NULL
	}
	// SLS analytic SQL returns numbers as JSON strings; convert cleanly when numeric for charts & sorting.
	if isAnalytic && s != "" && (s == "0" || !strings.HasPrefix(s, "0") || strings.HasPrefix(s, "0.")) {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil && iv >= -9007199254740991 && iv <= 9007199254740991 {
			return iv
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
			return fv
		}
	}
	return s
}
