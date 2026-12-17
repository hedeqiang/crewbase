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
	tokNumber
)

type sqlToken struct {
	kind sqlTokenKind
	val  string // upper-cased for tokWord; unquoted body for tokIdent
	raw  string
	end  int // offset in the source just past the token
}

// escMode describes how a quoted literal or identifier may be escaped in a dialect.
type escMode int

const (
	// escDoubled: only a doubled quote ('' / "" / ``) escapes the quote character.
	escDoubled escMode = iota
	// escBackslash: backslash escapes the next character, doubled quotes also work.
	escBackslash
	// escAmbiguous: the server may or may not honour backslash escapes (e.g. MySQL
	// NO_BACKSLASH_ESCAPES / ANSI_QUOTES, unknown engines). A literal whose extent
	// differs between the two interpretations is rejected.
	escAmbiguous
)

type dollarMode int

const (
	dollarSymbol      dollarMode = iota // '$' is an ordinary symbol / identifier char
	dollarQuotePG                       // $tag$...$tag$ strings; bare $1 placeholders are symbols
	dollarQuoteStrict                   // $tag$...$tag$ heredocs; any other bare '$' is rejected
	dollarReject                        // any '$' outside quotes is rejected
)

type hashMode int

const (
	hashSymbol     hashMode = iota // '#' is an operator / parameter sigil
	hashComment                    // '#' starts a line comment (MySQL)
	hashClickHouse                 // '#!' or '# ' starts a line comment, other '#' rejected
	hashReject                     // dialect unknown: reject '#'
)

type dashMode int

const (
	dashAlways dashMode = iota // '--' always starts a comment
	dashMySQL                  // '--' must be followed by whitespace/control char (MySQL)
	dashStrict                 // unknown: '--' not followed by whitespace is rejected
)

// sqlDialect captures the lexical rules that decide where strings, identifiers and
// comments begin and end. The read-only guard must tokenise exactly like the server,
// otherwise text the guard believes is inside a string/comment is executed as SQL.
type sqlDialect struct {
	name           string
	single         escMode // '...'
	double         escMode // "..." (treated as identifier)
	backtick       bool    // `...` is a quoted identifier
	backtickEsc    escMode
	bracketIdent   bool // [ident] (SQLite)
	eStrings       bool // PostgreSQL E'...' escape strings
	dollar         dollarMode
	dollarInIdent  bool // '$' may appear inside unquoted identifiers
	hash           hashMode
	dash           dashMode
	nestedComments bool // block comments nest (PostgreSQL, ClickHouse); otherwise nested '/*' is rejected
	dual           bool // FROM DUAL is a pseudo table (MySQL)
}

func dialectFor(driver DriverKind) sqlDialect {
	switch driver {
	case DriverPostgres:
		// standard_conforming_strings is pinned on in the connection DSN, so plain
		// '...' literals never treat backslash specially; E'...' always does.
		return sqlDialect{name: "postgres", single: escDoubled, double: escDoubled, eStrings: true,
			dollar: dollarQuotePG, dollarInIdent: true, hash: hashSymbol, dash: dashAlways, nestedComments: true}
	case DriverMySQL:
		return sqlDialect{name: "mysql", single: escAmbiguous, double: escAmbiguous, backtick: true, backtickEsc: escDoubled,
			dollar: dollarSymbol, dollarInIdent: true, hash: hashComment, dash: dashMySQL, dual: true}
	case DriverSQLite:
		return sqlDialect{name: "sqlite", single: escDoubled, double: escDoubled, backtick: true, backtickEsc: escDoubled,
			bracketIdent: true, dollar: dollarReject, dollarInIdent: true, hash: hashSymbol, dash: dashAlways}
	case DriverClickHouse:
		return sqlDialect{name: "clickhouse", single: escBackslash, double: escBackslash, backtick: true, backtickEsc: escBackslash,
			dollar: dollarQuoteStrict, hash: hashClickHouse, dash: dashAlways, nestedComments: true}
	default:
		return sqlDialect{name: "generic", single: escAmbiguous, double: escAmbiguous, backtick: true, backtickEsc: escAmbiguous,
			dollar: dollarReject, hash: hashReject, dash: dashStrict}
	}
}

// quotedEnd returns the index just past the closing quote of the literal that starts
// at src[i] (== q), or -1 if it is unterminated.
func quotedEnd(src string, i int, q byte, backslash bool) int {
	n := len(src)
	j := i + 1
	for j < n {
		c := src[j]
		if backslash && c == '\\' {
			j += 2
			continue
		}
		if c == q {
			if j+1 < n && src[j+1] == q {
				j += 2
				continue
			}
			return j + 1
		}
		j++
	}
	return -1
}

