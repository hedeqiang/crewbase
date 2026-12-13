package datasources

import (
	"math"
	"testing"
	"time"
)

func rateQuery() VerifiedQuery {
	return VerifiedQuery{Query: "SELECT * FROM rates", Question: "支付成功率", Metric: &Metric{Name: "支付成功率", Kind: "rate", Unit: "%", Owner: "ops", Definition: "成功笔数 / 总笔数", Dimension: "渠道", Aliases: []string{"支付率"}}}
}
func TestMetricCatalog(t *testing.T) {
	q := rateQuery()
	cfg := DataSourceConfig{Driver: DriverSQLite, Verified: []VerifiedQuery{q}}
	if err := cfg.validateMetrics(); err != nil {
		t.Fatal(err)
	}
	cfg.Verified = append(cfg.Verified, q)
	if cfg.validateMetrics() == nil {
		t.Fatal("duplicate alias")
	}
	if _, _, err := metricQuestion(cfg.Verified, "支付率"); err == nil {
		t.Fatal("ambiguous")
	}
	for _, ask := range []string{"未知", "近0天支付率", "支付率上周", "今天支付率", "近7天和14天支付率", "近90天支付率", "上个月支付率", "2026-12-11支付率", "支付率同比"} {
		if _, _, err := metricQuestion([]VerifiedQuery{q}, ask); err == nil {
			t.Fatal(ask)
		}
	}
	if _, days, err := metricQuestion([]VerifiedQuery{q}, "近两周支付率"); err != nil || days != 14 {
		t.Fatal(days, err)
	}
	q.Query = "DELETE FROM rates"
	cfg.Verified = []VerifiedQuery{q}
	if cfg.validateMetrics() == nil {
		t.Fatal("write accepted")
	}
}
func TestMetricSeriesIntegrity(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	q := rateQuery()
	res := QueryResult{Columns: []ColumnMeta{{Name: "day"}, {Name: "segment"}, {Name: "numerator"}, {Name: "denominator"}}, Rows: [][]any{{"2026-12-11", "A", 9, 10}, {"2026-12-11", "B", 81, 90}, {"2026-12-12", "A", 1, 10}, {"2026-12-12", "B", 81, 90}}}
	r, err := buildSeries(q, &res, 2, now)
	if err != nil || r.Delta != -8 || r.Points[1].Value != 82 {
		t.Fatal(r, err)
	}
	for _, change := range []func(*QueryResult){
		func(v *QueryResult) { v.Truncated = true }, func(v *QueryResult) { v.MaskedColumns = []string{"segment"} },
		func(v *QueryResult) { v.Rows = v.Rows[:2] }, func(v *QueryResult) { v.Rows = v.Rows[1:] },
		func(v *QueryResult) { v.Rows = append(v.Rows, v.Rows[0]) },
		func(v *QueryResult) { v.Rows = [][]any{{"2026-12-11", "A", 0, 0}, {"2026-12-12", "A", 1, 1}} },
		func(v *QueryResult) {
			v.Rows = [][]any{{"2026-12-11", "A", 1, math.MaxInt64}, {"2026-12-12", "A", 1, 1}}
		},
	} {
		v := res
		change(&v)
		if _, err := buildSeries(q, &v, 2, now); err == nil {
			t.Fatal("unsafe result accepted")
		}
	}
	q.Metric.Kind = "sum"
	q.Metric.Unit = "笔"
	res.Columns = []ColumnMeta{{Name: "day"}, {Name: "segment"}, {Name: "value"}}
	res.Rows = [][]any{{"2026-12-11", "A", 12}, {"2026-12-12", "A", 25}}
	if r, err := buildSeries(q, &res, 2, now); err != nil || r.Delta != 13 {
		t.Fatal(r, err)
	}
}

func TestMixShiftReconcilesWithoutRateChange(t *testing.T) {
	res := QueryResult{Columns: []ColumnMeta{{Name: "day"}, {Name: "segment"}, {Name: "numerator"}, {Name: "denominator"}}, Rows: [][]any{{"2026-12-11", "A", 90, 90}, {"2026-12-11", "B", 5, 10}, {"2026-12-12", "A", 10, 10}, {"2026-12-12", "B", 45, 90}}}
	r, err := buildSeries(rateQuery(), &res, 2, time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC))
	if err != nil || len(r.Contributions) != 2 || r.Delta != -40 {
		t.Fatal(r, err)
	}
	sum := 0.0
	for _, v := range r.Contributions {
		if v.Within != 0 || v.Mix != v.Impact {
			t.Fatal(v)
		}
		sum += v.Impact
	}
	if math.Abs(sum-r.Delta) > 1e-8 || r.Contributions[0].Segment != "A" {
		t.Fatal(r)
	}
}

func TestMetricAlertBoundaries(t *testing.T) {
	r := MetricReport{Points: []MetricPoint{{Numerator: 89, Denominator: 100}, {Numerator: 88, Denominator: 100}}}
	for _, tc := range []struct {
		rule  string
		limit float64
		min   int64
		want  string
	}{
		{"drop", 1, 0, "active"}, {"drop", 1.001, 0, "normal"}, {"rise", 1, 0, "normal"}, {"below", 88, 0, "normal"}, {"below", 89, 100, "active"}, {"above", 87, 101, "insufficient"}, {"above", 87, 100, "active"},
	} {
		a := MetricAlert{Rule: tc.rule, Threshold: tc.limit, MinSamples: tc.min}
		if got := a.evaluate(r); got != tc.want {
			t.Fatalf("%+v got %s", tc, got)
		}
	}
}
