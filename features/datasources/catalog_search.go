package datasources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
)

const (
	catalogFanout   = 8
	catalogParallel = 3
	catalogMatches  = 8
	catalogFewNames = 3   // fewer indices or Logstores matched by name: list the others
	catalogOthers   = 100 // unmatched names listed when few matched
)

type schemaRequest struct {
	CatalogRequest
	AllScopes bool     `json:"all_scopes"`
	Targets   []string `json:"targets"`
}

func scopeProps() map[string]any {
	return map[string]any{
		"datasource": tools.Prop("string", "Authorized source ID or name from ds_list."),
		"database":   tools.Prop("string", "SQL database. Defaults to the connection database."),
		"schema":     tools.Prop("string", "Optional PostgreSQL schema. Use schema-qualified table names when querying."),
		"project":    tools.Prop("string", "SLS Project. Defaults to the configured Project."),
		"refresh":    tools.Prop("boolean", "Refresh metadata if stale."),
	}
}

func (s *Service) searchTool() *tools.Tool {
	props := scopeProps()
	props["query"] = tools.Prop("string", "Business question or name keywords. Include local terms and likely English synonyms. Leave empty for first matching tables.")
	props["all_scopes"] = tools.Prop("boolean", "Search a bounded page of authorized databases or Projects. Use when the correct database or Project is unknown.")
	props["offset"] = tools.Prop("integer", "For all_scopes pass the previous nextOffset to continue.")
	return &tools.Tool{Name: "ds_search_schema", Category: tools.CategoryRead, Params: tools.Schema(props, "datasource"),
		Description: "Find tables, columns, indices and Logstores by business intent, with their database or Project. Inspect before querying. Partial pages are not proof of absence.",
		Execute:     s.schemaHandler(false)}
}

func (s *Service) describeTool() *tools.Tool {
	props := scopeProps()
	props["targets"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 6, "description": "One to six exact table, index or Logstore names in the chosen scope."}
	return &tools.Tool{Name: "ds_describe", Category: tools.CategoryRead, Params: tools.Schema(props, "datasource", "targets"),
		Description: "Inspect exact authorized target columns, types and comments. Use the same database or Project as the search hit.",
		Execute:     s.schemaHandler(true)}
}

func (s *Service) schemaHandler(describe bool) func(context.Context, tools.Call) (tools.Result, error) {
	return func(ctx context.Context, call tools.Call) (tools.Result, error) {
		var q schemaRequest
		if call.Agent == "" || call.Decode(&q) != nil || q.Offset < 0 {
			return tools.Errorf("invalid schema request"), nil
		}
		r, err := s.catalogFor(call.Agent, q.Datasource)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		ctx, cancel := context.WithTimeout(ctx, minDur(15*time.Second, r.cfg.effectiveTimeout()))
		defer cancel()
		var out any
		if describe {
			out, err = r.describe(ctx, q)
		} else {
			out, err = r.search(ctx, q)
		}
		if !r.current() {
			return tools.Errorf("connection changed, retry discovery"), nil
		}
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		b, err := json.Marshal(out)
		if err != nil {
			return tools.Errorf("could not encode metadata"), nil
		}
		return tools.Text(string(b)), nil
	}
}

func (r catalogReader) objectKey(q CatalogRequest) (catalogKey, error) {
	switch r.cfg.Driver {
	case DriverElasticsearch:
		q.Kind = "indices"
	case DriverAliyunSLS:
		q.Kind = "logstores"
	default:
		q.Kind = "tables"
	}
	return r.scope(q)
}

