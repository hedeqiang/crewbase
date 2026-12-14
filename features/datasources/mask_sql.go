package datasources

import (
	"strings"
)

// projItem is one expression in a SELECT list.
type projItem struct {
	start, end int // token range [start, end)
	star       bool
	aliases    []string // explicit alias, or the trailing name when it is likely an implicit alias
	bareCol    string   // set when the expression is a single (qualified) column reference
	exemptAgg  bool     // COUNT(...)-style cardinality aggregate: never reveals source values
}

// selectCore is one SELECT ... projection list.
type selectCore struct {
	sel   int
	owner int // bracket that owns this query (-1: the statement itself); set-op parens are transparent
	items []projItem
}

var projStopWords = map[string]bool{
	"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true, "UNION": true,
	"INTERSECT": true, "EXCEPT": true, "MINUS": true, "WINDOW": true, "INTO": true, "FOR": true,
	"SETTINGS": true, "FORMAT": true, "QUALIFY": true, "OFFSET": true, "FETCH": true, "PREWHERE": true,
}

var selectModifiers = map[string]bool{
	"DISTINCT": true, "ALL": true, "DISTINCTROW": true, "HIGH_PRIORITY": true, "STRAIGHT_JOIN": true,
	"SQL_SMALL_RESULT": true, "SQL_BIG_RESULT": true, "SQL_BUFFER_RESULT": true, "SQL_NO_CACHE": true,
	"SQL_CACHE": true, "SQL_CALC_FOUND_ROWS": true,
}

// sqlNonColumnWords are pure syntax keywords never treated as column references.
var sqlNonColumnWords = map[string]bool{
	"AS": true, "CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true, "AND": true,
	"OR": true, "NOT": true, "NULL": true, "TRUE": true, "FALSE": true, "IS": true, "IN": true,
	"LIKE": true, "ILIKE": true, "BETWEEN": true, "DISTINCT": true, "EXISTS": true, "OVER": true,
	"PARTITION": true, "BY": true, "ORDER": true, "ASC": true, "DESC": true, "FILTER": true,
	"WHERE": true, "SELECT": true, "FROM": true, "ON": true, "USING": true, "JOIN": true,
	"UNION": true, "ALL": true, "ANY": true, "INTERVAL": true,
}

// nonAliasWords can end an expression, so a trailing one is not an implicit alias.
var nonAliasWords = map[string]bool{
	"END": true, "NULL": true, "TRUE": true, "FALSE": true, "ASC": true, "DESC": true,
	"DAY": true, "HOUR": true, "MINUTE": true, "SECOND": true, "MONTH": true, "YEAR": true,
	"WEEK": true, "QUARTER": true, "MICROSECOND": true, "MILLISECOND": true, "UNKNOWN": true,
}

// countFuncs return cardinalities only, so their output never needs masking.
var countFuncs = map[string]bool{
	"COUNT": true, "COUNTIF": true, "COUNTDISTINCT": true, "APPROX_COUNT_DISTINCT": true,
	"UNIQ": true, "UNIQEXACT": true, "UNIQCOMBINED": true, "UNIQCOMBINED64": true,
	"UNIQHLL12": true, "UNIQTHETA": true,
}

// transparentParen reports parentheses that merely wrap a set-operation operand,
// e.g. "(SELECT a) UNION (SELECT b)", so their SELECTs belong to the enclosing query.
func (a *sqlAnalysis) transparentParen(g int) bool {
	if !a.isSym(g, "(") {
		return false
	}
	if g == 0 || a.isSym(g-1, "(") {
		return true
	}
	if a.isWord(g-1, "UNION", "INTERSECT", "EXCEPT", "MINUS") {
		return true
	}
	return a.isWord(g-1, "ALL", "DISTINCT") && a.isWord(g-2, "UNION", "INTERSECT", "EXCEPT", "MINUS")
}

