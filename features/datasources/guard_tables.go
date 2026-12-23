package datasources

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// tableRef is one physical table (or view) reference found in a query.
type tableRef struct {
	name string // dotted, unquoted name as written (e.g. "billing.invoices")
	pos  int    // token index of the first name part
}

// cteDef is one WITH-clause common table expression.
type cteDef struct {
	name                 string
	scopeStart, scopeEnd int // token range in which the name refers to the CTE
}

// sqlAnalysis is the token-level structure of one validated statement: bracket
// nesting, table references and CTEs used to enforce table access.
type sqlAnalysis struct {
	toks    []sqlToken
	match   []int // partner index for ( ) [ ] { }; -1 otherwise
	parent  []int // innermost enclosing open bracket; -1 at top level
	dialect sqlDialect
	firstKW string

	refs   []tableRef
	ctes   []cteDef
	unsure []string // constructs table extraction could not parse confidently

	visitedJoin map[int]bool
}

var closingBracket = map[string]string{"(": ")", "[": "]", "{": "}"}

func analyzeSQL(toks []sqlToken, d sqlDialect, firstKW string) (*sqlAnalysis, error) {
	a := &sqlAnalysis{
		toks:        toks,
		match:       make([]int, len(toks)),
		parent:      make([]int, len(toks)),
		dialect:     d,
		firstKW:     firstKW,
		visitedJoin: map[int]bool{},
	}
	var stack []int
	for i, tk := range toks {
		a.match[i] = -1
		a.parent[i] = -1
		if len(stack) > 0 {
			a.parent[i] = stack[len(stack)-1]
		}
		if tk.kind != tokSymbol {
			continue
		}
		switch tk.val {
		case "(", "[", "{":
			stack = append(stack, i)
		case ")", "]", "}":
			if len(stack) == 0 {
				return nil, errors.New("unbalanced brackets in SQL")
			}
			open := stack[len(stack)-1]
			if closingBracket[toks[open].val] != tk.val {
				return nil, errors.New("unbalanced brackets in SQL")
			}
			stack = stack[:len(stack)-1]
			a.match[open] = i
			a.match[i] = open
			a.parent[i] = a.parent[open]
		}
	}
	if len(stack) > 0 {
		return nil, errors.New("unbalanced brackets in SQL")
	}
	a.parseCTEs()
	a.collect()
	return a, nil
}

func (a *sqlAnalysis) note(format string, args ...any) {
	a.unsure = append(a.unsure, fmt.Sprintf(format, args...))
}

func (a *sqlAnalysis) isSym(i int, v string) bool {
	return i >= 0 && i < len(a.toks) && a.toks[i].kind == tokSymbol && a.toks[i].val == v
}

func (a *sqlAnalysis) isWord(i int, vals ...string) bool {
	if i < 0 || i >= len(a.toks) || a.toks[i].kind != tokWord {
		return false
	}
	for _, v := range vals {
		if a.toks[i].val == v {
			return true
		}
	}
	return false
}

func (a *sqlAnalysis) isName(i int) bool {
	return i >= 0 && i < len(a.toks) && (a.toks[i].kind == tokWord || a.toks[i].kind == tokIdent)
}

func (a *sqlAnalysis) isOpen(i int) bool {
	return i >= 0 && i < len(a.toks) && a.toks[i].kind == tokSymbol && closingBracket[a.toks[i].val] != ""
}

// groupEnd returns the index of the bracket closing the group that contains i (or len(toks)).
func (a *sqlAnalysis) groupEnd(i int) int {
	if p := a.parent[i]; p >= 0 {
		return a.match[p]
	}
	return len(a.toks)
}

func identName(tk sqlToken) string {
	if tk.kind == tokIdent {
		return tk.val
	}
	return tk.raw
}

// qualifiedName reads name(.name)* starting at i.
func (a *sqlAnalysis) qualifiedName(i int) (parts []string, next int) {
	parts = []string{identName(a.toks[i])}
	next = i + 1
	for a.isSym(next, ".") && a.isName(next+1) {
		parts = append(parts, identName(a.toks[next+1]))
		next += 2
	}
	return parts, next
}

func (a *sqlAnalysis) isQueryStart(i int) bool {
	return a.isWord(i, "SELECT", "WITH", "VALUES", "TABLE", "FROM")
}