// Resolve a bounded number of scopes per call. Keep the default first and
// order others deterministically so the model can continue using nextOffset.
func (r catalogReader) scopes(ctx context.Context, q schemaRequest) ([]catalogKey, int, string, error) {
	base, err := r.objectKey(q.CatalogRequest)
	if err != nil {
		return nil, 0, "", err
	}
	if !q.AllScopes || q.Database != "" || q.Project != "" || r.restricted() || base.kind == "indices" || r.cfg.Driver == DriverSQLite {
		return []catalogKey{base}, 0, "", nil
	}
	root, err := r.scope(CatalogRequest{})
	if err != nil {
		return nil, 0, "", err
	}
	d := r.load(ctx, root, q.Refresh)
	keys := []catalogKey{base}
	terms := tokenizeQuery(q.Query)
	var others, system []catalogKey
	for _, name := range d.Names {
		if name == r.cfg.Database {
			continue
		}
		next := q.CatalogRequest
		if base.kind == "logstores" {
			next.Project = name
		} else {
			next.Database = name
		}
		k, err := r.objectKey(next)
		if err != nil {
			continue
		}
		if matchesAnyTerm(terms, name) {
			keys = append(keys, k)
		} else if base.kind == "tables" && slices.Contains([]string{"mysql", "information_schema", "performance_schema", "sys", "system", "postgres"}, strings.ToLower(name)) {
			system = append(system, k)
		} else {
			others = append(others, k)
		}
	}
	keys = append(keys, others...)
	keys = append(keys, system...)
	start := min(q.Offset, len(keys))
	end := min(start+catalogFanout, len(keys))
	next := 0
	if end < len(keys) {
		next = end
	}
	return keys[start:end], next, d.Issue, nil
}