func (a *sqlAnalysis) ownerOf(i int) int {
	g := a.parent[i]
	for g >= 0 && a.transparentParen(g) {
		g = a.parent[g]
	}
	return g
}

func (a *sqlAnalysis) selectCores() []selectCore {
	var cores []selectCore
	for i := range a.toks {
		if !a.isWord(i, "SELECT") {
			continue
		}
		c := selectCore{sel: i, owner: a.ownerOf(i)}
		end := a.groupEnd(i)
		j := i + 1
		for j < end {
			if a.isWord(j, "DISTINCT") && a.isWord(j+1, "ON") && a.isSym(j+2, "(") {
				j = a.match[j+2] + 1
				continue
			}
			if j < end && a.toks[j].kind == tokWord && selectModifiers[a.toks[j].val] {
				j++
				continue
			}
			if a.isWord(j, "TOP") && j+1 < end && a.toks[j+1].kind == tokNumber {
				j += 2
				continue
			}
			break
		}
		start := j
		for j < end {
			if a.isOpen(j) {
				j = a.match[j] + 1
				continue
			}
			tk := a.toks[j]
			if tk.kind == tokSymbol && tk.val == "," {
				c.items = append(c.items, a.projItem(start, j))
				start = j + 1
				j++
				continue
			}
			if tk.kind == tokSymbol && tk.val == ";" {
				break
			}
			if tk.kind == tokWord && !a.isSym(j-1, ".") {
				if tk.val == "FROM" && !(a.isWord(j-1, "DISTINCT") && a.isWord(j-2, "IS", "NOT")) {
					break
				}
				// FORMAT(...) is a function; FORMAT JSON ends a ClickHouse query.
				if projStopWords[tk.val] && !(tk.val == "FORMAT" && a.isSym(j+1, "(")) {
					break
				}
			}
			j++
		}
		if start < j {
			c.items = append(c.items, a.projItem(start, j))
		}
		cores = append(cores, c)
	}
	return cores
}

func aliasText(tk sqlToken) string {
	if tk.kind == tokString {
		return strings.ReplaceAll(strings.Trim(tk.raw, "'"), "''", "'")
	}
	return identName(tk)
}

// chainEnd returns the index after name(.name)* starting at s, and the last name part.
func (a *sqlAnalysis) chainEnd(s int) (int, string) {
	if !a.isName(s) {
		return s, ""
	}
	last := identName(a.toks[s])
	k := s + 1
	for a.isSym(k, ".") && a.isName(k+1) {
		last = identName(a.toks[k+1])
		k += 2
	}
	return k, last
}

func (a *sqlAnalysis) projItem(s, e int) projItem {
	it := projItem{start: s, end: e}
	n := e - s
	if n == 1 && a.isSym(s, "*") {
		it.star = true
		return it
	}
	if n >= 3 && a.isSym(e-1, "*") && a.isSym(e-2, ".") {
		if k, _ := a.chainEnd(s); k == e-2 {
			it.star = true
			return it
		}
	}
	exprEnd := e
	switch {
	case n >= 3 && a.isWord(e-2, "AS") && (a.isName(e-1) || a.toks[e-1].kind == tokString):
		it.aliases = []string{aliasText(a.toks[e-1])}
		exprEnd = e - 2
	case n >= 2 && a.isName(e-1) && !a.isSym(e-2, ".") && !a.isSym(e-2, ":") &&
		!(a.toks[e-1].kind == tokWord && (nonAliasWords[a.toks[e-1].val] || sqlNonColumnWords[a.toks[e-1].val])):
		it.aliases = []string{identName(a.toks[e-1])}
		exprEnd = e - 1
	}
	if k, last := a.chainEnd(s); k == exprEnd && last != "" && !a.isSym(k, "(") {
		it.bareCol = last
	}
	it.exemptAgg = a.isCountExpr(s, exprEnd)
	return it
}

