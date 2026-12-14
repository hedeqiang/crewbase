package datasources

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// ParseConnectionURI splits a pasted connection URI (mysql://, postgres://, https://, sqlite://)
// into structured connection fields for the UI wizard.
func ParseConnectionURI(raw string) (map[string]any, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("empty URI")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	out := map[string]any{}
	switch scheme {
	case "mysql", "mariadb":
		out["driver"] = DriverMySQL
		out["port"] = 3306
	case "postgres", "postgresql":
		out["driver"] = DriverPostgres
		out["port"] = 5432
	case "clickhouse":
		out["driver"] = DriverClickHouse
		out["port"] = 8123
	case "sqlite", "sqlite3", "file":
		out["driver"] = DriverSQLite
		p := u.Path
		if u.Host != "" {
			p = u.Host + p
		}
		out["url"] = p
		return out, nil
	case "http", "https":
		// Could be Elasticsearch (9200) or ClickHouse (8123)
		portStr := u.Port()
		if portStr == "8123" || portStr == "8443" {
			out["driver"] = DriverClickHouse
		} else {
			out["driver"] = DriverElasticsearch
		}
		clean := *u
		clean.User = nil
		out["url"] = clean.String()
		if u.User != nil {
			out["username"] = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				out["password"] = pw
				out["authType"] = "basic"
			}
		}
		if scheme == "https" {
			out["tlsMode"] = "require"
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported URI scheme %q", scheme)
	}

	if host := u.Hostname(); host != "" {
		out["host"] = host
	}
	if p := u.Port(); p != "" {
		if pn, err := strconv.Atoi(p); err == nil && pn > 0 {
			out["port"] = pn
		}
	}
	if db := strings.TrimPrefix(u.Path, "/"); db != "" {
		out["database"] = db
	}
	if u.User != nil {
		out["username"] = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			out["password"] = pw
		}
	}
	q := u.Query()
	if ssl := q.Get("sslmode"); ssl != "" {
		out["tlsMode"] = ssl
	} else if tls := q.Get("tls"); tls == "true" || tls == "skip-verify" {
		out["tlsMode"] = tls
	}
	if sp := q.Get("search_path"); sp != "" {
		out["schema"] = sp
	}
	return out, nil
}

// SearchSchema ranks tables/indices, business glossary terms, and verified queries
// against natural-language or keyword queries so NL2SQL gets high-signal context without bloat.
func SearchSchema(cfg DataSourceConfig, snap *SchemaSnapshot, query string, maxTables int) SearchHit {
	cfg.Glossary = visibleGlossary(cfg)
	if maxTables <= 0 {
		maxTables = 8
	}
	terms := tokenizeQuery(query)
	var hit SearchHit

	// 1. Rank tables
	if snap != nil {
		type scoredTbl struct {
			t     TableSchema
			score int
		}
		var list []scoredTbl
		for _, tbl := range snap.Tables {
			if err := CheckTableAccess(tbl.Name, cfg.AllowTables, cfg.DenyTables); err != nil {
				continue
			}
			sc := tableScore(tbl, terms)
			if sc > 0 {
				list = append(list, scoredTbl{t: tbl, score: sc})
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].t.Name < list[j].t.Name
		})
		// Fallback: if nothing matched a natural-language query, return top allowed tables so the agent can still explore.
		if len(list) == 0 && len(snap.Tables) > 0 {
			for i := 0; i < len(snap.Tables) && len(hit.Tables) < maxTables; i++ {
				if CheckTableAccess(snap.Tables[i].Name, cfg.AllowTables, cfg.DenyTables) == nil {
					hit.Tables = append(hit.Tables, snap.Tables[i])
				}
			}
		} else {
			for i := 0; i < len(list) && i < maxTables; i++ {
				hit.Tables = append(hit.Tables, list[i].t)
			}
		}
	}

	// 2. Match glossary terms (always include matching ones, or up to 6 if query is empty)
	for _, g := range cfg.Glossary {
		if len(terms) == 0 || matchesAnyTerm(terms, g.Term, g.Definition, strings.Join(g.Tables, " "), g.Example) {
			hit.Glossary = append(hit.Glossary, g)
		}
	}
	if len(hit.Glossary) == 0 && len(cfg.Glossary) > 0 {
		// Always surface core business definitions even on fuzzy wording
		limit := minInt(len(cfg.Glossary), 6)
		hit.Glossary = append(hit.Glossary, cfg.Glossary[:limit]...)
	}

	// 3. Match verified queries
	type scoredVQ struct {
		q     VerifiedQuery
		score int
	}
	var vqs []scoredVQ
	for _, v := range cfg.Verified {
		if !cfg.agentTargetAllowed(v.Project, v.Database) || !visibleReference(cfg, v) {
			continue
		}
		sc := 0
		if len(terms) == 0 {
			sc = 1
		} else {
			hay := strings.ToLower(v.Question + " " + v.Note + " " + v.Query + " " + v.Project + " " + v.Database + " " + v.Index)
			for _, term := range terms {
				if strings.Contains(hay, term) {
					sc += 5
				}
			}
		}
		if sc > 0 {
			vqs = append(vqs, scoredVQ{q: v, score: sc})
		}
	}
	sort.SliceStable(vqs, func(i, j int) bool { return vqs[i].score > vqs[j].score })
	for i := 0; i < len(vqs) && i < 5; i++ {
		hit.Verified = append(hit.Verified, vqs[i].q)
	}

	return hit
}

