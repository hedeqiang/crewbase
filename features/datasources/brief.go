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
	if q.Metric != nil {
		days := scope.Window
		gated := scope.Day != "" && q.Alert != nil && q.Alert.BriefOnBreach
		if gated {
			if q.Alert.Agent != scope.Agent {
				return brief.Draft{}, brief.ErrScope
			}
			days = 2
		}
		if days == 0 {
			days = 7
		}
		r, err := s.metricReport(ctx, cfg, q, days, scope.Agent, session, now)
		if err == errSeries {
			return brief.Draft{}, brief.ErrData
		}
		if err != nil {
			return brief.Draft{}, err
		}
		if !s.BriefAllowed(scope) {
			return brief.Draft{}, brief.ErrScope
		}
		text := r.BriefText()
		if gated {
			if q.Alert.evaluate(r) != "active" {
				return brief.Draft{}, brief.ErrQuiet
			}
			text = "指标预警 · " + q.Alert.label(r.Metric) + "\n" + text
		}
		return brief.Draft{Scope: scope, Governed: true, Facts: text, Evidence: r.Evidence}, nil
	}
	if scope.Window != 0 {
		return brief.Draft{}, brief.ErrScope
	}
	res, err := s.executeSnapshot(ctx, cfg, QueryRequest{Query: q.Query, Database: q.Database, Limit: 3}, "feishu-brief", scope.Agent, session, "")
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

func (q VerifiedQuery) validBrief() bool {
	if q.Brief == nil {
		return q.BriefSchedule == nil
	}
	return q.Brief.Valid() && (q.BriefSchedule == nil || q.BriefSchedule.Valid())
}

// Snapshot candidates first. Resolve each through the same authorization
// and ambiguity checks as a chat command, pinning the reviewed version.
func (s *Service) DueBriefs(gateway, agent string, now time.Time) []brief.Scope {
	s.mu.RLock()
	var candidates []brief.Target
	for _, cfg := range s.sources {
		if cfg.BlockExternalExport || !s.CanAgentAccess(agent, cfg) {
			continue
		}
		for _, q := range cfg.Verified {
			if q.Brief != nil && q.Brief.Gateway == gateway && q.BriefSchedule != nil && q.BriefSchedule.Due(now) {
				candidates = append(candidates, *q.Brief)
			}
		}
	}
	s.mu.RUnlock()
	var scopes []brief.Scope
	for _, target := range candidates {
		scope := brief.Scope{Target: target, Agent: agent, Day: brief.Date(now)}
		_, q, v, ok := s.briefQuery(scope)
		if ok && q.BriefSchedule != nil && q.BriefSchedule.Due(now) {
			scope.Version = v
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

// ResolveQuestion only searches metrics explicitly published to this chat.
// Never fall back to an agent's general SQL tools on a miss.
func (s *Service) ResolveQuestion(scope brief.Scope, question string) (brief.Scope, error) {
	s.mu.RLock()
	var candidates []VerifiedQuery
	for _, cfg := range s.sources {
		if cfg.BlockExternalExport || !s.CanAgentAccess(scope.Agent, cfg) {
			continue
		}
		for _, q := range cfg.Verified {
			if q.Metric != nil && q.Brief != nil && q.Brief.Gateway == scope.Gateway && q.Brief.Chat == scope.Chat {
				candidates = append(candidates, q)
			}
		}
	}
	s.mu.RUnlock()
	q, days, err := metricQuestion(candidates, question)
	if err != nil {
		return brief.Scope{}, brief.ErrScope
	}
	scope.Target = *q.Brief
	scope.Window = days
	_, bound, v, ok := s.briefQuery(scope)
	if !ok || bound.revision() != q.revision() {
		return brief.Scope{}, brief.ErrScope
	}
	scope.Version = v
	return scope, nil
}