// isCountExpr matches COUNT(...) [FILTER (...)] [OVER (...)|OVER w] spanning [s, e).
func (a *sqlAnalysis) isCountExpr(s, e int) bool {
	if !a.isName(s) || !a.isSym(s+1, "(") || !countFuncs[strings.ToUpper(identName(a.toks[s]))] {
		return false
	}
	k := a.match[s+1] + 1
	for k < e {
		switch {
		case a.isWord(k, "FILTER") && a.isSym(k+1, "("):
			k = a.match[k+1] + 1
		case a.isWord(k, "OVER") && a.isSym(k+1, "("):
			k = a.match[k+1] + 1
		case a.isWord(k, "OVER") && a.isName(k+1):
			k += 2
		default:
			return false
		}
	}
	return k == e
}

func maskRank(m MaskMode) int {
	switch m {
	case MaskPartial:
		return 1
	case MaskHash:
		return 2
	case MaskRedact:
		return 3
	default:
		return 0
	}
}

func maxMode(a, b MaskMode) MaskMode {
	if maskRank(b) > maskRank(a) {
		return b
	}
	if a == "" {
		return MaskNone
	}
	return a
}

func maskingEnabled(cfg DataSourceConfig) bool {
	if cfg.AutoMaskPII {
		return true
	}
	for _, m := range cfg.MaskRules {
		if m != MaskNone && m != "" {
			return true
		}
	}
	return false
}

// sqlMasker resolves SQL output columns back to the source columns they read.
type sqlMasker struct {
	a        *sqlAnalysis
	cfg      DataSourceConfig
	tables   []string
	cores    []selectCore
	taint    map[string]MaskMode // lower-case derived names (aliases, CTE / subquery columns) carrying masked data
	anon     MaskMode            // masked expressions without a predictable output name inside subqueries/CTEs
	visiting map[int]bool
}

func newSQLMasker(cfg DataSourceConfig, tables []string, a *sqlAnalysis) *sqlMasker {
	return &sqlMasker{a: a, cfg: cfg, tables: tables, cores: a.selectCores(), taint: map[string]MaskMode{}, visiting: map[int]bool{}}
}

func (m *sqlMasker) setTaint(name string, mode MaskMode) bool {
	k := strings.ToLower(name)
	if maskRank(mode) > maskRank(m.taint[k]) {
		m.taint[k] = mode
		return true
	}
	return false
}

// qualifierTable only narrows the candidate set when the qualifier
// unambiguously refers to a physical table. Different SELECT scopes (e.g.
// UNION branches) may reuse an alias for unrelated tables.
func (m *sqlMasker) qualifierTable(q string) (string, bool) {
	for _, d := range m.a.derived {
		if strings.EqualFold(d.alias, q) {
			return "", false
		}
	}
	var table string
	for _, r := range m.a.refs {
		short := r.name
		if dot := strings.LastIndex(short, "."); dot >= 0 {
			short = short[dot+1:]
		}
		if !strings.EqualFold(r.alias, q) && !strings.EqualFold(r.name, q) && !strings.EqualFold(short, q) {
			continue
		}
		if !strings.Contains(r.name, ".") && m.a.isCTERef(r.name, r.pos) {
			return "", false
		}
		if table != "" && !strings.EqualFold(table, r.name) {
			return "", false
		}
		table = r.name
	}
	return table, table != ""
}

func (m *sqlMasker) columnMode(qual, col string) MaskMode {
	mode := maxMode(MaskNone, m.taint[strings.ToLower(col)])
	cands := m.tables
	if qual != "" {
		if t, ok := m.qualifierTable(qual); ok {
			cands = []string{t}
		}
	}
	return maxMode(mode, nameMaskMode(m.cfg, cands, col))
}

