package datasources

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

type sqlTokenKind int

const (
	tokWord sqlTokenKind = iota
	tokSymbol
	tokString
	tokIdent
)

type sqlToken struct {
	kind sqlTokenKind
	val  string // upper-cased for tokWord
	raw  string
}

// scanSQL lexes SQL statements accurately across quotes, comments, and PostgreSQL dollar quotes
// so read-only checks cannot be bypassed by comments or string literals.
func scanSQL(src string) ([]sqlToken, error) {
	var out []sqlToken
	n := len(src)
	i := 0
	for i < n {
		ch := src[i]
		// whitespace
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		// -- line comment
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// # MySQL line comment
		if ch == '#' {
			i++
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// /* block comment */ (including MySQL /*! ... */ conditional comments — reject conditional write tricks)
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			if i+2 < n && src[i+2] == '!' {
				return nil, errors.New("executable MySQL conditional comments (/*! ... */) are not permitted in read-only mode")
			}
			i += 2
			closed := false
			for i+1 < n {
				if src[i] == '*' && src[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated block comment in SQL")
			}
			continue
		}
		// PostgreSQL dollar-quoted string: $$...$$ or $tag$...$tag$
		if ch == '$' {
			j := i + 1
			for j < n && (src[j] == '_' || (src[j] >= 'a' && src[j] <= 'z') || (src[j] >= 'A' && src[j] <= 'Z') || (j > i+1 && src[j] >= '0' && src[j] <= '9')) {
				j++
			}
			if j < n && src[j] == '$' {
				tag := src[i : j+1]
				end := strings.Index(src[j+1:], tag)
				if end < 0 {
					return nil, errors.New("unterminated dollar-quoted string in SQL")
				}
				raw := src[i : j+1+end+len(tag)]
				out = append(out, sqlToken{kind: tokString, raw: raw})
				i = j + 1 + end + len(tag)
				continue
			}
		}
		// Single-quoted string
		if ch == '\'' {
			start := i
			i++
			closed := false
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated string literal in SQL")
			}
			out = append(out, sqlToken{kind: tokString, raw: src[start:i]})
			continue
		}
		// Double-quoted or backtick-quoted identifier
		if ch == '"' || ch == '`' {
			q := ch
			start := i
			i++
			closed := false
			for i < n {
				if src[i] == q {
					if i+1 < n && src[i+1] == q {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated quoted identifier in SQL")
			}
			raw := src[start:i]
			inner := raw[1 : len(raw)-1]
			out = append(out, sqlToken{kind: tokIdent, val: inner, raw: raw})
			continue
		}
		// Bracket-quoted identifier [col]
		if ch == '[' {
			start := i
			end := strings.IndexByte(src[i+1:], ']')
			if end < 0 {
				return nil, errors.New("unterminated bracket identifier in SQL")
			}
			raw := src[start : i+1+end+1]
			out = append(out, sqlToken{kind: tokIdent, val: raw[1 : len(raw)-1], raw: raw})
			i = i + 1 + end + 1
			continue
		}
		// Identifier / keyword
		if isWordStart(ch) {
			start := i
			i++
			for i < n && isWordPart(src[i]) {
				i++
			}
			raw := src[start:i]
			out = append(out, sqlToken{kind: tokWord, val: strings.ToUpper(raw), raw: raw})
			continue
		}
		// Single symbol
		out = append(out, sqlToken{kind: tokSymbol, val: string(ch), raw: string(ch)})
		i++
	}
	return out, nil
}

func isWordStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c >= 0x80
}

func isWordPart(c byte) bool {
	return isWordStart(c) || (c >= '0' && c <= '9') || c == '$'
}

var allowedFirstKeywords = map[string]bool{
	"SELECT":   true,
	"WITH":     true,
	"EXPLAIN":  true,
	"SHOW":     true,
	"DESCRIBE": true,
	"DESC":     true,
	"PRAGMA":   true,
	"VALUES":   true,
}

var forbiddenKeywords = map[string]bool{
	"INSERT":     true,
	"UPDATE":     true,
	"DELETE":     true,
	"DROP":       true,
	"ALTER":      true,
	"CREATE":     true,
	"TRUNCATE":   true,
	"REPLACE":    true,
	"MERGE":      true,
	"GRANT":      true,
	"REVOKE":     true,
	"CALL":       true,
	"EXEC":       true,
	"EXECUTE":    true,
	"COPY":       true,
	"ATTACH":     true,
	"DETACH":     true,
	"VACUUM":     true,
	"REINDEX":    true,
	"LOAD":       true,
	"OUTFILE":    true,
	"DUMPFILE":   true,
	"LOCK":       true,
	"UNLOCK":     true,
	"SET":        true,
	"KILL":       true,
	"SHUTDOWN":   true,
	"FLUSH":      true,
	"RESET":      true,
	"PURGE":      true,
	"HANDLER":    true,
	"PREPARE":    true,
	"DEALLOCATE": true,
	"DO":         true,
	"LISTEN":     true,
	"NOTIFY":     true,
	"BEGIN":      true,
	"COMMIT":     true,
	"ROLLBACK":   true,
	"SAVEPOINT":  true,
	"IMPORT":     true,
	"INSTALL":    true,
	"UNINSTALL":  true,
}

var forbiddenFunctions = map[string]bool{
	"SLEEP":                  true,
	"PG_SLEEP":               true,
	"PG_SLEEP_FOR":           true,
	"PG_SLEEP_UNTIL":         true,
	"BENCHMARK":              true,
	"LOAD_FILE":              true,
	"PG_READ_FILE":           true,
	"PG_READ_BINARY_FILE":    true,
	"PG_LS_DIR":              true,
	"PG_STAT_FILE":           true,
	"PG_TERMINATE_BACKEND":   true,
	"PG_CANCEL_BACKEND":      true,
	"LO_IMPORT":              true,
	"LO_EXPORT":              true,
	"DBLINK":                 true,
	"DBLINK_EXEC":            true,
	"FILE":                   true,
	"URL":                    true,
	"REMOTE":                 true,
	"MYSQL":                  true,
	"POSTGRESQL":             true,
}

var safeSQLitePragmas = map[string]bool{
	"TABLE_INFO":     true,
	"TABLE_XINFO":    true,
	"TABLE_LIST":     true,
	"INDEX_LIST":     true,
	"INDEX_INFO":     true,
	"FOREIGN_KEY_LIST": true,
	"DATABASE_LIST":  true,
}

// SQLCheckResult returns the cleaned single statement and referenced tables.
type SQLCheckResult struct {
	Cleaned    string
	FirstKW    string
	Tables     []string
	IsWrappable bool // true for SELECT / WITH (eligible for outer LIMIT wrapper)
}

// ValidateReadOnlySQL strictly verifies that query is a single read-only SQL statement
// and checks table access against allow/deny lists.
func ValidateReadOnlySQL(driver DriverKind, rawSQL string, allowTables, denyTables []string) (SQLCheckResult, error) {
	cleaned := strings.TrimSpace(rawSQL)
	if cleaned == "" {
		return SQLCheckResult{}, errors.New("query is empty")
	}
	toks, err := scanSQL(cleaned)
	if err != nil {
		return SQLCheckResult{}, err
	}
	if len(toks) == 0 {
		return SQLCheckResult{}, errors.New("query contains no SQL tokens")
	}

	// Reject multi-statement queries: allow at most trailing semicolons.
	lastNonSemi := len(toks) - 1
	for lastNonSemi >= 0 && toks[lastNonSemi].kind == tokSymbol && toks[lastNonSemi].val == ";" {
		lastNonSemi--
	}
	if lastNonSemi < 0 {
		return SQLCheckResult{}, errors.New("query is empty")
	}
	for i := 0; i <= lastNonSemi; i++ {
		if toks[i].kind == tokSymbol && toks[i].val == ";" {
			return SQLCheckResult{}, errors.New("multiple SQL statements are not allowed; run one read-only query at a time")
		}
	}
	toks = toks[:lastNonSemi+1]
	// Strip trailing semicolons from cleaned SQL so wrapping never breaks.
	cleaned = strings.TrimRight(strings.TrimSpace(cleaned), ";")
	cleaned = strings.TrimSpace(cleaned)

	first := toks[0]
	// Allow parenthesized SELECT like "(SELECT ...) UNION (SELECT ...)"
	firstKW := first.val
	if first.kind == tokSymbol && first.val == "(" && len(toks) > 1 && toks[1].kind == tokWord {
		firstKW = toks[1].val
	} else if first.kind != tokWord {
		return SQLCheckResult{}, fmt.Errorf("read-only queries must start with SELECT, WITH, EXPLAIN, SHOW, or DESCRIBE (got %q)", first.raw)
	}
	if !allowedFirstKeywords[firstKW] {
		return SQLCheckResult{}, fmt.Errorf("statement starting with %q is blocked: only read-only queries are permitted", firstKW)
	}
	if firstKW == "PRAGMA" {
		if driver != DriverSQLite {
			return SQLCheckResult{}, errors.New("PRAGMA is only allowed on SQLite data sources")
		}
		if len(toks) < 2 || toks[1].kind != tokWord || !safeSQLitePragmas[toks[1].val] {
			return SQLCheckResult{}, errors.New("only read-only schema inspection PRAGMAs are allowed")
		}
		for _, tk := range toks {
			if tk.kind == tokSymbol && tk.val == "=" {
				return SQLCheckResult{}, errors.New("PRAGMA assignment is not allowed in read-only mode")
			}
		}
	}

	// Scan all tokens for forbidden write/DDL/admin keywords, locking clauses, and dangerous functions.
	var tables []string
	for i, tk := range toks {
		if tk.kind != tokWord {
			continue
		}
		if forbiddenKeywords[tk.val] {
			// Allow "ANALYZE" only if not mutating — wait: EXPLAIN ANALYZE executes query, still read-only if inner is read-only.
			// Allow "SET" only inside PG/MySQL types? No, SET keyword outside quotes is not needed in standard SELECT.
			return SQLCheckResult{}, fmt.Errorf("keyword %q is blocked in read-only mode", tk.val)
		}
		// Reject dangerous function calls like sleep(5), pg_sleep(5), load_file('/etc/passwd'), url(...)
		if forbiddenFunctions[tk.val] && i+1 < len(toks) && toks[i+1].kind == tokSymbol && toks[i+1].val == "(" {
			return SQLCheckResult{}, fmt.Errorf("function %s() is blocked in read-only mode", tk.val)
		}
		// Reject row-locking clauses: FOR UPDATE, FOR SHARE, FOR KEY SHARE, FOR NO KEY UPDATE
		if tk.val == "FOR" && i+1 < len(toks) && toks[i+1].kind == tokWord {
			next := toks[i+1].val
			if next == "UPDATE" || next == "SHARE" || next == "NO" || next == "KEY" {
				return SQLCheckResult{}, errors.New("row-locking FOR UPDATE/SHARE clauses are not permitted in read-only mode")
			}
		}
		// Reject SELECT ... INTO table
		if tk.val == "INTO" && (i == 0 || toks[i-1].val != "CAST") {
			return SQLCheckResult{}, errors.New("INTO clause is blocked in read-only mode")
		}
		// Extract table names following FROM or JOIN for allow/deny checks
		if tk.val == "FROM" || tk.val == "JOIN" {
			if tbl := extractTableRef(toks, i+1); tbl != "" {
				tables = append(tables, tbl)
			}
		}
	}

	// Enforce table allowlist / denylist
	if len(allowTables) > 0 || len(denyTables) > 0 {
		for _, tbl := range tables {
			if err := CheckTableAccess(tbl, allowTables, denyTables); err != nil {
				return SQLCheckResult{}, err
			}
		}
	}

	isWrappable := firstKW == "SELECT" || firstKW == "WITH"
	return SQLCheckResult{
		Cleaned:     cleaned,
		FirstKW:     firstKW,
		Tables:      tables,
		IsWrappable: isWrappable,
	}, nil
}

func extractTableRef(toks []sqlToken, idx int) string {
	if idx >= len(toks) {
		return ""
	}
	tk := toks[idx]
	// Subquery: FROM (SELECT ...)
	if tk.kind == tokSymbol && tk.val == "(" {
		return ""
	}
	// Skip LATERAL / ONLY
	if tk.kind == tokWord && (tk.val == "LATERAL" || tk.val == "ONLY") {
		return extractTableRef(toks, idx+1)
	}
	if tk.kind != tokWord && tk.kind != tokIdent {
		return ""
	}
	name := tk.raw
	if tk.kind == tokIdent {
		name = tk.val
	}
	// Handle schema.table
	if idx+2 < len(toks) && toks[idx+1].kind == tokSymbol && toks[idx+1].val == "." {
		t2 := toks[idx+2]
		if t2.kind == tokWord || t2.kind == tokIdent {
			part2 := t2.raw
			if t2.kind == tokIdent {
				part2 = t2.val
			}
			name = name + "." + part2
		}
	}
	return strings.TrimSpace(name)
}

// CheckTableAccess verifies a table or index name against allow/deny patterns (supports glob *).
func CheckTableAccess(target string, allow, deny []string) error {
	norm := strings.ToLower(strings.TrimSpace(target))
	short := norm
	if dot := strings.LastIndex(norm, "."); dot >= 0 {
		short = norm[dot+1:]
	}
	for _, d := range deny {
		if matchPattern(d, norm) || matchPattern(d, short) {
			return fmt.Errorf("access to %q is denied by data source policy", target)
		}
	}
	if len(allow) > 0 {
		for _, a := range allow {
			if matchPattern(a, norm) || matchPattern(a, short) {
				return nil
			}
		}
		return fmt.Errorf("access to %q is not in this data source's allowed tables/indices", target)
	}
	return nil
}

func matchPattern(pattern, name string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	if p == name {
		return true
	}
	ok, _ := path.Match(p, name)
	return ok
}

// WrapSQLLimit safely caps a SELECT/WITH query to maxRows+1 so we can accurately detect truncation
// without mutating inner ORDER BY, GROUP BY, or UNION semantics.
func WrapSQLLimit(driver DriverKind, cleanedSQL string, maxRows int) string {
	limit := maxRows + 1
	if driver == DriverClickHouse {
		return fmt.Sprintf("SELECT * FROM (%s) AS _cb_q LIMIT %d", cleanedSQL, limit)
	}
	return fmt.Sprintf("SELECT * FROM (%s) AS _cb_q LIMIT %d", cleanedSQL, limit)
}

// ValidateESRequest validates an Elasticsearch index target and JSON Query DSL body,
// enforcing read-only rules, index allow/deny lists, and max size cap.
func ValidateESRequest(index, body string, maxRows int, allow, deny []string) (cleanIndex string, cleanBody []byte, err error) {
	idx := strings.TrimSpace(index)
	if idx == "" {
		return "", nil, errors.New("elasticsearch index name is required")
	}
	// Block path traversal, query params, or API endpoint smuggling
	if strings.ContainsAny(idx, "/?&#\\") || strings.Contains(idx, "..") {
		return "", nil, fmt.Errorf("invalid elasticsearch index %q", idx)
	}
	if len(allow) > 0 || len(deny) > 0 {
		for _, part := range strings.Split(idx, ",") {
			if err := CheckTableAccess(strings.TrimSpace(part), allow, deny); err != nil {
				return "", nil, err
			}
		}
	}

	raw := strings.TrimSpace(body)
	if raw == "" {
		raw = `{"query":{"match_all":{}}}`
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", nil, fmt.Errorf("invalid Elasticsearch JSON DSL: %w", err)
	}
	// Block destructive/scripted fields
	if _, ok := doc["script_fields"]; ok {
		return "", nil, errors.New("script_fields are disabled in read-only mode")
	}
	// Enforce size cap (preserve size: 0 for pure aggregation queries)
	hasAggs := doc["aggs"] != nil || doc["aggregations"] != nil
	if szVal, ok := doc["size"]; ok {
		if f, ok := szVal.(float64); ok {
			sz := int(f)
			if sz < 0 {
				doc["size"] = 0
			} else if sz > maxRows {
				doc["size"] = maxRows
			}
		} else {
			doc["size"] = minInt(maxRows, 100)
		}
	} else {
		if hasAggs {
			doc["size"] = 0
		} else {
			doc["size"] = minInt(maxRows, 100)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return "", nil, err
	}
	return idx, out, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