func scanQuoted(src string, i int, q byte, mode escMode, what string) (int, error) {
	var end int
	switch mode {
	case escDoubled:
		end = quotedEnd(src, i, q, false)
	case escBackslash:
		end = quotedEnd(src, i, q, true)
	default:
		plain := quotedEnd(src, i, q, false)
		esc := quotedEnd(src, i, q, true)
		if plain != esc {
			return 0, fmt.Errorf("ambiguous backslash escape in %s: this data source may or may not treat backslash as an escape character; escape quotes by doubling them (%c%c) instead of \\%c", what, q, q, q)
		}
		end = plain
	}
	if end < 0 {
		return 0, fmt.Errorf("unterminated %s in SQL", what)
	}
	return end, nil
}

// skipLineComment returns the index of the newline ending a line comment starting at i.
func skipLineComment(src string, i int) (int, error) {
	n := len(src)
	for i < n && src[i] != '\n' {
		// PostgreSQL ends "--" comments at '\r' while MySQL/SQLite only end at '\n'.
		// A bare carriage return makes the comment extent engine-dependent: reject it.
		if src[i] == '\r' && (i+1 >= n || src[i+1] != '\n') {
			return 0, errors.New("carriage return inside a SQL line comment is not permitted")
		}
		i++
	}
	return i, nil
}

func isDollarTagChar(c byte, first bool) bool {
	if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80 {
		return true
	}
	return !first && c >= '0' && c <= '9'
}