// tableRowMode is the mode for a whole-row reference (u, to_json(u), u.* inside a function).
func (m *sqlMasker) tableRowMode(table string) MaskMode {
	if m.cfg.AutoMaskPII {
		return MaskRedact // column set unknown here: any column may be PII
	}
	tl := strings.ToLower(table)
	short := tl
	if dot := strings.LastIndex(tl, "."); dot >= 0 {
		short = tl[dot+1:]
	}
	mode := MaskNone
	for k, v := range m.cfg.MaskRules {
		if !strings.Contains(k, ".") || strings.HasPrefix(k, tl+".") || strings.HasPrefix(k, short+".") {
			mode = maxMode(mode, v)
		}
	}
	return mode
}

// groupMaxMode is the strictest mode of any column produced by the subquery in parens at open.
func (m *sqlMasker) groupMaxMode(open int) MaskMode {
	if m.visiting[open] || open < 0 {
		return MaskNone
	}
	m.visiting[open] = true
	defer delete(m.visiting, open)
	mode := MaskNone
	for _, c := range m.cores {
		if c.owner != open {
			continue
		}
		for _, it := range c.items {
			if it.exemptAgg {
				continue
			}
			if it.star {
				for _, r := range m.a.refs {
					if r.pos > open && r.pos < m.a.match[open] {
						if cte, ok := m.cteFor(r); ok {
							mode = maxMode(mode, m.groupMaxMode(cte.open))
						} else {
							mode = maxMode(mode, m.tableRowMode(r.name))
						}
					}
				}
				for _, d := range m.a.derived {
					if d.open > open && d.open < m.a.match[open] {
						mode = maxMode(mode, m.groupMaxMode(d.open))
					}
				}
				continue
			}
			mode = maxMode(mode, m.itemMode(it))
		}
	}
	return mode
}

func (m *sqlMasker) cteFor(r tableRef) (cteDef, bool) {
	if strings.Contains(r.name, ".") {
		return cteDef{}, false
	}
	for _, c := range m.a.ctes {
		if strings.EqualFold(c.name, r.name) && r.pos >= c.scopeStart && r.pos < c.scopeEnd {
			return c, true
		}
	}
	return cteDef{}, false
}

// wholeRowMode resolves a name that refers to a FROM item as a whole row (PostgreSQL
// "SELECT u FROM users u", to_jsonb(u), u.*). With aliasOnly, plain table names do not
// match: a bare "status" in "SELECT status FROM status" is normally a column.
func (m *sqlMasker) wholeRowMode(name string, aliasOnly bool) (MaskMode, bool) {
	for _, d := range m.a.derived {
		if d.alias != "" && strings.EqualFold(d.alias, name) {
			return m.groupMaxMode(d.open), true
		}
	}
	for _, r := range m.a.refs {
		short := r.name
		if dot := strings.LastIndex(short, "."); dot >= 0 {
			short = short[dot+1:]
		}
		byName := !aliasOnly && r.alias == "" && (strings.EqualFold(r.name, name) || strings.EqualFold(short, name))
		if strings.EqualFold(r.alias, name) || byName {
			if c, ok := m.cteFor(r); ok {
				return m.groupMaxMode(c.open), true
			}
			return m.tableRowMode(r.name), true
		}
	}
	if !aliasOnly {
		for _, c := range m.a.ctes {
			if strings.EqualFold(c.name, name) {
				return m.groupMaxMode(c.open), true
			}
		}
	}
	return MaskNone, false
}

// insideCall reports whether token k is directly an argument of a function call.
func (a *sqlAnalysis) insideCall(k int) bool {
	p := a.parent[k]
	return p > 0 && a.isSym(p, "(") && a.isName(p-1)
}