// parseCTEs records WITH-clause CTE names and their scopes so references to them are
// not mistaken for physical tables, while same-named real tables outside the scope
// are still checked.
func (a *sqlAnalysis) parseCTEs() {
	for i := range a.toks {
		if !a.isWord(i, "WITH") {
			continue
		}
		if i > 0 && !a.isSym(i-1, "(") && !a.isWord(i-1, "EXPLAIN", "ANALYZE", "VERBOSE") {
			continue // WITH ROLLUP / WITH ORDINALITY / WITH TOTALS / WITH TIME ZONE ...
		}
		end := a.groupEnd(i)
		j := i + 1
		recursive := false
		if a.isWord(j, "RECURSIVE") {
			recursive = true
			j++
		}
		for j < end {
			parsed := false
			if a.isName(j) {
				k := j + 1
				if a.isSym(k, "(") {
					k = a.match[k] + 1
				}
				if a.isWord(k, "AS") {
					k++
					if a.isWord(k, "NOT") {
						k++
					}
					if a.isWord(k, "MATERIALIZED") {
						k++
					}
					if a.isSym(k, "(") {
						c := cteDef{name: identName(a.toks[j]), scopeEnd: end}
						if recursive {
							c.scopeStart = j
						} else {
							c.scopeStart = a.match[k] + 1
						}
						a.ctes = append(a.ctes, c)
						j = a.match[k] + 1
						parsed = true
					}
				}
			}
			if !parsed {
				// ClickHouse scalar form: WITH <expr> AS name
				k := j
				for k < end && !a.isWord(k, "AS") && !a.isSym(k, ",") && !a.isWord(k, "SELECT") {
					if a.isOpen(k) {
						k = a.match[k]
					}
					k++
				}
				if !a.isWord(k, "AS") || !a.isName(k+1) {
					a.note("unrecognised WITH clause")
					break
				}
				j = k + 2
			}
			if a.isSym(j, ",") {
				j++
				continue
			}
			break
		}
	}
}

func (a *sqlAnalysis) isCTERef(name string, pos int) bool {
	for _, c := range a.ctes {
		if strings.EqualFold(c.name, name) && pos >= c.scopeStart && pos < c.scopeEnd {
			return true
		}
	}
	return false
}

// isTableFrom distinguishes FROM clauses from FROM inside special function syntax
// such as EXTRACT(YEAR FROM ts), SUBSTRING(s FROM 2) or a IS DISTINCT FROM b.
func (a *sqlAnalysis) isTableFrom(i int) bool {
	if i >= 2 && a.isWord(i-1, "DISTINCT") && a.isWord(i-2, "IS", "NOT") {
		return false
	}
	p := a.parent[i]
	if p < 0 || !a.isSym(p, "(") {
		return true
	}
	k := p + 1
	for a.isSym(k, "(") {
		k++
	}
	if a.isQueryStart(k) {
		return true
	}
	return !(p > 0 && a.isName(p-1))
}

var joinWords = map[string]bool{
	"NATURAL": true, "LEFT": true, "RIGHT": true, "FULL": true, "INNER": true, "OUTER": true,
	"CROSS": true, "SEMI": true, "ANTI": true, "ANY": true, "ALL": true, "ASOF": true,
	"GLOBAL": true, "PASTE": true, "ARRAY": true,
}

// fromStopWords end a table factor (cannot be an implicit alias).
var fromStopWords = map[string]bool{
	"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true, "OFFSET": true,
	"FETCH": true, "UNION": true, "INTERSECT": true, "EXCEPT": true, "MINUS": true, "WINDOW": true,
	"QUALIFY": true, "FOR": true, "INTO": true, "PREWHERE": true, "SETTINGS": true, "FORMAT": true,
	"RETURNING": true, "LIKE": true, "FROM": true, "IN": true, "START": true, "CONNECT": true,
	"PROCEDURE": true, "LOCK": true, "WITH": true, "SELECT": true, "VALUES": true,
	"ON": true, "USING": true, "JOIN": true, "STRAIGHT_JOIN": true, "AS": true,
	"FINAL": true, "SAMPLE": true, "TABLESAMPLE": true, "PARTITION": true, "INDEXED": true,
	"NOT": true, "LATERAL": true, "ONLY": true,
}

