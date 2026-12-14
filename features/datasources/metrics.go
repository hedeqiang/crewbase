package datasources

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/brief"
)

// Metric binds a business definition to a reviewed SQL query. The question
// selects a binding, never a table, SQL fragment or arbitrary predicate.
type Metric struct {
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases,omitempty"`
	Owner      string   `json:"owner"`
	Definition string   `json:"definition"`
	Dimension  string   `json:"dimension"`
	Kind       string   `json:"kind"`
	Unit       string   `json:"unit"`
}

var (
	metricLabel       = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,40}$`)
	unsupportedPeriod = regexp.MustCompile(`(?i)今天|今日|上个?月|上周|本周|本月|今年|去年|季度|同比|前天|[0-9]+年|[0-9]+月|[0-9]+周|[0-9]{4}[-/][0-9]|today|last (month|year)|this (week|month)|[0-9]+ *weeks?`)
	windowRE          = regexp.MustCompile(`(?i)([0-9]+)\s*(?:天|日|days?|d\b)`)
	errMetric         = errors.New("请指定一个已授权的指标名或别名，支持最近 2 至 30 个完整自然日")
	errSeries         = errors.New("指标结果不完整，请核对日期、分组、列名、脱敏和行数上限")
)

func (c DataSourceConfig) validateMetrics() error {
	names := map[string]bool{}
	for _, q := range c.Verified {
		m := q.Metric
		if q.Alert != nil && !q.Alert.valid(q) {
			return errors.New("invalid metric alert rule or schedule")
		}
		if m == nil {
			continue
		}
		if c.Driver != DriverSQLite && c.Driver != DriverMySQL && c.Driver != DriverPostgres {
			return errors.New("metrics require a SQL source")
		}
		if (m.Kind != "rate" && m.Kind != "sum") || (m.Kind == "rate" && m.Unit != "%") || (m.Kind == "sum" && !metricLabel.MatchString(m.Unit)) || !metricLabel.MatchString(m.Dimension) || strings.TrimSpace(m.Owner) == "" || strings.TrimSpace(m.Definition) == "" || len(m.Aliases) > 16 || (q.Brief != nil && q.Brief.Metric != m.Name) {
			return errors.New("invalid metric definition, unit or brief target")
		}
		for _, n := range append([]string{m.Name}, m.Aliases...) {
			k := strings.ToLower(n)
			if !metricLabel.MatchString(n) || names[k] {
				return errors.New("invalid or duplicate metric name or alias")
			}
			names[k] = true
		}
		if _, err := validateReadOnlySQLForConfig(c, c.Driver, q.Query); err != nil {
			return err
		}
	}
	return nil
}

func (q VerifiedQuery) revision() string {
	parts := []any{q.Query, q.Metric}
	if q.Database != "" {
		parts = append(parts, q.Database)
	}
	data, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(data))[:16]
}

func metricQuestion(queries []VerifiedQuery, question string) (VerifiedQuery, int, error) {
	question = strings.ToLower(strings.TrimSpace(question))
	if len(question) > 512 || strings.ContainsAny(question, ";；") {
		return VerifiedQuery{}, 0, errMetric
	}
	if unsupportedPeriod.MatchString(question) {
		return VerifiedQuery{}, 0, errMetric
	}
	question = strings.NewReplacer("一周", "7天", "两周", "14天", "七天", "7天", "十四天", "14天", "三十天", "30天", "两天", "2天").Replace(question)
	days := 7
	matches := windowRE.FindAllStringSubmatch(question, -1)
	if len(matches) > 1 {
		return VerifiedQuery{}, 0, errMetric
	}
	if len(matches) == 1 {
		days, _ = strconv.Atoi(matches[0][1])
	} else if strings.Contains(question, "昨天") || strings.Contains(question, "昨日") || strings.Contains(question, "yesterday") {
		days = 2
	}
	if days < 2 || days > 30 {
		return VerifiedQuery{}, 0, errMetric
	}
	var match VerifiedQuery
	for _, q := range queries {
		if q.Metric == nil {
			continue
		}
		for _, n := range append([]string{q.Metric.Name}, q.Metric.Aliases...) {
			if strings.Contains(question, strings.ToLower(n)) {
				if match.Metric != nil {
					return VerifiedQuery{}, 0, errMetric
				}
				match = q
				break
			}
		}
	}
	if match.Metric == nil {
		return VerifiedQuery{}, 0, errMetric
	}
	return match, days, nil
}

type MetricPoint struct {
	Day         string  `json:"day"`
	Value       float64 `json:"value"`
	Numerator   int64   `json:"numerator"`
	Denominator int64   `json:"denominator,omitempty"`
}
type MetricReport struct {
	Contributions []Contribution `json:"contributions"`
	Metric        Metric         `json:"metric"`
	Revision      string         `json:"revision"`
	Evidence      string         `json:"evidence"`
	Points        []MetricPoint  `json:"points"`
	Delta         float64        `json:"delta"`
	Advice        string         `json:"advice,omitempty"`
	Model         string         `json:"model,omitempty"`
}

type counts struct{ n, d int64 }

const maxExact = 1<<53 - 1

func (v counts) value() float64 {
	if v.d == 0 {
		return float64(v.n)
	}
	return float64(v.n) * 100 / float64(v.d)
}

func buildSeries(q VerifiedQuery, res *QueryResult, days int, now time.Time) (MetricReport, error) {
	fail := MetricReport{}
	if days < 2 || days > 30 || res.Truncated || len(res.MaskedColumns) > 0 || len(res.Rows) == 0 {
		return fail, errSeries
	}
	cols := []string{"day", "segment", "value"}
	rate := q.Metric.Kind == "rate"
	if rate {
		cols = []string{"day", "segment", "numerator", "denominator"}
	}
	if len(res.Columns) != len(cols) {
		return fail, errSeries
	}
	for i, col := range cols {
		if res.Columns[i].Name != col {
			return fail, errSeries
		}
	}
	today, _ := time.Parse(time.DateOnly, brief.Date(now))
	groups := map[string]map[string]counts{}
	for _, row := range res.Rows {
		if len(row) != len(cols) {
			return fail, errSeries
		}
		day, _ := row[0].(string)
		segment, _ := row[1].(string)
		if _, err := time.Parse(time.DateOnly, day); err != nil || !metricLabel.MatchString(segment) {
			return fail, errSeries
		}
		n, err := strconv.ParseInt(fmt.Sprint(row[2]), 10, 64)
		if err != nil || n > maxExact || n < -maxExact {
			return fail, errSeries
		}
		var d int64
		if rate {
			d, err = strconv.ParseInt(fmt.Sprint(row[3]), 10, 64)
			if err != nil || d <= 0 || d > maxExact || n < 0 || n > d {
				return fail, errSeries
			}
		}
		if groups[day] == nil {
			groups[day] = map[string]counts{}
		}
		if _, ok := groups[day][segment]; ok {
			return fail, errSeries
		}
		groups[day][segment] = counts{n, d}
	}
	r := MetricReport{Metric: *q.Metric, Revision: q.revision(), Evidence: res.ResultID}
	var segments []string
	for i := days; i > 0; i-- {
		day := today.AddDate(0, 0, -i).Format(time.DateOnly)
		entries := groups[day]
		if i == days {
			for name := range entries {
				segments = append(segments, name)
			}
			slices.Sort(segments)
		}
		if len(entries) == 0 || len(entries) != len(segments) {
			return fail, errSeries
		}
		var sum counts
		for _, name := range segments {
			v, ok := entries[name]
			if !ok {
				return fail, errSeries
			}
			sum.n += v.n
			sum.d += v.d
			if sum.n > maxExact || sum.n < -maxExact || sum.d > maxExact {
				return fail, errSeries
			}
		}
		r.Points = append(r.Points, MetricPoint{Day: day, Value: sum.value(), Numerator: sum.n, Denominator: sum.d})
	}
	r.decompose(segments, groups)
	r.Delta = r.Points[days-1].Value - r.Points[days-2].Value
	return r, nil
}

func (r MetricReport) Summary() string {
	a, b := r.Points[len(r.Points)-2], r.Points[len(r.Points)-1]
	unit := r.Metric.Unit
	deltaUnit := unit
	if r.Metric.Kind == "rate" {
		deltaUnit = "个百分点"
	}
	return fmt.Sprintf("%s · %s（北京时间）\n%.2f%s，较前一日 %+.2f %s（前日 %.2f%s）", r.Metric.Name, b.Day, b.Value, unit, r.Delta, deltaUnit, a.Value, unit)
}

// Run with the same source snapshot as the selected definition and discard
// results if an administrator revoked access or changed the source mid-query.
func (s *Service) metricReport(ctx context.Context, cfg DataSourceConfig, q VerifiedQuery, days int, agentID, sessionID string, now time.Time) (MetricReport, error) {
	if agentID == "" || !s.CanAgentAccess(agentID, cfg) {
		return MetricReport{}, errMetric
	}
	res, err := s.executeSnapshot(ctx, cfg, QueryRequest{Query: q.Query, Database: q.Database, Limit: 5000}, "metric", agentID, sessionID, "")
	if err != nil {
		return MetricReport{}, brief.ErrQuery
	}
	if !s.currentSource(cfg) {
		return MetricReport{}, errMetric
	}
	r, err := buildSeries(q, res, days, now)
	if err != nil {
		return MetricReport{}, err
	}
	if s.audit != nil {
		_, err = s.audit.Record(audit.Entry{Type: "datasource/metric", Actor: "metric", Agent: agentID, Session: sessionID, Data: map[string]any{
			"resultId": r.Evidence, "datasourceId": cfg.ID, "queryId": q.ID, "revision": r.Revision,
			"from": r.Points[0].Day, "to": r.Points[len(r.Points)-1].Day, "groups": len(r.Contributions),
		}})
		if err != nil {
			return MetricReport{}, errors.New("指标审计记录写入失败，请检查本机存储")
		}
	}
	return r, nil
}

func (s *Service) currentSource(cfg DataSourceConfig) bool {
	s.mu.RLock()
	current, ok := s.sources[cfg.ID]
	s.mu.RUnlock()
	a, _ := json.Marshal(cfg)
	b, _ := json.Marshal(current)
	return ok && string(a) == string(b)
}

// For a rate, weighted mean B minus weighted mean A is the sum of
// (mean weight * change in rate) and (mean rate * change in weight).
// This splits their interaction evenly and reconciles to the observed delta.
type Contribution struct {
	Segment  string  `json:"segment"`
	Previous float64 `json:"previous"`
	Current  float64 `json:"current"`
	Within   float64 `json:"within"`
	Mix      float64 `json:"mix"`
	Impact   float64 `json:"impact"`
}

func (r *MetricReport) decompose(segments []string, groups map[string]map[string]counts) {
	p, c := r.Points[len(r.Points)-2], r.Points[len(r.Points)-1]
	for _, name := range segments {
		x, y := groups[p.Day][name], groups[c.Day][name]
		v := Contribution{Segment: name, Previous: x.value(), Current: y.value()}
		v.Within = v.Current - v.Previous
		if r.Metric.Kind == "rate" {
			a, b := float64(x.d)/float64(p.Denominator), float64(y.d)/float64(c.Denominator)
			v.Within *= (a + b) / 2
			v.Mix = (v.Current + v.Previous) * (b - a) / 2
		}
		v.Impact = v.Within + v.Mix
		r.Contributions = append(r.Contributions, v)
	}
	slices.SortStableFunc(r.Contributions, func(a, b Contribution) int { return cmp.Compare(math.Abs(b.Impact), math.Abs(a.Impact)) })
}

func (r MetricReport) Explanation() string {
	change := r.Contributions[0]
	unit := r.Metric.Unit
	if r.Metric.Kind == "rate" {
		return fmt.Sprintf("按%s拆分，%s的变动贡献最大（%+.2f 个百分点），其中组内变化 %+.2f，结构变化 %+.2f。仅表示数值贡献，业务原因待核查。", r.Metric.Dimension, change.Segment, change.Impact, change.Within, change.Mix)
	}
	return fmt.Sprintf("按%s拆分，%s的变动贡献最大（%+.2f %s）。业务原因待核查。", r.Metric.Dimension, change.Segment, change.Impact, unit)
}

func (r MetricReport) BriefText() string {
	var trend strings.Builder
	for i, p := range r.Points {
		if i > 0 {
			trend.WriteString(" → ")
		}
		fmt.Fprintf(&trend, "%.2f", p.Value)
	}
	last := r.Points[len(r.Points)-1]
	summary := r.Summary()
	if r.Metric.Kind == "rate" {
		summary += fmt.Sprintf("\n昨日样本 %d/%d", last.Numerator, last.Denominator)
	}
	return fmt.Sprintf("%s\n近 %d 天趋势（%s） %s\n%s\n口径版本 %s", summary, len(r.Points), r.Metric.Unit, trend.String(), r.Explanation(), r.Revision)
}