// rangeMode is the strictest mode of every column read by tokens [start, end),
// including columns inside function calls, CASE expressions and scalar subqueries.
func (m *sqlMasker) rangeMode(start, end int) MaskMode {
	a := m.a
	mode := MaskNone
	for k := start; k < end; k++ {
		tk := a.toks[k]
		if !a.isName(k) || a.isSym(k-1, ".") || a.isSym(k-1, ":") || a.isSym(k+1, "(") || a.fromTok[k] {
			continue // part of a chain, a type, a function name, or a FROM-clause table name / alias
		}
		if tk.kind == tokWord && sqlNonColumnWords[tk.val] {
			continue
		}
		parts := []string{identName(tk)}
		j := k
		star := false
		for a.isSym(j+1, ".") {
			if a.isName(j + 2) {
				parts = append(parts, identName(a.toks[j+2]))
				j += 2
				continue
			}
			if a.isSym(j+2, "*") {
				star = true
				j += 2
			}
			break
		}
		if a.isSym(j+1, "(") { // schema-qualified function call
			k = j
			continue
		}
		if star {
			if wr, ok := m.wholeRowMode(parts[len(parts)-1], false); ok {
				mode = maxMode(mode, wr)
			}
			k = j
			continue
		}
		col := parts[len(parts)-1]
		qual := ""
		if len(parts) > 1 {
			qual = parts[len(parts)-2]
		}
		mode = maxMode(mode, m.columnMode(qual, col))
		if len(parts) == 1 {
			if wr, ok := m.wholeRowMode(col, !a.insideCall(k)); ok {
				mode = maxMode(mode, wr)
			}
		}
		k = j
	}
	return mode
}

func (m *sqlMasker) itemMode(it projItem) MaskMode {
	if it.exemptAgg {
		return MaskNone
	}
	return m.rangeMode(it.start, it.end)
}

// propagate taints derived output names (aliases, CTE / derived-table column lists)
// whose expressions read masked columns, until a fixpoint is reached.
func (m *sqlMasker) propagate() {
	for iter := 0; iter < 32; iter++ {
		changed := false
		for _, c := range m.cores {
			for _, it := range c.items {
				if it.star || it.exemptAgg {
					continue
				}
				mode := m.itemMode(it)
				if mode == MaskNone {
					continue
				}
				names := it.aliases
				if len(names) == 0 && it.bareCol != "" {
					names = []string{it.bareCol}
				}
				if len(names) == 0 {
					if c.owner != -1 && maskRank(mode) > maskRank(m.anon) {
						m.anon = mode
						changed = true
					}
					continue
				}
				for _, n := range names {
					if m.setTaint(n, mode) {
						changed = true
					}
				}
			}
		}
		for _, c := range m.a.ctes {
			if len(c.cols) > 0 && m.taintColumnList(c.open, c.cols) {
				changed = true
			}
		}
		for _, d := range m.a.derived {
			if len(d.cols) > 0 && m.taintColumnList(d.open, d.cols) {
				changed = true
			}
		}
		if !changed {
			return
		}
	}
}

// taintColumnList maps a positional column alias list onto the subquery's projection.
func (m *sqlMasker) taintColumnList(open int, cols []string) bool {
	changed := false
	for _, c := range m.cores {
		if c.owner != open {
			continue
		}
		hasStar := false
		for _, it := range c.items {
			if it.star {
				hasStar = true
			}
		}
		if hasStar {
			if mode := m.groupMaxMode(open); mode != MaskNone {
				for _, name := range cols {
					if m.setTaint(name, mode) {
						changed = true
					}
				}
			}
			continue
		}
		for idx, it := range c.items {
			if idx >= len(cols) {
				break
			}
			if mode := m.itemMode(it); mode != MaskNone && m.setTaint(cols[idx], mode) {
				changed = true
			}
		}
	}
	return changed
}

func (m *sqlMasker) nameMode(name string) MaskMode {
	mode := maxMode(MaskNone, m.taint[strings.ToLower(strings.TrimSpace(name))])
	if isAggregateColumnName(name) {
		return mode
	}
	return maxMode(mode, nameMaskMode(m.cfg, m.tables, name))
}

func (m *sqlMasker) queryMaxMode() MaskMode {
	mode := m.anon
	for _, c := range m.cores {
		for _, it := range c.items {
			if !it.star {
				mode = maxMode(mode, m.itemMode(it))
			}
		}
	}
	return mode
}