// clauseOnlyIn: words that start a clause (or a table modifier) only in these
// dialects and are plain names in the others, where `FROM settings` reads a
// table and `FROM orders settings, secrets` reads two.
var clauseOnlyIn = map[string][]string{
	"PREWHERE": {"clickhouse"}, "SETTINGS": {"clickhouse"}, "FORMAT": {"clickhouse"}, "QUALIFY": {"clickhouse"},
	"FINAL": {"clickhouse"}, "SAMPLE": {"clickhouse"}, "INDEXED": {"sqlite"}, "PARTITION": {"mysql"}, "PROCEDURE": {"mysql"},
	"TABLESAMPLE": {"postgres", "generic"}, "OFFSET": {"postgres", "sqlite", "clickhouse", "generic"},
	"START": {}, "CONNECT": {}, "MINUS": {},
	"ONLY": {}, "LATERAL": {}, // only in front of a table, which parseFactor reads
}

// stops reports whether the word at i ends a FROM clause's table, alias or
// join condition. Most stop words can also be names, so its neighbours
// decide: reading a clause as a name only checks more tables, the reverse
// would miss some.
func (a *sqlAnalysis) stops(i int) bool {
	if i < 0 || i >= len(a.toks) || a.toks[i].kind != tokWord || !fromStopWords[a.toks[i].val] {
		return false
	}
	word := a.toks[i].val
	in, some := clauseOnlyIn[word]
	if some && !slices.Contains(in, a.dialect.name) {
		return false
	}
	if a.isSym(i+1, ",") {
		return false
	}
	if word == "WINDOW" { // WINDOW w AS (...)
		return a.isName(i+1) && a.isWord(i+2, "AS")
	}
	if !some {
		return true
	}
	if i+1 >= len(a.toks) || a.isWord(i-1, "AND", "OR", "NOT", "BETWEEN", "LIKE", "IN", "IS") ||
		a.isWord(i+1, "AND", "OR", "NOT", "BETWEEN", "LIKE", "IN", "IS", "AS", "USE", "IGNORE", "FORCE") {
		return false
	}
	if a.toks[i+1].kind == tokSymbol && a.toks[i+1].val != "(" {
		return false // a column in an expression, or the end of the clause
	}
	if a.toks[i-1].kind == tokSymbol && strings.Contains("=<>!+-*/%|", a.toks[i-1].val) {
		return false
	}
	next := a.toks[i+1]
	return next.kind != tokWord || !fromStopWords[next.val] && !joinWords[next.val]
}

// safeTableFunctions only generate rows from their arguments and never read other tables.
var safeTableFunctions = map[string]bool{
	"GENERATE_SERIES": true, "GENERATE_SUBSCRIPTS": true, "UNNEST": true, "NUMBERS": true,
	"NUMBERS_MT": true, "ZEROS": true, "ZEROS_MT": true, "JSON_EACH": true, "JSON_TREE": true,
	"JSONB_EACH": true, "JSON_EACH_TEXT": true, "JSONB_EACH_TEXT": true, "JSON_TO_RECORDSET": true,
	"JSONB_TO_RECORDSET": true, "JSON_TO_RECORD": true, "JSONB_TO_RECORD": true,
	"JSON_ARRAY_ELEMENTS": true, "JSON_ARRAY_ELEMENTS_TEXT": true, "JSONB_ARRAY_ELEMENTS": true,
	"JSONB_ARRAY_ELEMENTS_TEXT": true, "JSON_TABLE": true, "REGEXP_MATCHES": true,
	"REGEXP_SPLIT_TO_TABLE": true, "STRING_TO_TABLE": true, "VALUES": true, "GENERATERANDOM": true,
	"VIEW": true, "NULL": true,
}