type catalogMatch struct {
	Database string   `json:"database,omitempty"`
	Project  string   `json:"project,omitempty"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Comment  string   `json:"comment,omitempty"`
	Columns  []string `json:"columns,omitempty"`
	score    int
}
type schemaMatches struct {
	Datasource  string          `json:"datasource"`
	Driver      DriverKind      `json:"driver"`
	Matches     []catalogMatch  `json:"matches"`
	Glossary    []GlossaryTerm  `json:"glossary,omitempty"`
	Verified    []VerifiedQuery `json:"verified,omitempty"`
	Scopes      []string        `json:"searched,omitempty"`
	Issues      []string        `json:"issues,omitempty"`
	NextOffset  int             `json:"nextOffset,omitempty"`
	MoreMatches bool            `json:"moreMatches,omitempty"`
	Restricted  bool            `json:"restricted,omitempty"`
	// Others are the remaining names of the searched scopes.
	Others     []catalogNames `json:"otherTargets,omitempty"`
	OthersNote string         `json:"otherTargetsNote,omitempty"`
}

type catalogNames struct {
	Scope string   `json:"scope"`
	Names []string `json:"names"`
	More  int      `json:"more,omitempty"`
}

// others lists what a search did not match, for a query whose words are in
// few names ("出金" and a Logstore called payout-gateway): names are cheap,
// and without them a miss reads as "there is no such log".
func (m *schemaMatches) others(keys []catalogKey, data []catalogData) {
	shown := map[string]bool{}
	for _, x := range m.Matches {
		shown[fallback(x.Project, x.Database)+"\x00"+x.Name] = true
	}
	left := catalogOthers
	for i, d := range data {
		scope := fallback(keys[i].project, keys[i].database)
		o := catalogNames{Scope: fallback(scope, "default")}
		for _, t := range d.tables {
			switch {
			case shown[scope+"\x00"+t.Name]:
			case left > 0:
				o.Names = append(o.Names, t.Name)
				left--
			default:
				o.More++
			}
		}
		if len(o.Names) > 0 || o.More > 0 {
			m.Others = append(m.Others, o)
		}
	}
	if len(m.Others) > 0 {
		m.OthersNote = "Few names matched the query words. These names exist in the searched scopes too; judge them by meaning, and check candidates with ds_describe or a small query before saying that something does not exist."
	}
}

// Prefer the current names. Reuse indexed column hints from the saved
// schema only in its own scope. Do not synchronize or sample sibling scopes.
func (r catalogReader) objects(ctx context.Context, k catalogKey, refresh bool) catalogData {
	d := r.load(ctx, k, refresh)
	if k.kind == "tables" {
		return d
	}
	var byName map[string]TableSchema
	if k.kind == "indices" || k.project == r.cfg.Database {
		_, snap, _ := r.svc.Get(r.cfg.ID)
		if snap != nil {
			byName = make(map[string]TableSchema, len(snap.Tables))
			for _, t := range snap.Tables {
				byName[t.Name] = t
			}
		}
	}
	names := d.Names
	if d.Issue != "" && len(names) == 0 {
		for n := range byName {
			if CheckTableAccess(n, r.cfg.AllowTables, r.cfg.DenyTables) == nil {
				names = append(names, n)
			}
		}
		slices.Sort(names)
	}
	for _, n := range names {
		tbl, ok := byName[n]
		if !ok {
			kind := "index"
			if k.kind == "logstores" {
				kind = "logstore"
			}
			tbl = TableSchema{Name: n, Kind: kind}
		}
		d.tables = append(d.tables, tbl)
	}
	return d
}

func (r catalogReader) search(ctx context.Context, q schemaRequest) (schemaMatches, error) {
	out := schemaMatches{Datasource: r.cfg.ID, Driver: r.cfg.Driver, Matches: []catalogMatch{}, Restricted: r.restricted() && (r.cfg.Driver.usesDatabase() || r.cfg.Driver == DriverAliyunSLS)}
	keys, next, issue, err := r.scopes(ctx, q)
	if err != nil {
		return out, err
	}
	out.NextOffset = next
	if issue != "" {
		out.Issues = append(out.Issues, "scope list: "+issue)
	}
	hints := SearchSchema(r.cfg, nil, q.Query, 0)
	out.Glossary = hints.Glossary
	for _, v := range hints.Verified {
		if q.Project != "" && fallback(v.Project, r.cfg.Database) != q.Project || q.Database != "" && fallback(v.Database, r.cfg.Database) != q.Database {
			continue
		}
		out.Verified = append(out.Verified, VerifiedQuery{Question: v.Question, Query: v.Query, Database: v.Database, Project: v.Project, Index: v.Index, Note: v.Note})
	}
	// Bound both simultaneous driver calls and their total deadline.
	data := make([]catalogData, len(keys))
	var wg sync.WaitGroup
	sem := make(chan struct{}, catalogParallel)
	for i, k := range keys {
		sem <- struct{}{}
		wg.Go(func() { defer func() { <-sem }(); data[i] = r.objects(ctx, k, q.Refresh) })
	}
	wg.Wait()
	terms := tokenizeQuery(q.Query)
	named := 0 // matches by name, not only by a column
	for i, k := range keys {
		label := fallback(k.project, fallback(k.database, "default"))
		if data[i].Issue != "" {
			out.Issues = append(out.Issues, label+": "+data[i].Issue)
		}
		if data[i].Issue == "" || len(data[i].tables) > 0 {
			out.Scopes = append(out.Scopes, label)
		}
		words := r.catalogTerms(k)
		for _, t := range data[i].tables {
			score := tableScore(t, terms)
			if len(terms) > 0 && matchesAnyTerm(terms, words.keywords(t.Name)...) {
				score += 16
			}
			if score == 0 {
				continue
			}
			if matchesAnyTerm(terms, append(words.keywords(t.Name), t.Name, t.Comment)...) {
				named++
			}
			match := catalogMatch{Name: t.Name, Kind: t.Kind, Comment: clipCatalog(t.Comment, 160), Project: k.project, Database: k.database, score: score}
			for _, c := range t.Columns {
				if len(match.Columns) >= 20 {
					break
				}
				if len(t.Columns) <= 20 || matchesAnyTerm(terms, c.Name, c.Comment) {
					match.Columns = append(match.Columns, c.Name)
				}
			}
			out.Matches = append(out.Matches, match)
		}
	}
	slices.SortStableFunc(out.Matches, func(a, b catalogMatch) int { return b.score - a.score })
	if len(out.Matches) > catalogMatches {
		out.MoreMatches = true
		out.Matches = out.Matches[:catalogMatches]
	}
	// Tables are also found by their columns and comments. An index or
	// Logstore outside the synced scope is only a name here.
	few := 1
	if keys[0].kind != "tables" {
		few = catalogFewNames
	}
	if len(terms) > 0 && named < few {
		out.others(keys, data)
	}
	return out, nil
}

func fallback(value, otherwise string) string {
	if value != "" {
		return value
	}
	return otherwise
}
func clipCatalog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	v := []rune(s)
	if len(v) > n {
		return string(v[:n]) + "…"
	}
	return s
}

func (r catalogReader) describe(ctx context.Context, q schemaRequest) ([]TableSchema, error) {
	if len(q.Targets) < 1 || len(q.Targets) > 6 {
		return nil, errors.New("describe requires 1 to 6 targets")
	}
	k, err := r.objectKey(q.CatalogRequest)
	if err != nil {
		return nil, err
	}
	var out []TableSchema
	if k.kind == "tables" {
		data := r.objects(ctx, k, q.Refresh)
		if data.Issue != "" && len(data.tables) == 0 {
			return nil, errors.New("schema unavailable for selected database")
		}
		for _, name := range q.Targets {
			var found *TableSchema
			for i, t := range data.tables {
				if strings.EqualFold(t.Name, name) || r.cfg.Driver == DriverPostgres && strings.EqualFold(t.Name, fallback(k.schema, "public")+"."+name) {
					if found != nil {
						return nil, errors.New("ambiguous table, specify exact schema and table")
					}
					found = &data.tables[i]
				}
			}
			if found == nil {
				return nil, fmt.Errorf("table %q not found or unavailable in selected database", name)
			}
			out = append(out, *found)
		}
		return out, nil
	}
	for _, name := range q.Targets {
		if err := CheckTableAccess(name, r.cfg.AllowTables, r.cfg.DenyTables); err != nil {
			return nil, err
		}
		if k.kind == "logstores" && !validSLSLogstore(name) || k.kind == "indices" && (name == "" || name == "." || strings.ContainsAny(name, "/?*&#,\\") || strings.Contains(name, "..") || name == "_all") {
			return nil, errors.New("describe needs an exact index or Logstore name")
		}
		k.target = name
		d := r.cache.get(ctx, k, q.Refresh, func() catalogData {
			cfg := r.cfg
			if k.kind == "logstores" {
				cfg.Database = k.project
			}
			conn := r.svc.resolveConn(ctx, cfg, "")
			t := TableSchema{Name: name}
			if k.kind == "logstores" {
				t.Kind = "logstore"
				var ok bool
				t.Columns, ok = readSLSIndexCols(ctx, conn, name)
				if !ok {
					return catalogFailure()
				}
			} else {
				t.Kind = "index"
				t.Columns = fetchESMappingCols(ctx, conn, name)
				if len(t.Columns) == 0 {
					return catalogFailure()
				}
			}
			return catalogData{tables: []TableSchema{t}}
		})
		if len(d.tables) == 0 {
			return nil, errors.New("mapping unavailable for selected target")
		}
		out = append(out, d.tables[0])
	}
	return out, nil
}

// These are recall hints, never query targets. Match identifier components
// (so a shared vendor prefix ending in "pay" doesn't match every Logstore).
var catalogVocabulary = map[string][]string{
	"pay": {"支付"}, "payment": {"支付"}, "payments": {"支付"},
	"deposit": {"充值", "充币"}, "deposits": {"充值", "充币"}, "recharge": {"充值"},
	"withdraw": {"提现", "提币"}, "withdrawal": {"提现", "提币"}, "withdrawals": {"提现", "提币"},
	"transfer": {"转账", "划转"}, "transfers": {"转账", "划转"},
	"ledger": {"账务", "流水"}, "balance": {"余额"}, "settlement": {"结算"},
	"wallet": {"钱包"}, "wallets": {"钱包"}, "account": {"账户"}, "accounts": {"账户"},
	"order": {"订单"}, "orders": {"订单"}, "refund": {"退款"}, "trade": {"交易"},
	"transaction": {"交易", "流水"}, "transactions": {"交易", "流水"},
	"user": {"用户"}, "users": {"用户"}, "merchant": {"商户"}, "customer": {"客户"},
	"admin": {"后台", "管理"}, "gateway": {"网关"}, "error": {"错误"}, "audit": {"审计"},
}

type catalogTerms map[string][]string

func (r catalogReader) catalogTerms(k catalogKey) catalogTerms {
	// Unqualified glossary entries belong only to the configured scope.
	if k.database != "" && k.database != r.cfg.Database || k.project != "" && k.project != r.cfg.Database ||
		k.kind == "databases" || k.kind == "schemas" || k.kind == "projects" {
		return nil
	}
	terms := catalogTerms{}
	for _, g := range visibleGlossary(r.cfg) {
		for _, name := range g.Tables {
			terms[name] = append(terms[name], g.Term)
		}
	}
	return terms
}

func (terms catalogTerms) keywords(name string) []string {
	var words []string
	words = append(words, terms[name]...)
	for _, part := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == ' '
	}) {
		words = append(words, catalogVocabulary[part]...)
	}
	return words
}