// outputModes decides the masking mode of every result column.
func (m *sqlMasker) outputModes(cols []ColumnMeta, firstKW string) ([]MaskMode, []bool) {
	n := len(cols)
	modes := make([]MaskMode, n)
	exempt := make([]bool, n)
	var top []selectCore
	if firstKW == "SELECT" || firstKW == "WITH" {
		for _, c := range m.cores {
			if c.owner == -1 {
				top = append(top, c)
			}
		}
	}
	if len(top) == 0 {
		for i, c := range cols {
			exempt[i] = isAggregateColumnName(c.Name)
			modes[i] = m.nameMode(c.Name)
		}
		return modes, exempt
	}

	itemModes := make([]MaskMode, n)
	mapped := make([]int, n)
	allExempt := make([]bool, n)
	qualified := make([]bool, n)
	for i := range allExempt {
		allExempt[i] = true
		qualified[i] = true
	}
	unmappable := false
	for _, core := range top {
		firstStar, lastStar := -1, -1
		for idx, it := range core.items {
			if it.star {
				if firstStar < 0 {
					firstStar = idx
				}
				lastStar = idx
			}
		}
		if len(core.items) == 0 || (firstStar < 0 && len(core.items) != n) || (firstStar >= 0 && len(core.items)-1 > n) {
			unmappable = true
			continue
		}
		for idx, it := range core.items {
			if it.star {
				continue
			}
			c := idx
			if firstStar >= 0 {
				switch {
				case idx < firstStar:
				case idx > lastStar:
					c = n - (len(core.items) - idx)
				default:
					continue // between two stars: position unknown
				}
			}
			if c < 0 || c >= n {
				unmappable = true
				continue
			}
			mapped[c]++
			qualified[c] = qualified[c] && it.bareCol != "" && m.a.isSym(it.start+1, ".") && strings.EqualFold(it.bareCol, cols[c].Name)
			if it.exemptAgg {
				continue
			}
			allExempt[c] = false
			itemModes[c] = maxMode(itemModes[c], m.itemMode(it))
		}
	}
	var queryMax MaskMode = MaskNone
	if unmappable {
		queryMax = m.queryMaxMode()
	}
	for c := range cols {
		fullyMapped := mapped[c] == len(top)
		ex := allExempt[c] && fullyMapped && !unmappable
		mode := maxMode(MaskNone, itemModes[c])
		// A direct projection (a.token) has already been resolved against
		// its source. Looking up "token" across unrelated joined tables
		// would lose the qualifier. Still check aliases and star outputs.
		if !ex && (!fullyMapped || !qualified[c] || unmappable) {
			mode = maxMode(mode, m.nameMode(cols[c].Name))
		}
		if !fullyMapped {
			mode = maxMode(mode, m.anon)
		}
		if unmappable {
			mode = maxMode(mode, queryMax)
		}
		modes[c] = mode
		exempt[c] = ex
	}
	return modes, exempt
}

// ApplySQLRowMasking masks a SQL result by resolving every output column back to the
// source columns its projection reads: aliases (phone AS p), expressions and function
// calls (CONCAT(phone, ”)), CTE / derived-table columns, UNION branches and whole-row
// references. SELECT * columns fall back to name-based detection. COUNT-style
// aggregates are never masked. With AutoMaskPII, values that look like e-mail
// addresses, mobile numbers or ID-card numbers are masked in otherwise unmasked columns.
func ApplySQLRowMasking(cfg DataSourceConfig, check SQLCheckResult, res *QueryResult) {
	if res == nil || len(res.Columns) == 0 || !maskingEnabled(cfg) {
		return
	}
	if check.analysis == nil {
		ApplyRowMasking(cfg, check.Tables, res)
		return
	}
	m := newSQLMasker(cfg, check.Tables, check.analysis)
	m.propagate()
	modes, exempt := m.outputModes(res.Columns, check.FirstKW)
	applyColumnModes(cfg, res, modes, exempt)
}