func tableScore(tbl TableSchema, terms []string) int {
	sc := 0
	if len(terms) == 0 {
		sc = 1
	} else {
		nameLow := strings.ToLower(tbl.Name)
		commLow := strings.ToLower(tbl.Comment)
		for _, term := range terms {
			if nameLow == term {
				sc += 20
			} else if strings.Contains(nameLow, term) {
				sc += 10
			}
			if strings.Contains(commLow, term) {
				sc += 8
			}
			for _, c := range tbl.Columns {
				cLow := strings.ToLower(c.Name)
				if cLow == term {
					sc += 8
				} else if strings.Contains(cLow, term) {
					sc += 4
				}
				if strings.Contains(strings.ToLower(c.Comment), term) {
					sc += 4
				}
				for _, sv := range c.Samples {
					if strings.Contains(strings.ToLower(sv), term) {
						sc += 3
						break
					}
				}
			}
		}
	}
	return sc
}

func tokenizeQuery(q string) []string {
	low := strings.ToLower(strings.TrimSpace(q))
	if low == "" {
		return nil
	}
	// Split on ASCII whitespace & punctuation; also extract CJK 2-grams for Chinese matching!
	var tokens []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			tokens = append(tokens, s)
		}
	}
	var word strings.Builder
	var cjk []rune
	flushWord := func() {
		if word.Len() > 0 {
			add(word.String())
			word.Reset()
		}
	}
	flushCJK := func() {
		if len(cjk) == 1 {
			add(string(cjk))
		} else if len(cjk) >= 2 {
			add(string(cjk))
			for i := 0; i < len(cjk)-1; i++ {
				add(string(cjk[i : i+2]))
			}
		}
		cjk = nil
	}
	for _, r := range low {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			flushCJK()
			word.WriteRune(r)
		case r >= 0x4E00 && r <= 0x9FFF:
			flushWord()
			cjk = append(cjk, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func matchesAnyTerm(terms []string, fields ...string) bool {
	hay := strings.ToLower(strings.Join(fields, " "))
	for _, t := range terms {
		if strings.Contains(hay, t) {
			return true
		}
	}
	return false
}

func visibleGlossary(cfg DataSourceConfig) []GlossaryTerm {
	var out []GlossaryTerm
outer:
	for _, item := range cfg.Glossary {
		for _, t := range item.Tables {
			if CheckTableAccess(t, cfg.AllowTables, cfg.DenyTables) != nil {
				continue outer
			}
		}
		out = append(out, item)
	}
	return out
}

func visibleReference(cfg DataSourceConfig, v VerifiedQuery) bool {
	if len(cfg.AllowTables)+len(cfg.DenyTables) == 0 {
		return true
	}
	if cfg.Driver == DriverElasticsearch || cfg.Driver == DriverAliyunSLS {
		index := v.Index
		if index == "" && cfg.Driver == DriverAliyunSLS {
			index = cfg.DefaultLogstore
		}
		for _, name := range strings.Split(index, ",") {
			if name == "" || CheckTableAccess(name, cfg.AllowTables, cfg.DenyTables) != nil {
				return false
			}
		}
		return true
	}
	_, err := validateReadOnlySQLForConfig(cfg, cfg.Driver, v.Query)
	return err == nil
}
