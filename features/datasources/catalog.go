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

// CatalogRequest selects a level within a connection. It never carries host
// information, credentials, or an agent identity supplied by the model.
type CatalogRequest struct {
	Datasource string `json:"datasource"`
	Kind       string `json:"kind"`
	Database   string `json:"database,omitempty"`
	Project    string `json:"project,omitempty"`
	Schema     string `json:"schema,omitempty"`
	Query      string `json:"query,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	Refresh    bool   `json:"refresh,omitempty"`
}

type CatalogPage struct {
	Datasource string              `json:"datasource"`
	Driver     DriverKind          `json:"driver"`
	Kind       string              `json:"kind"`
	Database   string              `json:"database,omitempty"`
	Project    string              `json:"project,omitempty"`
	Schema     string              `json:"schema,omitempty"`
	Names      []string            `json:"names"`
	Keywords   map[string][]string `json:"keywords,omitempty"`
	Total      int                 `json:"total"`
	NextOffset int                 `json:"nextOffset,omitempty"`
	Issue      string              `json:"issue,omitempty"`
	Restricted bool                `json:"restricted,omitempty"`
}

type catalogKey struct{ kind, database, project, schema, target string }
type catalogData struct {
	TargetOptions
	tables []TableSchema
}
type catalogEntry struct {
	ready   chan struct{}
	expires time.Time
	data    catalogData
}
type catalogCache struct {
	mu      sync.Mutex
	entries map[catalogKey]*catalogEntry
}

const catalogTTL = 3 * time.Minute
const maxCatalogEntries = 96

// Each source revision has a separate cache. Only immutable metadata is
// shared. Filter, pagination and authorization are applied per request.
func (c *catalogCache) get(ctx context.Context, key catalogKey, refresh bool, load func() catalogData) catalogData {
	c.mu.Lock()
	now := time.Now()
	if e := c.entries[key]; e != nil && (e.expires.IsZero() || !refresh && now.Before(e.expires)) {
		c.mu.Unlock()
		select {
		case <-e.ready:
			return e.data
		case <-ctx.Done():
			return catalogFailure()
		}
	}
	for k, e := range c.entries {
		if !e.expires.IsZero() && !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) >= maxCatalogEntries {
		var oldest *catalogEntry
		var evict catalogKey
		for k, e := range c.entries {
			if !e.expires.IsZero() && (oldest == nil || e.expires.Before(oldest.expires)) {
				oldest, evict = e, k
			}
		}
		if oldest == nil {
			c.mu.Unlock()
			return catalogFailure()
		}
		delete(c.entries, evict)
	}
	e := &catalogEntry{ready: make(chan struct{})}
	c.entries[key] = e
	c.mu.Unlock()
	data := load()
	c.mu.Lock()
	e.data = data
	e.expires = time.Now().Add(catalogTTL)
	if data.Issue != "" {
		delete(c.entries, key)
	}
	close(e.ready)
	c.mu.Unlock()
	return data
}

func catalogFailure() catalogData { return catalogData{TargetOptions: TargetOptions{Issue: "failed"}} }

type catalogReader struct {
	svc   *Service
	cfg   DataSourceConfig
	cache *catalogCache
	agent string
}

func (s *Service) catalogFor(agent, ref string) (catalogReader, error) {
	var id string
	if agent != "" {
		cfg, err := s.resolveByIDOrName(agent, ref)
		if err != nil {
			return catalogReader{}, err
		}
		id = cfg.ID
	} else {
		id = ref
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, ok := s.sources[id]
	if !ok || agent != "" && !s.CanAgentAccess(agent, cfg) {
		return catalogReader{}, errors.New("data source is unavailable or unauthorized")
	}
	if s.catalogs[id] == nil {
		s.catalogs[id] = &catalogCache{entries: make(map[catalogKey]*catalogEntry)}
	}
	return catalogReader{s, cfg, s.catalogs[id], agent}, nil
}

func (r catalogReader) current() bool {
	r.svc.mu.RLock()
	defer r.svc.mu.RUnlock()
	return r.svc.catalogs[r.cfg.ID] == r.cache
}

func (r catalogReader) restricted() bool { return r.agent != "" && !r.cfg.AllowAgentTargetSwitch }

func (s *Service) ListTargets(ctx context.Context, agent string, q CatalogRequest) (CatalogPage, error) {
	r, err := s.catalogFor(agent, q.Datasource)
	if err != nil {
		return CatalogPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, minDur(12*time.Second, r.cfg.effectiveTimeout()))
	defer cancel()
	return r.list(ctx, q)
}

func (r catalogReader) list(ctx context.Context, q CatalogRequest) (CatalogPage, error) {
	if q.Offset < 0 || q.Limit < 0 {
		return CatalogPage{}, errors.New("negative pagination values")
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	q.Limit = min(q.Limit, 200)
	k, err := r.scope(q)
	if err != nil {
		return CatalogPage{}, err
	}
	d := r.load(ctx, k, q.Refresh)
	if !r.current() {
		return CatalogPage{}, errors.New("connection changed, retry discovery")
	}
	p := CatalogPage{Datasource: r.cfg.ID, Driver: r.cfg.Driver, Kind: k.kind, Database: k.database, Project: k.project, Schema: k.schema, Names: []string{}, Issue: d.Issue, Restricted: r.restricted() && (r.cfg.Driver.usesDatabase() || r.cfg.Driver == DriverAliyunSLS)}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	for _, n := range d.Names {
		if needle != "" && !strings.Contains(strings.ToLower(n), needle) {
			continue
		}
		if p.Total >= q.Offset && len(p.Names) < q.Limit {
			p.Names = append(p.Names, n)
		}
		p.Total++
	}
	// The console filters the current page locally. Never expose entries
	// outside the authorized page, or inflate the model's list response.
	if r.agent == "" {
		terms := r.catalogTerms(k)
		p.Keywords = make(map[string][]string)
		for _, name := range p.Names {
			if words := terms.keywords(name); len(words) > 0 {
				p.Keywords[name] = words
			}
		}
	}
	if q.Offset < p.Total-len(p.Names) {
		p.NextOffset = q.Offset + len(p.Names)
	}
	return p, nil
}

func (r catalogReader) scope(q CatalogRequest) (catalogKey, error) {
	k := catalogKey{kind: strings.TrimSpace(q.Kind), database: strings.TrimSpace(q.Database), project: strings.TrimSpace(q.Project), schema: strings.TrimSpace(q.Schema)}
	cfg := r.cfg
	driver := cfg.Driver
	if k.kind == "" {
		switch {
		case driver == DriverAliyunSLS:
			k.kind = "projects"
			if k.project != "" {
				k.kind = "logstores"
			}
		case driver == DriverElasticsearch:
			k.kind = "indices"
		case driver.usesDatabase() && k.database == "":
			k.kind = "databases"
		default:
			k.kind = "tables"
		}
	}
	bad := fmt.Errorf("invalid %s catalog scope for %s", k.kind, driver)
	if k.database != "" && !driver.usesDatabase() || k.project != "" && driver != DriverAliyunSLS || k.schema != "" && driver != DriverPostgres {
		return k, bad
	}
	switch k.kind {
	case "databases":
		if !driver.usesDatabase() || k.database != "" || k.schema != "" {
			return k, bad
		}
	case "tables", "schemas":
		if k.kind == "schemas" && (driver != DriverPostgres || k.schema != "") {
			return k, bad
		}
		if !driver.usesDatabase() && driver != DriverSQLite {
			return k, bad
		}
		target, err := resolveQueryTarget(cfg, QueryRequest{Database: k.database}, r.agent)
		if err != nil {
			return k, err
		}
		k.database = target.Database
		if driver == DriverPostgres && k.schema != "" && cfg.Schema != "" && k.schema != cfg.Schema && r.restricted() {
			return k, errors.New("agent is not authorized to switch schemas")
		}
	case "indices", "aliases":
		if driver != DriverElasticsearch {
			return k, bad
		}
	case "projects":
		if driver != DriverAliyunSLS || k.project != "" {
			return k, bad
		}
	case "logstores":
		if driver != DriverAliyunSLS {
			return k, bad
		}
		if k.project == "" {
			k.project = cfg.Database
		}
		if !slsProjectName.MatchString(k.project) {
			return k, bad
		}
		if k.project != cfg.Database {
			if r.restricted() {
				return k, errors.New("agent is not authorized to switch SLS projects")
			}
			if slsConfigRegion(cfg) == "" {
				return k, errors.New("switching SLS projects requires a regional Aliyun endpoint")
			}
		}
	default:
		return k, bad
	}
	return k, nil
}

func (r catalogReader) load(ctx context.Context, k catalogKey, refresh bool) catalogData {
	// Never cache a restricted root as the complete list or vice versa.
	if r.restricted() {
		switch k.kind {
		case "projects", "databases":
			return catalogDefault(r.cfg.Database)
		case "schemas":
			if r.cfg.Schema != "" {
				return catalogDefault(r.cfg.Schema)
			}
		case "tables":
			if r.cfg.Driver == DriverPostgres && k.schema == "" {
				k.schema = r.cfg.Schema
			}
		}
	}
	return r.cache.get(ctx, k, refresh, func() catalogData {
		data := r.read(ctx, k)
		slices.Sort(data.Names)
		data.Names = slices.Compact(data.Names)
		return data
	})
}
func catalogDefault(name string) catalogData {
	var d catalogData
	if name != "" {
		d.Names = []string{name}
	}
	return d
}

func (s *Service) catalogTool() *tools.Tool {
	return &tools.Tool{
		Name: "ds_list_targets", Category: tools.CategoryRead,
		Description: "Discover authorized query targets by name. Follow nextOffset until absent for a complete list. A restricted or partial list is not proof of absence.",
		Params: tools.Schema(map[string]any{
			"datasource": tools.Prop("string", "Connection ID or name from ds_list."),
			"kind":       tools.Prop("string", "databases (MySQL/Postgres/ClickHouse), schemas (Postgres), tables (SQL/SQLite), indices or aliases (ES), projects or logstores (SLS)."),
			"query":      tools.Prop("string", "Case-insensitive name substring, e.g. payment. Omit to list all."),
			"database":   tools.Prop("string", "SQL database for tables or schemas."),
			"project":    tools.Prop("string", "SLS Project for logstores."),
			"schema":     tools.Prop("string", "PostgreSQL schema for tables."),
			"offset":     tools.Prop("integer", "Start at 0, then pass nextOffset."),
			"limit":      tools.Prop("integer", "Page size, default 50, maximum 200."),
			"refresh":    tools.Prop("boolean", "Refresh this level only if stale."),
		}, "datasource"),
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var q CatalogRequest
			if call.Agent == "" || call.Decode(&q) != nil {
				return tools.Errorf("invalid catalog request"), nil
			}
			p, err := s.ListTargets(ctx, call.Agent, q)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			raw, err := json.Marshal(p)
			if err != nil {
				return tools.Errorf("invalid catalog page"), nil
			}
			return tools.Text(string(raw)), nil
		},
	}
}
