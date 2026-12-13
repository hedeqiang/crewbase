package datasources

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
)

// Only an explicitly bound verified query can publish. A duplicate binding
// is ambiguous and must not fall back to whichever source happens to load first.
func (s *Service) briefQuery(scope brief.Scope) (DataSourceConfig, VerifiedQuery, string, bool) {
	if !scope.Valid() || scope.Agent == "" {
		return DataSourceConfig{}, VerifiedQuery{}, "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg DataSourceConfig
	var vq VerifiedQuery
	for _, c := range s.sources {
		if c.BlockExternalExport || !s.CanAgentAccess(scope.Agent, c) {
			continue
		}
		switch c.Driver {
		case DriverSQLite, DriverPostgres, DriverMySQL:
		default:
			continue
		}
		for _, q := range c.Verified {
			if q.Brief == nil || *q.Brief != scope.Target {
				continue
			}
			if cfg.ID != "" {
				return DataSourceConfig{}, VerifiedQuery{}, "", false
			}
			cfg, vq = c, q
		}
	}
	if cfg.ID == "" {
		return cfg, vq, "", false
	}
	// Include connection, access, masking and query settings. An edit while a
	// draft is awaiting approval or manual retry invalidates that draft.
	raw, err := json.Marshal(cfg)
	version := fmt.Sprintf("%x", sha256.Sum256(raw))
	return cfg, vq, version, err == nil && (scope.Version == "" || version == scope.Version)
}

func (s *Service) BriefAllowed(scope brief.Scope) bool {
	_, _, _, ok := s.briefQuery(scope)
	return scope.Version != "" && ok
}

func (s *Service) ReadBrief(ctx context.Context, scope brief.Scope, session string, now time.Time) (brief.Draft, error) {
	cfg, q, version, ok := s.briefQuery(scope)
	if !ok {
		return brief.Draft{}, brief.ErrScope
	}
	scope.Version = version
	res, err := s.ExecuteQuery(ctx, cfg.ID, QueryRequest{Query: q.Query, Limit: 3}, "feishu-brief", scope.Agent, session, "")
	if err != nil {
		return brief.Draft{}, brief.ErrQuery
	}
	if !s.BriefAllowed(scope) {
		return brief.Draft{}, brief.ErrScope
	}
	if res.Truncated || len(res.MaskedColumns) > 0 || len(res.Rows) != 2 || len(res.Columns) != 3 ||
		res.Columns[0].Name != "day" || res.Columns[1].Name != "succeeded" || res.Columns[2].Name != "total" {
		return brief.Draft{}, brief.ErrData
	}
	var days []brief.Day
	for _, row := range res.Rows {
		if len(row) != 3 {
			return brief.Draft{}, brief.ErrData
		}
		a, e1 := strconv.ParseInt(fmt.Sprint(row[1]), 10, 64)
		b, e2 := strconv.ParseInt(fmt.Sprint(row[2]), 10, 64)
		if e1 != nil || e2 != nil {
			return brief.Draft{}, brief.ErrData
		}
		days = append(days, brief.Day{Date: fmt.Sprint(row[0]), Success: a, Total: b})
	}
	facts, err := brief.Facts(scope.Metric, days, now)
	if err != nil {
		return brief.Draft{}, err
	}
	return brief.Draft{Scope: scope, Facts: facts, Evidence: res.ResultID}, nil
}
