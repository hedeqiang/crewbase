package datasources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/internal/netproxy"
)

const (
	esDialTimeout         = 10 * time.Second
	esTLSHandshakeTimeout = 10 * time.Second
	esIdleConnTimeout     = 90 * time.Second
	esMaxIdleConnsPerHost = 4
)

type esClientEntry struct {
	client *http.Client
	key    string
}

// esClientCache keeps one *http.Client per Elasticsearch/OpenSearch data source
// so queries reuse keep-alive connections and TLS sessions instead of creating
// a fresh http.Transport on every request. Entries are keyed by data source ID
// and replaced whenever endpoint, TLS mode, or credentials change; invalidate
// and closeAll release idle connections.
type esClientCache struct {
	mu      sync.Mutex
	clients map[string]*esClientEntry
	closed  bool
}

func newESClientCache() *esClientCache {
	return &esClientCache{clients: map[string]*esClientEntry{}}
}

func esClientKey(conn ResolvedConn) string {
	base, _ := esBaseURL(conn.Config)
	raw := strings.Join([]string{
		base,
		strings.ToLower(strings.TrimSpace(conn.Config.TLSMode)),
		strings.ToLower(strings.TrimSpace(conn.Config.AuthType)),
		conn.Config.Username,
		conn.Password,
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newESHTTPClient(conn ResolvedConn) *http.Client {
	dialer := &net.Dialer{Timeout: esDialTimeout, KeepAlive: 30 * time.Second}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 netproxy.Func,
			DialContext:           dialer.DialContext,
			TLSClientConfig:       makeHTTPClient(conn.Timeout, conn.Config.TLSMode),
			TLSHandshakeTimeout:   esTLSHandshakeTimeout,
			IdleConnTimeout:       esIdleConnTimeout,
			MaxIdleConnsPerHost:   esMaxIdleConnsPerHost,
			ExpectContinueTimeout: time.Second,
		},
	}
}

func (c *esClientCache) acquire(conn ResolvedConn) (*http.Client, func()) {
	id := conn.Config.ID
	if c == nil || id == "" {
		cl := newESHTTPClient(conn)
		return cl, cl.CloseIdleConnections
	}
	key := esClientKey(conn)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		cl := newESHTTPClient(conn)
		return cl, cl.CloseIdleConnections
	}
	var stale *http.Client
	e := c.clients[id]
	if e != nil && e.key != key {
		stale, e = e.client, nil
	}
	if e == nil {
		e = &esClientEntry{client: newESHTTPClient(conn), key: key}
		c.clients[id] = e
	}
	c.mu.Unlock()
	if stale != nil {
		stale.CloseIdleConnections()
	}
	return e.client, func() {}
}

func (c *esClientCache) invalidate(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.clients[id]
	delete(c.clients, id)
	c.mu.Unlock()
	if e != nil {
		e.client.CloseIdleConnections()
	}
}

func (c *esClientCache) closeAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	all := c.clients
	c.clients = map[string]*esClientEntry{}
	c.mu.Unlock()
	for _, e := range all {
		e.client.CloseIdleConnections()
	}
}

func (c *esClientCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.clients)
}

func esBaseURL(cfg DataSourceConfig) (string, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" && cfg.Host != "" {
		scheme := "http"
		if strings.EqualFold(cfg.TLSMode, "require") || strings.EqualFold(cfg.TLSMode, "skip-verify") {
			scheme = "https"
		}
		port := cfg.Port
		if port <= 0 {
			port = 9200
		}
		host := strings.Trim(strings.TrimSpace(cfg.Host), "[]")
		raw = fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, strconv.Itoa(port)))
	}
	if raw == "" {
		return "", errors.New("Elasticsearch URL is required")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "http://" + raw
	}
	return strings.TrimRight(raw, "/"), nil
}

func esDo(ctx context.Context, clients *esClientCache, conn ResolvedConn, method, path string, body []byte) ([]byte, int, error) {
	base, err := esBaseURL(conn.Config)
	if err != nil {
		return nil, 0, err
	}
	if conn.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, conn.Timeout)
		defer cancel()
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return nil, 0, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	applyHTTPAuth(req, conn.Config, conn.Password)

	client, release := clients.acquire(conn)
	defer release()
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