func (a *sqlAnalysis) collect() {
	for i := range a.toks {
		switch {
		case a.isWord(i, "FROM"):
			if a.isTableFrom(i) {
				a.parseFromList(i+1, a.groupEnd(i))
			}
		case a.isWord(i, "IN") && a.firstKW == "SHOW" && a.parent[i] < 0:
			a.parseFromList(i+1, a.groupEnd(i))
		case a.isWord(i, "JOIN", "STRAIGHT_JOIN") && !a.visitedJoin[i]:
			a.note("JOIN outside a recognised FROM clause")
			a.parseFactor(i+1, a.groupEnd(i))
		case a.isWord(i, "TABLE"):
			// PostgreSQL/MySQL "TABLE name" query form, ClickHouse "DESCRIBE TABLE name".
			if a.isName(i+1) && !a.isWord(i+1, "STATUS") && !a.stops(i+1) && !a.isSym(i-1, ".") {
				parts, _ := a.qualifiedName(i + 1)
				a.addRef(parts, i+1)
			}
		}
		if a.isName(i) && a.isSym(i+1, "(") {
			upper := strings.ToUpper(identName(a.toks[i]))
			if policySensitiveFunction(upper) {
				a.note("function %s() reads tables by name", upper)
			}
		}
	}
	switch a.firstKW {
	case "DESCRIBE", "DESC", "EXPLAIN":
		hasQuery := false
		for k := 1; k < len(a.toks); k++ {
			if a.isQueryStart(k) {
				hasQuery = true
				break
			}
		}
		if !hasQuery {
			k := 1
			for a.isWord(k, "TABLE", "FORMATTED", "EXTENDED") {
				k++
			}
			if a.isName(k) && !a.stops(k) {
				parts, _ := a.qualifiedName(k)
				a.addRef(parts, k)
			} else if k < len(a.toks) {
				a.note("unrecognised %s target", a.firstKW)
			}
		}
	case "PRAGMA":
		// PRAGMA [schema.]table_info(name) inspects the named table.
		for k := 1; k < len(a.toks); k++ {
			if a.isSym(k, "(") {
				if (a.isName(k+1) || (k+1 < len(a.toks) && a.toks[k+1].kind == tokString)) && a.isSym(k+2, ")") {
					tk := a.toks[k+1]
					name := identName(tk)
					if tk.kind == tokString {
						name = strings.ReplaceAll(strings.Trim(tk.raw, "'"), "''", "'")
					}
					a.addRef([]string{name}, k+1)
				} else {
					a.note("unrecognised PRAGMA argument")
				}
				break
			}
		}
	}
}

func (a *sqlAnalysis) addRef(parts []string, pos int) {
	name := strings.Join(parts, ".")
	if a.dialect.dual && len(parts) == 1 && strings.EqualFold(name, "DUAL") {
		return
	}
	a.refs = append(a.refs, tableRef{name: name, pos: pos})
}

// tableNames returns de-duplicated physical table names (CTE references excluded).
func (a *sqlAnalysis) tableNames() []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range a.refs {
		if !strings.Contains(r.name, ".") && a.isCTERef(r.name, r.pos) {
			continue
		}
		key := strings.ToLower(r.name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r.name)
	}
	return out
}

// isJoinWord: ARRAY JOIN (over a column, not a table) is ClickHouse's.
func (a *sqlAnalysis) isJoinWord(i int) bool {
	return a.toks[i].kind == tokWord && joinWords[a.toks[i].val] && (a.toks[i].val != "ARRAY" || a.dialect.name == "clickhouse")
}

// joinPrefix recognises [NATURAL|LEFT|...|ARRAY ...] JOIN starting at i.
func (a *sqlAnalysis) joinPrefix(i int) (ok bool, next int, arrayJoin bool) {
	j := i
	for j < len(a.toks) && a.isJoinWord(j) && !a.isSym(j+1, "(") {
		if a.toks[j].val == "ARRAY" {
			arrayJoin = true
		}
		j++
	}
	if a.isWord(j, "JOIN", "STRAIGHT_JOIN") {
		a.visitedJoin[j] = true
		return true, j + 1, arrayJoin
	}
	return false, i, false
}

// skipExpr advances over an ON / ARRAY JOIN expression until the next join,
// comma (unless commas belong to the expression), clause keyword or group end.
func (a *sqlAnalysis) skipExpr(i, end int, commas bool) int {
	for i < end {
		if a.isOpen(i) {
			i = a.match[i] + 1
			continue
		}
		tk := a.toks[i]
		if tk.kind == tokSymbol && (tk.val == ";" || (tk.val == "," && !commas)) {
			return i
		}
		if tk.kind == tokWord && !a.isSym(i+1, "(") && !a.isSym(i-1, ".") {
			if ok, _, _ := a.joinPrefix(i); ok {
				return i
			}
			if a.stops(i) && tk.val != "NOT" && tk.val != "IN" && tk.val != "LIKE" && tk.val != "AS" && tk.val != "ON" {
				return i
			}
		}
		i++
	}
	return i
}

// parseFromList walks a FROM clause: table factors separated by commas and joins.
// It returns the index where the clause ends, or -1 if it gave up (noted as unsure).
func (a *sqlAnalysis) parseFromList(i, end int) int {
	for {
		i = a.parseFactor(i, end)
		if i < 0 {
			return -1
		}
		for {
			if i >= end {
				return i
			}
			tk := a.toks[i]
			if tk.kind == tokSymbol && tk.val == "," {
				i++
				break // next factor
			}
			if ok, next, arrayJoin := a.joinPrefix(i); ok {
				if arrayJoin {
					i = a.skipExpr(next, end, true)
					continue
				}
				i = a.parseFactor(next, end)
				if i < 0 {
					return -1
				}
				continue
			}
			if a.isWord(i, "ON") {
				i = a.skipExpr(i+1, end, false)
				continue
			}
			if a.isWord(i, "USING") {
				if a.isSym(i+1, "(") {
					i = a.match[i+1] + 1
					continue
				}
				a.note("unrecognised USING clause")
				return -1
			}
			if tk.kind == tokSymbol && tk.val == ";" {
				return i
			}
			if a.stops(i) {
				return i
			}
			a.note("unexpected %q after table reference", tk.raw)
			return -1
		}
	}
}

