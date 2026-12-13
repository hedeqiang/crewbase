package datasources

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// A watch runs privately even if the source disallows external publication.
// A scheduled Feishu draft is separately gated by its chat binding and approval.
type MetricAlert struct {
	Agent         string  `json:"agent"`
	At            string  `json:"at"`
	Rule          string  `json:"rule"`
	Threshold     float64 `json:"threshold"`
	MinSamples    int64   `json:"minSamples,omitempty"`
	BriefOnBreach bool    `json:"briefOnBreach,omitempty"`
}

func (a MetricAlert) valid(q VerifiedQuery) bool {
	if q.Metric == nil || a.Agent == "" || !(brief.Schedule{At: a.At}).Valid() || math.IsNaN(a.Threshold) || math.Abs(a.Threshold) > maxExact || a.MinSamples < 0 || a.MinSamples > maxExact || (a.BriefOnBreach && q.BriefSchedule == nil) {
		return false
	}
	if q.Metric.Kind == "rate" && (a.Threshold < 0 || a.Threshold > 100) || q.Metric.Kind == "sum" && a.MinSamples != 0 {
		return false
	}
	switch a.Rule {
	case "below", "above":
		return true
	case "drop", "rise":
		return a.Threshold > 0
	}
	return false
}

func pointValue(p MetricPoint) *big.Rat {
	if p.Denominator == 0 {
		return big.NewRat(p.Numerator, 1)
	}
	return new(big.Rat).Mul(big.NewRat(p.Numerator, p.Denominator), big.NewRat(100, 1))
}

// Compare exact fractions before rounding percentages for display.
func (a MetricAlert) evaluate(r MetricReport) string {
	p, c := r.Points[len(r.Points)-2], r.Points[len(r.Points)-1]
	change := a.Rule == "drop" || a.Rule == "rise"
	if c.Denominator < a.MinSamples || change && p.Denominator < a.MinSamples {
		return "insufficient"
	}
	limit, _ := new(big.Rat).SetString(strconv.FormatFloat(a.Threshold, 'f', -1, 64))
	v := pointValue(c)
	if change {
		v.Sub(v, pointValue(p))
	}
	if a.Rule == "drop" {
		v.Neg(v)
	}
	cmp := v.Cmp(limit)
	if change && cmp >= 0 || a.Rule == "below" && cmp < 0 || a.Rule == "above" && cmp > 0 {
		return "active"
	}
	return "normal"
}

func (a MetricAlert) label(m Metric) string {
	unit := m.Unit
	if m.Kind == "rate" && (a.Rule == "drop" || a.Rule == "rise") {
		unit = " 个百分点"
	}
	return fmt.Sprintf("%s %g%s", map[string]string{"drop": "日降幅达到", "rise": "日增幅达到", "above": "高于", "below": "低于"}[a.Rule], a.Threshold, unit)
}

type MetricAlertState struct {
	Day      string    `json:"day"`
	Status   string    `json:"status"`
	Active   bool      `json:"active"`
	Checked  time.Time `json:"checked"`
	Evidence string    `json:"evidence,omitempty"`
	Model    string    `json:"model,omitempty"`
}

func (s *Service) alertPath(cfg DataSourceConfig, q VerifiedQuery) string {
	data, _ := json.Marshal([]any{cfg.ID, cfg.Driver, cfg.Host, cfg.Port, cfg.Database, cfg.Schema, cfg.URL, cfg.CSVPath, q.ID, q.revision(), q.Alert})
	return filepath.Join(s.dir(), fmt.Sprintf("watch-%x.json", sha256.Sum256(data)))
}

func (s *Service) alertState(cfg DataSourceConfig, q VerifiedQuery) (MetricAlertState, error) {
	var state MetricAlertState
	b, err := os.ReadFile(s.alertPath(cfg, q))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(b, &state)
	return state, err
}

// Serialize checks and persist the transition before notifying. No raw rows,
// credentials, message bodies or user questions go to the state file.
func (s *Service) CheckMetricAlerts(ctx context.Context, c *kernel.Context, now time.Time) error {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	agents, ok := kernel.Lookup[*agent.Registry](c, agent.ServiceKey)
	if !ok {
		return nil
	}
	n, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey)
	if !ok {
		return nil
	}
	s.mu.RLock()
	var configs []DataSourceConfig
	for _, cfg := range s.sources {
		if cfg.Enabled {
			configs = append(configs, cfg)
		}
	}
	s.mu.RUnlock()
	var errs []error
	for _, cfg := range configs {
		for _, q := range cfg.Verified {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a := q.Alert
			if a == nil || !a.valid(q) || !(brief.Schedule{At: a.At}).Due(now) || !s.CanAgentAccess(a.Agent, cfg) {
				continue
			}
			user, ok := agents.Get(a.Agent)
			if !ok || user.Spec().Ephemeral || user.Spec().Kind == agent.KindChat {
				continue
			}
			prev, err := s.alertState(cfg, q)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			day := brief.Date(now)
			if prev.Day > day || prev.Day == day && (prev.Status != "error" || now.Sub(prev.Checked) < 15*time.Minute) {
				continue
			}
			if !s.currentSource(cfg) {
				break
			}
			r, err := s.metricReport(ctx, cfg, q, 2, a.Agent, "", now)
			next := MetricAlertState{Checked: now.UTC(), Day: day, Active: prev.Active, Evidence: r.Evidence, Status: "error"}
			var title, body string
			if err == nil {
				next.Status = a.evaluate(r)
				switch next.Status {
				case "active":
					next.Active = true
					if !prev.Active {
						title = "指标预警 · " + q.Metric.Name
						suggestMetric(ctx, c, user, &r)
						next.Model = r.Model
						body = a.label(r.Metric) + "\n" + r.Summary() + "\n" + r.Explanation()
						if r.Advice != "" {
							body += "\n" + r.Advice
						}
					}
				case "normal":
					next.Active = false
					if prev.Active {
						next.Status = "recovered"
						title = "指标恢复 · " + q.Metric.Name
						body = r.Summary()
					}
				case "insufficient":
					if prev.Status != "insufficient" {
						title = "指标样本不足 · " + q.Metric.Name
						body = "未达到最低样本量，暂不判断是否异常。"
					}
				}
			} else if prev.Status != "error" {
				title = "指标检查未完成 · " + q.Metric.Name
				body = "请检查数据到齐情况、口径与访问权限。15 分钟后重试。"
			}
			if ctx.Err() != nil || !s.currentSource(cfg) {
				continue
			}
			data, err := json.Marshal(next)
			if err == nil {
				err = atomicfile.WriteFile(s.alertPath(cfg, q), data, 0600)
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if title != "" {
				errs = append(errs, n.Send(ctx, notify.Notification{Kind: notify.KindRoutine, DesktopOnly: true, Agent: a.Agent, Title: title, Body: body})...)
			}
		}
	}
	return errors.Join(errs...)
}

func (s *Service) watchMetrics(ctx context.Context, c *kernel.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.CheckMetricAlerts(ctx, c, time.Now()); err != nil && ctx.Err() == nil {
			c.Log().Warn("metric watch failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