// scanSQL lexes one SQL text with the given dialect's quoting and comment rules so
// read-only checks cannot be bypassed by comments or string literals. Constructs the
// guard cannot lex unambiguously for the dialect are rejected.
func scanSQL(src string, d sqlDialect) ([]sqlToken, error) {
	var out []sqlToken
	n := len(src)
	i := 0
	for i < n {
		ch := src[i]
		if ch == 0 {
			return nil, errors.New("NUL bytes are not permitted in SQL")
		}
		if ch < 0x80 && unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		// -- line comment
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			isComment := true
			if d.dash != dashAlways && i+2 < n && src[i+2] > ' ' {
				if d.dash == dashStrict {
					return nil, errors.New("'--' must be followed by whitespace to start a comment on this data source")
				}
				isComment = false // MySQL: "1--1" is arithmetic
			}
			if isComment {
				end, err := skipLineComment(src, i+2)
				if err != nil {
					return nil, err
				}
				i = end
				continue
			}
		}
		// # comments / operators
		if ch == '#' {
			switch d.hash {
			case hashComment:
				end, err := skipLineComment(src, i+1)
				if err != nil {
					return nil, err
				}
				i = end
				continue
			case hashClickHouse:
				if i+1 < n && (src[i+1] == '!' || src[i+1] == ' ') {
					end, err := skipLineComment(src, i+2)
					if err != nil {
						return nil, err
					}
					i = end
					continue
				}
				return nil, errors.New("'#' is only permitted as a '# ' or '#!' comment on ClickHouse")
			case hashReject:
				return nil, errors.New("'#' is not permitted in queries for this data source")
			}
		}
		// /* block comment */ (reject MySQL/MariaDB executable comments /*! ... */, /*M! ... */)
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			if i+2 < n && (src[i+2] == '!' || (src[i+2] == 'M' && i+3 < n && src[i+3] == '!')) {
				return nil, errors.New("executable MySQL conditional comments (/*! ... */) are not permitted in read-only mode")
			}
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					if !d.nestedComments {
						return nil, errors.New("nested block comments are not permitted in SQL for this data source")
					}
					depth++
					i += 2
					continue
				}
				i++
			}
			if depth > 0 {
				return nil, errors.New("unterminated block comment in SQL")
			}
			continue
		}
		// Dollar-quoted strings ($$...$$ / $tag$...$tag$)
		if ch == '$' && d.dollar != dollarSymbol {
			if d.dollar == dollarReject {
				return nil, errors.New("'$' is not permitted outside string literals for this data source")
			}
			j := i + 1
			for j < n && isDollarTagChar(src[j], j == i+1) {
				j++
			}
			if j < n && src[j] == '$' {
				tag := src[i : j+1]
				end := strings.Index(src[j+1:], tag)
				if end < 0 {
					return nil, errors.New("unterminated dollar-quoted string in SQL")
				}
				stop := j + 1 + end + len(tag)
				out = append(out, sqlToken{kind: tokString, raw: src[i:stop], end: stop})
				i = stop
				continue
			}
			if d.dollar == dollarQuoteStrict {
				return nil, errors.New("'$' is only permitted as part of a $tag$ heredoc for this data source")
			}
			// PostgreSQL positional parameter ($1): plain symbol.
		}
		// Single-quoted string
		if ch == '\'' {
			end, err := scanQuoted(src, i, '\'', d.single, "string literal")
			if err != nil {
				return nil, err
			}
			out = append(out, sqlToken{kind: tokString, raw: src[i:end], end: end})
			i = end
			continue
		}
		// Double-quoted (or backtick-quoted) identifier
		if ch == '"' || (ch == '`' && d.backtick) {
			mode := d.double
			if ch == '`' {
				mode = d.backtickEsc
			}
			end, err := scanQuoted(src, i, ch, mode, "quoted identifier")
			if err != nil {
				return nil, err
			}
			raw := src[i:end]
			inner := raw[1 : len(raw)-1]
			inner = strings.ReplaceAll(inner, string([]byte{ch, ch}), string(ch))
			out = append(out, sqlToken{kind: tokIdent, val: inner, raw: raw, end: end})
			i = end
			continue
		}
		// Bracket-quoted identifier [col] (SQLite only; elsewhere '[' is an array subscript)
		if ch == '[' && d.bracketIdent {
			end := strings.IndexByte(src[i+1:], ']')
			if end < 0 {
				return nil, errors.New("unterminated bracket identifier in SQL")
			}
			raw := src[i : i+1+end+1]
			out = append(out, sqlToken{kind: tokIdent, val: raw[1 : len(raw)-1], raw: raw, end: i + 1 + end + 1})
			i = i + 1 + end + 1
			continue
		}
		// Numeric literal (an identifier that merely starts with digits stays a word, as in MySQL)
		if ch >= '0' && ch <= '9' {
			start := i
			for i < n && src[i] >= '0' && src[i] <= '9' {
				i++
			}
			if i+1 < n && src[i] == '.' && src[i+1] >= '0' && src[i+1] <= '9' {
				i++
				for i < n && src[i] >= '0' && src[i] <= '9' {
					i++
				}
			}
			if i < n && (src[i] == 'e' || src[i] == 'E') {
				k := i + 1
				if k < n && (src[k] == '+' || src[k] == '-') {
					k++
				}
				if k < n && src[k] >= '0' && src[k] <= '9' {
					i = k
					for i < n && src[i] >= '0' && src[i] <= '9' {
						i++
					}
				}
			}
			if i < n && isWordPart(src[i], d) {
				for i < n && isWordPart(src[i], d) {
					i++
				}
				raw := src[start:i]
				out = append(out, sqlToken{kind: tokWord, val: strings.ToUpper(raw), raw: raw, end: i})
				continue
			}
			out = append(out, sqlToken{kind: tokNumber, val: src[start:i], raw: src[start:i], end: i})
			continue
		}
		// Identifier / keyword
		if isWordStart(ch) {
			start := i
			i++
			for i < n && isWordPart(src[i], d) {
				i++
			}
			raw := src[start:i]
			// PostgreSQL escape string E'...': backslash always escapes.
			if d.eStrings && (raw == "E" || raw == "e") && i < n && src[i] == '\'' {
				end, err := scanQuoted(src, i, '\'', escBackslash, "escape string literal")
				if err != nil {
					return nil, err
				}
				out = append(out, sqlToken{kind: tokString, raw: src[start:end], end: end})
				i = end
				continue
			}
			out = append(out, sqlToken{kind: tokWord, val: strings.ToUpper(raw), raw: raw, end: i})
			continue
		}
		// Single symbol
		out = append(out, sqlToken{kind: tokSymbol, val: string(ch), raw: string(ch), end: i + 1})
		i++
	}
	return out, nil
}

func isWordStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c >= 0x80
}