func applyHTTPAuth(req *http.Request, cfg DataSourceConfig, password string) {
	switch strings.ToLower(strings.TrimSpace(cfg.AuthType)) {
	case "apikey":
		if password != "" {
			req.Header.Set("Authorization", "ApiKey "+password)
		}
	case "bearer":
		if password != "" {
			req.Header.Set("Authorization", "Bearer "+password)
		}
	case "basic":
		if cfg.Username != "" || password != "" {
			req.SetBasicAuth(cfg.Username, password)
		}
	default:
		if cfg.Username != "" {
			req.SetBasicAuth(cfg.Username, password)
		} else if password != "" {
			req.Header.Set("Authorization", "ApiKey "+password)
		}
	}
}

func testElasticsearch(ctx context.Context, clients *esClientCache, conn ResolvedConn) TestResult {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, minDur(conn.Timeout, 10*time.Second))
	defer cancel()

	body, code, err := esDo(tctx, clients, conn, "GET", "/", nil)
	if err != nil {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}
	}
	if code >= 400 {
		return TestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), Error: fmt.Sprintf("HTTP %d: %s", code, compactESError(body))}
	}
	var root struct {
		ClusterName string `json:"cluster_name"`
		Version     struct {
			Number       string `json:"number"`
			Distribution string `json:"distribution"`
		} `json:"version"`
	}
	_ = json.Unmarshal(body, &root)
	ver := root.Version.Number
	if root.Version.Distribution != "" {
		ver = root.Version.Distribution + " " + ver
	}
	if root.ClusterName != "" {
		ver = strings.TrimSpace(ver + " (" + root.ClusterName + ")")
	}

	idxCount := 0
	if catBody, ccode, cerr := esDo(tctx, clients, conn, "GET", "/_cat/indices?format=json&h=index", nil); cerr == nil && ccode < 400 {
		var rows []struct {
			Index string `json:"index"`
		}
		if json.Unmarshal(catBody, &rows) == nil {
			for _, r := range rows {
				if !strings.HasPrefix(r.Index, ".") {
					idxCount++
				}
			}
		}
	}

	return TestResult{
		OK:            true,
		LatencyMs:     time.Since(start).Milliseconds(),
		Version:       ver,
		TableCount:    idxCount,
		PrivilegeNote: "readonly",
	}
}