func (a *sqlAnalysis) parseFactor(i, end int) int {
	for a.isWord(i, "LATERAL", "ONLY") {
		i++
	}
	if i >= end {
		a.note("missing table name")
		return -1
	}
	tk := a.toks[i]
	switch {
	case a.isSym(i, "("):
		closeIdx := a.match[i]
		k := i + 1
		for a.isSym(k, "(") {
			k++
		}
		if !a.isQueryStart(k) {
			// Parenthesised join tree: (a JOIN b ON ...)
			if r := a.parseFromList(i+1, closeIdx); r < 0 {
				return -1
			} else if r != closeIdx {
				a.note("unexpected tokens in parenthesised FROM item")
				return -1
			}
		}
		i = closeIdx + 1
	case a.isName(i):
		parts, next := a.qualifiedName(i)
		if a.isSym(next, "(") {
			fn := strings.ToUpper(parts[len(parts)-1])
			if !safeTableFunctions[fn] {
				a.note("table function %s()", fn)
			}
			i = a.match[next] + 1
		} else {
			if a.stops(i) {
				a.note("missing table name before %q", tk.raw)
				return -1
			}
			a.addRef(parts, i)
			i = next
		}
	default:
		a.note("unsupported table reference %q", tk.raw)
		return -1
	}
	return a.parseFactorTail(i, end)
}

// parseFactorTail consumes alias, column alias list and engine-specific table modifiers.
func (a *sqlAnalysis) parseFactorTail(i, end int) int {
	aliasSeen := false
	skipParens := func(k int) int {
		if a.isSym(k, "(") {
			return a.match[k] + 1
		}
		return k
	}
	for i < end {
		tk := a.toks[i]
		if tk.kind == tokSymbol {
			if tk.val == "*" { // PostgreSQL inheritance: FROM parent*
				i++
				continue
			}
			return i
		}
		if tk.kind == tokWord {
			switch tk.val {
			case "AS":
				if a.isName(i+1) || (i+1 < end && a.toks[i+1].kind == tokString) {
					aliasSeen = true
					i += 2
					if a.isSym(i, "(") {
						i = a.match[i] + 1
					}
					continue
				}
				a.note("dangling AS in FROM clause")
				return -1
			case "FINAL":
				i++
				continue
			case "SAMPLE":
				i++
				for i < end && (a.toks[i].kind == tokNumber || a.isSym(i, "/") || a.isSym(i, ".") || a.isWord(i, "OFFSET")) {
					i++
				}
				continue
			case "TABLESAMPLE":
				if !a.isName(i+1) || !a.isSym(i+2, "(") {
					break // an alias
				}
				i = skipParens(i + 2)
				if a.isWord(i, "REPEATABLE") {
					i = skipParens(i + 1)
				}
				continue
			case "USE", "IGNORE", "FORCE":
				if a.isWord(i+1, "INDEX", "KEY") {
					i += 2
					if a.isWord(i, "FOR") {
						i++
						for a.isWord(i, "JOIN", "ORDER", "GROUP", "BY") {
							i++
						}
					}
					i = skipParens(i)
					continue
				}
			case "PARTITION":
				if a.isSym(i+1, "(") {
					i = skipParens(i + 1)
					continue
				}
			case "INDEXED":
				if a.isWord(i+1, "BY") && a.isName(i+2) {
					i += 3
					continue
				}
			case "NOT":
				if a.isWord(i+1, "INDEXED") {
					i += 2
					continue
				}
			case "WITH":
				if a.isWord(i+1, "ORDINALITY") {
					i += 2
					continue
				}
			}
			if a.stops(i) || a.isJoinWord(i) {
				return i
			}
		} else if tk.kind != tokIdent {
			return i
		}
		if aliasSeen {
			return i
		}
		aliasSeen = true
		i++
		if a.isSym(i, "(") {
			i = a.match[i] + 1
		}
	}
	return i
}