func isWordPart(c byte, d sqlDialect) bool {
	return isWordStart(c) || (c >= '0' && c <= '9') || (c == '$' && d.dollarInIdent)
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
	"DISCARD":    true,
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
	"SLEEP":                true,
	"SLEEPEACHROW":         true, // ClickHouse
	"PG_SLEEP":             true,
	"PG_SLEEP_FOR":         true,
	"PG_SLEEP_UNTIL":       true,
	"BENCHMARK":            true,
	"LOAD_FILE":            true,
	"PG_READ_FILE":         true,
	"PG_READ_BINARY_FILE":  true,
	"PG_LS_DIR":            true,
	"PG_STAT_FILE":         true,
	"PG_TERMINATE_BACKEND": true,
	"PG_CANCEL_BACKEND":    true,
	"LO_IMPORT":            true,
	"LO_EXPORT":            true,
	"DBLINK":               true,
	"DBLINK_EXEC":          true,
	"DBLINK_CONNECT":       true,
	"DBLINK_CONNECT_U":     true,
	"DBLINK_OPEN":          true,
	"DBLINK_SEND_QUERY":    true,
	"FILE":                 true,
	"URL":                  true,
	"REMOTE":               true,
	"MYSQL":                true,
	"POSTGRESQL":           true,
	// Session state must not leak across pooled connections (and set_config could
	// switch off default_transaction_read_only / standard_conforming_strings).
	"SET_CONFIG":                  true,
	"PG_ADVISORY_LOCK":            true,
	"PG_ADVISORY_LOCK_SHARED":     true,
	"PG_TRY_ADVISORY_LOCK":        true,
	"PG_TRY_ADVISORY_LOCK_SHARED": true,
	"PG_NOTIFY":                   true,
	"PG_LOGICAL_EMIT_MESSAGE":     true,
	"GET_LOCK":                    true,
	"RELEASE_LOCK":                true,
	"RELEASE_ALL_LOCKS":           true,
	// PostgreSQL functions that execute arbitrary SQL text (bypass table policy).
	"QUERY_TO_XML":                  true,
	"QUERY_TO_XMLSCHEMA":            true,
	"QUERY_TO_XML_AND_XMLSCHEMA":    true,
	"TABLE_TO_XML":                  true,
	"TABLE_TO_XMLSCHEMA":            true,
	"TABLE_TO_XML_AND_XMLSCHEMA":    true,
	"CURSOR_TO_XML":                 true,
	"CURSOR_TO_XMLSCHEMA":           true,
	"SCHEMA_TO_XML":                 true,
	"SCHEMA_TO_XMLSCHEMA":           true,
	"SCHEMA_TO_XML_AND_XMLSCHEMA":   true,
	"DATABASE_TO_XML":               true,
	"DATABASE_TO_XMLSCHEMA":         true,
	"DATABASE_TO_XML_AND_XMLSCHEMA": true,
	// ClickHouse external / exfiltration table functions.
	"REMOTESECURE":            true,
	"URLCLUSTER":              true,
	"S3":                      true,
	"S3CLUSTER":               true,
	"GCS":                     true,
	"HDFS":                    true,
	"HDFSCLUSTER":             true,
	"AZUREBLOBSTORAGE":        true,
	"AZUREBLOBSTORAGECLUSTER": true,
	"JDBC":                    true,
	"ODBC":                    true,
	"SQLITE":                  true,
	"MONGODB":                 true,
	"REDIS":                   true,
	"EXECUTABLE":              true,
}

// policySensitiveFunction reports functions that read tables named in string
// arguments (so the table policy cannot see them). Rejected when a table policy is active.
func policySensitiveFunction(upper string) bool {
	switch upper {
	case "JOINGET", "JOINGETORNULL", "HASCOLUMNINTABLE", "CLUSTER", "CLUSTERALLREPLICAS", "LOOP", "INPUT", "MERGETREEINDEX":
		return true
	}
	return strings.HasPrefix(upper, "DICT") || strings.HasPrefix(upper, "PRAGMA_")
}

var safeSQLitePragmas = map[string]bool{
	"TABLE_INFO":       true,
	"TABLE_XINFO":      true,
	"TABLE_LIST":       true,
	"INDEX_LIST":       true,
	"INDEX_INFO":       true,
	"FOREIGN_KEY_LIST": true,
	"DATABASE_LIST":    true,
}

// SQLCheckResult returns the cleaned single statement and referenced tables.
type SQLCheckResult struct {
	Cleaned     string
	FirstKW     string
	Tables      []string
	IsWrappable bool // true for SELECT / WITH (eligible for outer LIMIT wrapper)

	analysis *sqlAnalysis // token-level structure reused by SQL result masking
}

// ValidateReadOnlySQL strictly verifies that query is a single read-only SQL statement
// and checks table access against allow/deny lists. Table extraction fails closed when
// an allow/deny list is configured.
func ValidateReadOnlySQL(driver DriverKind, rawSQL string, allowTables, denyTables []string) (SQLCheckResult, error) {
	return validateReadOnlySQL(driver, rawSQL, allowTables, denyTables, false)
}