func syncElasticsearchSchema(ctx context.Context, clients *esClientCache, conn ResolvedConn) (*SchemaSnapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, maxDur(conn.Timeout, 30*time.Second))
	defer cancel()

	catBody, code, err := esDo(tctx, clients, conn, "GET", "/_cat/indices?format=json&h=index,docs.count,store.size", nil)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, fmt.Errorf("ES _cat/indices HTTP %d: %s", code, compactESError(catBody))
	}
	var catRows []struct {
		Index     string `json:"index"`
		DocsCount string `json:"docs.count"`
	}
	if err := json.Unmarshal(catBody, &catRows); err != nil {
		return nil, err
	}
	sort.Slice(catRows, func(i, j int) bool { return catRows[i].Index < catRows[j].Index })

	var tables []TableSchema
	for _, row := range catRows {
		if strings.HasPrefix(row.Index, ".") && len(conn.Config.AllowTables) == 0 {
			continue
		}
		rc, _ := strconv.ParseInt(row.DocsCount, 10, 64)
		cols := fetchESMappingCols(tctx, clients, conn, row.Index)
		if CheckTableAccess(row.Index, conn.Config.AllowTables, conn.Config.DenyTables) == nil {
			sampleESTerms(tctx, clients, conn, row.Index, cols)
		}
		tables = append(tables, TableSchema{
			Name:     row.Index,
			Kind:     "index",
			RowCount: rc,
			Columns:  cols,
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

func fetchESMappingCols(ctx context.Context, clients *esClientCache, conn ResolvedConn, index string) []ColumnSchema {
	body, code, err := esDo(ctx, clients, conn, "GET", "/"+url.PathEscape(index)+"/_mapping", nil)
	if err != nil || code >= 400 {
		return nil
	}
	var raw map[string]struct {
		Mappings struct {
			Properties map[string]any `json:"properties"`
		} `json:"mappings"`
	}
	if json.Unmarshal(body, &raw) != nil {
		return nil
	}
	for name := range raw {
		if CheckTableAccess(name, conn.Config.AllowTables, conn.Config.DenyTables) != nil {
			return nil
		}
	}
	var cols []ColumnSchema
	for _, idxObj := range raw {
		flattenESProps("", idxObj.Mappings.Properties, &cols)
		break
	}
	sort.Slice(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
	return cols
}

func flattenESProps(prefix string, props map[string]any, out *[]ColumnSchema) {
	for name, val := range props {
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		full := name
		if prefix != "" {
			full = prefix + "." + name
		}
		ft, _ := m["type"].(string)
		if nestedProps, ok := m["properties"].(map[string]any); ok {
			if ft == "nested" {
				*out = append(*out, ColumnSchema{Name: full, Type: "nested", Comment: "nested object"})
			}
			flattenESProps(full, nestedProps, out)
			continue
		}
		if ft == "" {
			ft = "object"
		}
		kwPath := ""
		comment := ""
		if ft == "keyword" {
			kwPath = full
		} else if fields, ok := m["fields"].(map[string]any); ok {
			for subName, subVal := range fields {
				if sm, ok := subVal.(map[string]any); ok && sm["type"] == "keyword" {
					kwPath = full + "." + subName
					comment = fmt.Sprintf("use %s for terms/sort aggregations", kwPath)
					break
				}
			}
		}
		*out = append(*out, ColumnSchema{
			Name:        full,
			Type:        ft,
			Indexed:     ft == "keyword" || ft == "date" || ft == "long" || ft == "integer" || ft == "double" || ft == "float" || ft == "boolean" || kwPath != "",
			KeywordPath: kwPath,
			Comment:     comment,
		})
	}
}

func sampleESTerms(ctx context.Context, clients *esClientCache, conn ResolvedConn, index string, cols []ColumnSchema) {
	budget := 8
	for i := range cols {
		if budget <= 0 {
			return
		}
		c := &cols[i]
		if c.KeywordPath == "" {
			continue
		}
		if !looksLikeEnumColumn(c.Name, c.Type) {
			continue
		}
		budget--
		q := map[string]any{
			"size": 0,
			"aggs": map[string]any{
				"s": map[string]any{
					"terms": map[string]any{"field": c.KeywordPath, "size": 12},
				},
			},
		}
		payload, _ := json.Marshal(q)
		body, code, err := esDo(ctx, clients, conn, "POST", "/"+url.PathEscape(index)+"/_search", payload)
		if err != nil || code >= 400 {
			continue
		}
		var resp struct {
			Aggregations struct {
				S struct {
					Buckets []struct {
						Key any `json:"key"`
					} `json:"buckets"`
				} `json:"s"`
			} `json:"aggregations"`
		}
		if json.Unmarshal(body, &resp) == nil {
			for _, b := range resp.Aggregations.S.Buckets {
				if s := fmt.Sprint(b.Key); s != "" && len(s) <= 48 {
					c.Samples = append(c.Samples, s)
				}
			}
		}
	}
}

// A name can be an alias or pattern. Recheck all concrete indices when a
// policy exists, including targets entered manually or changed since listing.
// Keep the original alias in _search so Elasticsearch still applies its filter.
func checkESBackingIndices(ctx context.Context, clients *esClientCache, conn ResolvedConn, idx string) error {
	cfg := conn.Config
	if len(cfg.AllowTables)+len(cfg.DenyTables) == 0 {
		return nil
	}
	raw, status, err := esDo(ctx, clients, conn, http.MethodGet, "/"+url.PathEscape(idx)+"/_alias", nil)
	var resolved map[string]json.RawMessage
	if err != nil || status != http.StatusOK || json.Unmarshal(raw, &resolved) != nil || len(resolved) == 0 {
		return errors.New("cannot verify Elasticsearch backing indices for this access policy")
	}
	for name := range resolved {
		if name == "" || CheckTableAccess(name, cfg.AllowTables, cfg.DenyTables) != nil {
			return errors.New("Elasticsearch target includes an index denied by data source policy")
		}
	}
	return nil
}

func queryElasticsearch(ctx context.Context, clients *esClientCache, conn ResolvedConn, req QueryRequest) (*QueryResult, error) {
	maxRows := conn.Config.effectiveMaxRows(req.Limit)
	idx, cleanBody, err := ValidateESRequest(req.Index, req.Query, maxRows, conn.Config.AllowTables, conn.Config.DenyTables)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, conn.Timeout)
	defer cancel()

	sec := int(conn.Timeout.Seconds())
	if sec <= 0 {
		sec = 15
	}
	if err := checkESBackingIndices(qctx, clients, conn, idx); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("/%s/_search?timeout=%ds", url.PathEscape(idx), sec)
	body, code, err := esDo(qctx, clients, conn, "POST", endpoint, cleanBody)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, esQueryHint(qctx, clients, conn, idx, fmt.Errorf("Elasticsearch HTTP %d: %s", code, compactESError(body)))
	}

	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode Elasticsearch response: %w", err)
	}

	res := &QueryResult{
		DatasourceID:   conn.Config.ID,
		DatasourceName: conn.Config.Name,
		Driver:         DriverElasticsearch,
		Query:          string(cleanBody),
		Index:          idx,
		DurationMs:     time.Since(start).Milliseconds(),
	}

	// Extract total hits (ES 7/8 object {value, relation} or ES 6 integer)
	lowerBound := false // the total is "at least", not a count
	if hitsObj, ok := parsed["hits"].(map[string]any); ok {
		switch tv := hitsObj["total"].(type) {
		case map[string]any:
			if v, ok := tv["value"].(float64); ok {
				res.TotalHits = int64(v)
			}
			lowerBound = tv["relation"] == "gte"
		case float64:
			res.TotalHits = int64(tv)
		}
	}

	// Prefer tabularizing aggregations when present; otherwise tabularize hits!
	if aggs, ok := parsed["aggregations"].(map[string]any); ok && len(aggs) > 0 {
		cols, rows := flattenESAggregations(aggs, maxRows)
		res.Columns = cols
		res.Rows = rows
		res.RowCount = len(rows)
		// A terms aggregation returns its top buckets only (10 unless size
		// says otherwise); the rest are counted in sum_other_doc_count.
		// Without this the rows read as every group there is.
		if name, other := esBucketsLeftOut(aggs); other > 0 {
			res.Truncated = true
			res.Warnings = append(res.Warnings, fmt.Sprintf("Aggregation %q returned only its top buckets: %d more documents are in buckets left out. Raise the terms \"size\" to see them, and do not sum these rows as a total.", name, other))
		}
	} else {
		cols, rows := flattenESHits(parsed, maxRows)
		res.Columns = cols
		res.Rows = rows
		res.RowCount = len(rows)
		if res.TotalHits > int64(len(rows)) && len(rows) > 0 {
			res.Truncated = true
			of := strconv.FormatInt(res.TotalHits, 10)
			if lowerBound {
				of = "at least " + of
			}
			res.Warnings = append(res.Warnings, fmt.Sprintf("Showing %d of %s matching documents. Use aggregations (aggs) for exact totals.", len(rows), of))
		}
	}
	// Elasticsearch stops counting at 10000 unless asked to go on, and
	// says so only in "relation": "gte". Passed on as totalHits alone, a
	// count question gets 10000 for any larger index.
	if lowerBound {
		res.Warnings = append(res.Warnings, fmt.Sprintf("totalHits %d is a lower bound: at least %d documents match. For the exact count add \"track_total_hits\": true to the query.", res.TotalHits, res.TotalHits))
	}

	// Empty hits and empty aggregations have no inferred columns. Keep the
	// JSON contract consistent with the tabular drivers, even on zero hits.
	if res.Columns == nil {
		res.Columns = []ColumnMeta{}
	}
	if res.Rows == nil {
		res.Rows = [][]any{}
	}
	return res, nil
}

// esBucketsLeftOut finds, anywhere in an aggregation response, the terms
// aggregation with the most documents outside its returned buckets.
func esBucketsLeftOut(node map[string]any) (name string, other int64) {
	for k, v := range node {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if n, ok := m["sum_other_doc_count"].(float64); ok && int64(n) > other {
			name, other = k, int64(n)
		}
		if n, o := esBucketsLeftOut(m); o > other {
			name, other = n, o
		}
		if bs, ok := m["buckets"].([]any); ok {
			for _, b := range bs {
				if bm, ok := b.(map[string]any); ok {
					if n, o := esBucketsLeftOut(bm); o > other {
						name, other = n, o
					}
				}
			}
		}
	}
	return name, other
}

var esFielddataOn = regexp.MustCompile(`(?:fielddata=true on|Fielddata is disabled on) \[([^\]]+)\]`)

// esQueryHint adds the way out to the Elasticsearch errors a model meets
// most and cannot act on from the message alone. Others pass unchanged.
func esQueryHint(ctx context.Context, clients *esClientCache, conn ResolvedConn, idx string, err error) error {
	msg := err.Error()
	if strings.Contains(msg, "no such index") {
		return fmt.Errorf("%w. Index names are exact: list them with ds_list_targets (kind: indices, or aliases) and query one of those", err)
	}
	m := esFielddataOn.FindStringSubmatch(msg)
	if m == nil {
		return err
	}
	// "Please use a keyword field instead" does not say which one. The
	// mapping does: the text field's keyword subfield, when it has one.
	field := m[1]
	for _, c := range fetchESMappingCols(ctx, clients, conn, idx) {
		if c.Name != field {
			continue
		}
		if c.KeywordPath != "" && c.KeywordPath != field {
			return fmt.Errorf("%w. In terms aggregations and sort, use %q instead of %q", err, c.KeywordPath, field)
		}
		return fmt.Errorf("%w. %q has no keyword subfield in this index, so it cannot be aggregated or sorted on: filter on it with match, and group by another field (ds_describe lists each field's keywordPath)", err, field)
	}
	return fmt.Errorf("%w. Aggregate and sort on a keyword field: ds_describe lists each text field's keywordPath (usually %q)", err, field+".keyword")
}

func flattenESHits(parsed map[string]any, maxRows int) ([]ColumnMeta, [][]any) {
	hitsObj, _ := parsed["hits"].(map[string]any)
	rawHits, _ := hitsObj["hits"].([]any)
	if len(rawHits) == 0 {
		return nil, nil
	}
	flatDocs := make([]map[string]any, 0, len(rawHits))
	colSet := map[string]bool{}
	for _, h := range rawHits {
		if len(flatDocs) >= maxRows {
			break
		}
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		doc := map[string]any{}
		if id, ok := hm["_id"]; ok {
			doc["_id"] = id
			colSet["_id"] = true
		}
		if src, ok := hm["_source"].(map[string]any); ok {
			flattenJSONMap("", src, doc, colSet)
		}
		flatDocs = append(flatDocs, doc)
	}
	colNames := make([]string, 0, len(colSet))
	for c := range colSet {
		if c != "_id" {
			colNames = append(colNames, c)
		}
	}
	sort.Strings(colNames)
	if colSet["_id"] {
		colNames = append([]string{"_id"}, colNames...)
	}
	cols := make([]ColumnMeta, len(colNames))
	for i, name := range colNames {
		cols[i] = ColumnMeta{Name: name}
	}
	rows := make([][]any, len(flatDocs))
	for r, doc := range flatDocs {
		row := make([]any, len(colNames))
		for c, name := range colNames {
			row[c] = doc[name]
		}
		rows[r] = row
	}
	return cols, rows
}

func flattenJSONMap(prefix string, src, dst map[string]any, colSet map[string]bool) {
	for k, v := range src {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		switch sub := v.(type) {
		case map[string]any:
			flattenJSONMap(full, sub, dst, colSet)
		case []any:
			raw, _ := json.Marshal(sub)
			dst[full] = string(raw)
			colSet[full] = true
		default:
			dst[full] = v
			colSet[full] = true
		}
	}
}

// flattenESAggregations converts ES bucket & metric aggregations (terms, date_histogram,
// nested sub-aggs, avg/sum/cardinality/percentiles/stats) into clean flat rows.
func flattenESAggregations(aggs map[string]any, maxRows int) ([]ColumnMeta, [][]any) {
	var records []map[string]any
	colOrder := []string{}
	seenCol := map[string]bool{}
	addCol := func(c string) {
		if !seenCol[c] {
			seenCol[c] = true
			colOrder = append(colOrder, c)
		}
	}

	var walk func(node map[string]any, base map[string]any)
	walk = func(node map[string]any, base map[string]any) {
		if len(records) >= maxRows {
			return
		}
		// Separate bucket aggs from metric aggs at this level.
		names := make([]string, 0, len(node))
		for k := range node {
			names = append(names, k)
		}
		sort.Strings(names)

		cur := copyMap(base)
		var bucketKeys []string
		for _, k := range names {
			if k == "doc_count" || k == "key" || k == "key_as_string" || k == "doc_count_error_upper_bound" || k == "sum_other_doc_count" || k == "meta" {
				continue
			}
			m, ok := node[k].(map[string]any)
			if !ok {
				continue
			}
			if _, hasBuckets := m["buckets"]; hasBuckets {
				bucketKeys = append(bucketKeys, k)
				continue
			}
			// Metric agg: {value: ...} or {values: {...}} (percentiles) or stats {count, min, max, avg, sum}
			if val, hasVal := m["value"]; hasVal {
				if vs, ok := m["value_as_string"]; ok {
					cur[k] = vs
				} else {
					cur[k] = val
				}
				addCol(k)
			} else if vals, ok := m["values"].(map[string]any); ok {
				pkeys := make([]string, 0, len(vals))
				for pk := range vals {
					pkeys = append(pkeys, pk)
				}
				sort.Strings(pkeys)
				for _, pk := range pkeys {
					ck := k + "_p" + pk
					cur[ck] = vals[pk]
					addCol(ck)
				}
			} else if _, hasAvg := m["avg"]; hasAvg {
				for _, sk := range []string{"count", "min", "max", "avg", "sum"} {
					if sv, ok := m[sk]; ok {
						ck := k + "_" + sk
						cur[ck] = sv
						addCol(ck)
					}
				}
			}
		}

		if len(bucketKeys) == 0 {
			if len(cur) > 0 {
				records = append(records, cur)
			}
			return
		}

		for _, bk := range bucketKeys {
			bm := node[bk].(map[string]any)
			switch bs := bm["buckets"].(type) {
			case []any:
				for _, rawB := range bs {
					if len(records) >= maxRows {
						return
					}
					b, ok := rawB.(map[string]any)
					if !ok {
						continue
					}
					next := copyMap(cur)
					keyVal := b["key"]
					if ks, ok := b["key_as_string"]; ok {
						keyVal = ks
					}
					next[bk] = keyVal
					addCol(bk)
					if dc, ok := b["doc_count"]; ok {
						next["doc_count"] = dc
						addCol("doc_count")
					}
					walk(b, next)
				}
			case map[string]any:
				// Keyed buckets (e.g. filters agg)
				fkeys := make([]string, 0, len(bs))
				for fk := range bs {
					fkeys = append(fkeys, fk)
				}
				sort.Strings(fkeys)
				for _, fk := range fkeys {
					if len(records) >= maxRows {
						return
					}
					b, ok := bs[fk].(map[string]any)
					if !ok {
						continue
					}
					next := copyMap(cur)
					next[bk] = fk
					addCol(bk)
					if dc, ok := b["doc_count"]; ok {
						next["doc_count"] = dc
						addCol("doc_count")
					}
					walk(b, next)
				}
			}
		}
	}

	walk(aggs, map[string]any{})
	cols := make([]ColumnMeta, len(colOrder))
	for i, c := range colOrder {
		cols[i] = ColumnMeta{Name: c}
	}
	rows := make([][]any, len(records))
	for r, rec := range records {
		row := make([]any, len(colOrder))
		for c, col := range colOrder {
			row[c] = rec[col]
		}
		rows[r] = row
	}
	return cols, rows
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+4)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func compactESError(body []byte) string {
	var e struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != nil {
		if m, ok := e.Error.(map[string]any); ok {
			reason, _ := m["reason"].(string)
			if causes, ok := m["root_cause"].([]any); ok && len(causes) > 0 {
				if cm, ok := causes[0].(map[string]any); ok {
					if cr, ok := cm["reason"].(string); ok && cr != "" {
						return cr
					}
				}
			}
			if reason != "" {
				return reason
			}
		}
		return fmt.Sprint(e.Error)
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
