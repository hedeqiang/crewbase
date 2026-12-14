package datasources

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

func (d DriverKind) usesDatabase() bool {
	return d == DriverMySQL || d == DriverPostgres || d == DriverClickHouse
}

// Apply defaults only to this request. The SQL pool key includes the DSN.
// Never issue USE on a shared session or replace the saved schema snapshot.
func resolveQueryTarget(cfg DataSourceConfig, req QueryRequest, agentID string) (QueryRequest, error) {
	if req.Database != "" && !cfg.Driver.usesDatabase() {
		return req, errors.New("database is only supported for MySQL, PostgreSQL and ClickHouse")
	}
	if cfg.Driver == DriverAliyunSLS {
		return slsQueryTarget(cfg, req, agentID)
	}
	if req.Project != "" {
		return req, errors.New("project is only supported for Aliyun SLS")
	}
	if cfg.Driver.usesDatabase() {
		if req.Database == "" {
			req.Database = cfg.Database
		} else {
			req.Database = strings.TrimSpace(req.Database)
			if !validDatabaseName(req.Database) {
				return req, errors.New("invalid database name")
			}
		}
		if agentID != "" && req.Database != cfg.Database && !cfg.AllowAgentTargetSwitch {
			return req, errors.New("agent is not authorized to switch databases on this connection")
		}
	}
	return req, nil
}

func validDatabaseName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && !strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (cfg DataSourceConfig) agentTargetAllowed(project, database string) bool {
	return cfg.AllowAgentTargetSwitch || (project == "" || project == cfg.Database) && (database == "" || database == cfg.Database)
}

type TargetOptions struct {
	Names []string `json:"names"`
	Issue string   `json:"issue,omitempty"`
}

// QueryTargets reads names only. Connection details come exclusively from
// the saved source. Never return raw driver errors or upstream bodies.
func (s *Service) QueryTargets(ctx context.Context, id string) TargetOptions {
	s.mu.RLock()
	cfg, ok := s.sources[id]
	s.mu.RUnlock()
	failed := TargetOptions{Issue: "failed"}
	if !ok || (!cfg.Driver.usesDatabase() && cfg.Driver != DriverElasticsearch) {
		return failed
	}
	return s.readTargets(ctx, cfg)
}

func (s *Service) readTargets(ctx context.Context, cfg DataSourceConfig) TargetOptions {
	failed := TargetOptions{Issue: "failed"}
	ctx, cancel := context.WithTimeout(ctx, minDur(cfg.effectiveTimeout(), 10*time.Second))
	defer cancel()
	conn := s.resolveConn(ctx, cfg, "")
	out := TargetOptions{Names: []string{}}
	const limit = 10000
	add := func(name string) {
		if len(out.Names) >= limit {
			out.Issue = "partial"
			return
		}
		out.Names = append(out.Names, name)
	}
	switch cfg.Driver {
	case DriverMySQL, DriverPostgres:
		db, release, err := s.pools.acquire(ctx, conn)
		if err != nil {
			return failed
		}
		defer release()
		query := "SHOW DATABASES"
		if cfg.Driver == DriverPostgres {
			query = "SELECT datname FROM pg_catalog.pg_database WHERE datallowconn AND NOT datistemplate AND has_database_privilege(datname, 'CONNECT') ORDER BY datname"
		}
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return failed
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return failed
			}
			if validDatabaseName(name) {
				add(name)
			}
			if out.Issue != "" {
				break
			}
		}
		if rows.Err() != nil {
			return failed
		}
	case DriverClickHouse:
		res, err := chDoJSON(ctx, s.chs, conn, "SHOW DATABASES")
		if err != nil {
			return failed
		}
		for _, row := range res.Data {
			if len(row) == 1 {
				if name, ok := row[0].(string); ok && validDatabaseName(name) {
					add(name)
				}
			}
		}
	case DriverElasticsearch:
		raw, code, err := esDo(ctx, conn, http.MethodGet, "/_cat/indices?format=json&h=index", nil)
		if code == http.StatusForbidden {
			return TargetOptions{Issue: "denied"}
		}
		if code == http.StatusUnauthorized {
			return TargetOptions{Issue: "credentials"}
		}
		var rows []struct {
			Index string `json:"index"`
		}
		if err != nil || code != http.StatusOK || json.Unmarshal(raw, &rows) != nil {
			return failed
		}
		for _, row := range rows {
			if row.Index == "" || (strings.HasPrefix(row.Index, ".") && len(cfg.AllowTables) == 0) {
				continue
			}
			if CheckTableAccess(row.Index, cfg.AllowTables, cfg.DenyTables) == nil {
				add(row.Index)
			}
		}
	}
	slices.Sort(out.Names)
	out.Names = slices.Compact(out.Names)
	return out
}