// validateReadOnlySQLForConfig applies the data source's full policy; table-scoped
// mask rules also require confident table extraction.
func validateReadOnlySQLForConfig(cfg DataSourceConfig, driver DriverKind, rawSQL string) (SQLCheckResult, error) {
	return validateReadOnlySQL(driver, rawSQL, cfg.AllowTables, cfg.DenyTables, hasTableScopedMaskRules(cfg))
}

func hasTableScopedMaskRules(cfg DataSourceConfig) bool {
	for k, m := range cfg.MaskRules {
		if (cfg.AutoMaskPII || m != MaskNone) && strings.Contains(k, ".") {
			return true
		}
	}
	return false
}

func validateReadOnlySQL(driver DriverKind, rawSQL string, allowTables, denyTables []string, strict bool) (SQLCheckResult, error) {
	cleaned := strings.TrimSpace(rawSQL)
	if cleaned == "" {
		return SQLCheckResult{}, errors.New("query is empty")
	}
	d := dialectFor(driver)
	toks, err := scanSQL(cleaned, d)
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
	// End the cleaned SQL at its last token so wrapping never breaks: what
	// follows is only semicolons and comments, and a trailing "-- note"
	// would comment out the wrapper's closing parenthesis ("incomplete
	// input"), while "; -- note" would leave the semicolon inside it.
	cleaned = strings.TrimSpace(cleaned[:toks[lastNonSemi].end])

	first := toks[0]
	// Allow parenthesized SELECT like "(SELECT ...) UNION (SELECT ...)"
	firstKW := first.val
	if first.kind == tokSymbol && first.val == "(" {
		k := 0
		for k < len(toks) && toks[k].kind == tokSymbol && toks[k].val == "(" {
			k++
		}
		if k >= len(toks) || toks[k].kind != tokWord {
			return SQLCheckResult{}, fmt.Errorf("read-only queries must start with SELECT, WITH, EXPLAIN, SHOW, or DESCRIBE (got %q)", first.raw)
		}
		firstKW = toks[k].val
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
	for i, tk := range toks {
		if tk.kind != tokWord && tk.kind != tokIdent {
			continue
		}
		isCall := i+1 < len(toks) && toks[i+1].kind == tokSymbol && toks[i+1].val == "("
		upper := tk.val
		if tk.kind == tokIdent {
			upper = strings.ToUpper(tk.val)
		}
		// Reject dangerous function calls like sleep(5), pg_sleep(5), load_file('/etc/passwd'), url(...),
		// including quoted names such as "pg_sleep"(5).
		if isCall && forbiddenFunctions[upper] {
			return SQLCheckResult{}, fmt.Errorf("function %s() is blocked in read-only mode", upper)
		}
		if tk.kind != tokWord {
			continue
		}
		if forbiddenKeywords[tk.val] {
			return SQLCheckResult{}, fmt.Errorf("keyword %q is blocked in read-only mode", tk.val)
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
	}

	policy := strict || len(allowTables) > 0 || len(denyTables) > 0
	an, err := analyzeSQL(toks, d, firstKW)
	if err != nil {
		return SQLCheckResult{}, err
	}
	if policy && len(an.unsure) > 0 {
		return SQLCheckResult{}, fmt.Errorf("query cannot be verified against this data source's table access policy (%s); simplify the FROM clause or reference tables directly", an.unsure[0])
	}
	tables := an.tableNames()

	// Enforce table allowlist / denylist
	if len(allowTables) > 0 || len(denyTables) > 0 {
		for _, tbl := range tables {
			if err := checkQueryTableAccess(tbl, allowTables, denyTables); err != nil {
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
		analysis:    an,
	}, nil
}

// checkQueryTableAccess is CheckTableAccess plus a fail-closed rule for unqualified
// table names in queries: a schema-qualified deny pattern such as "billing.invoices"
// also blocks a bare "invoices", because the search_path / current database that
// resolves the bare name is not known to the guard.
func checkQueryTableAccess(target string, allow, deny []string) error {
	if err := CheckTableAccess(target, allow, deny); err != nil {
		return err
	}
	norm := strings.ToLower(strings.TrimSpace(target))
	if strings.Contains(norm, ".") {
		return nil
	}
	for _, d := range deny {
		p := strings.ToLower(strings.TrimSpace(d))
		if dot := strings.LastIndex(p, "."); dot >= 0 && matchPattern(p[dot+1:], norm) {
			return fmt.Errorf("access to %q is denied by data source policy", target)
		}
	}
	return nil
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
