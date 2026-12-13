//go:build live

package live

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/features/datasources"
)

func TestLocalMetricAsk(t *testing.T) {
	e, a, obs := localAgent(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sample(day TEXT,segment TEXT,numerator INT,denominator INT);
 WITH RECURSIVE periods(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM periods WHERE i<30)
 INSERT INTO sample SELECT date('now','+8 hours','-'||i||' days'),'mobile',CASE WHEN i=1 THEN 50 ELSE 60 END,75 FROM periods
 UNION ALL SELECT date('now','+8 hours','-'||i||' days'),'web',25,25 FROM periods`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := datasources.NewService(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := datasources.VerifiedQuery{Question: "合成支付成功率", Query: "SELECT day,segment,numerator,denominator FROM sample", Metric: &datasources.Metric{Name: "合成支付成功率", Aliases: []string{"支付率"}, Owner: "private-owner", Definition: "成功笔数除以总笔数", Kind: "rate", Unit: "%", Dimension: "渠道"}}
	v, err := s.Create(datasources.SaveRequest{DataSourceConfig: datasources.DataSourceConfig{Name: "sample", Driver: datasources.DriverSQLite, URL: path, Agents: []string{a.ID()}, Verified: []datasources.VerifiedQuery{q}}})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(question string) (datasources.MetricReport, error) {
		return s.AskMetric(t.Context(), e.Host.Root(), v.ID, a.ID(), question)
	}
	r, err := ask("近14天支付率为什么下降？")
	if err != nil || r.Evidence == "" || r.Revision == "" || len(r.Points) != 14 || r.Points[13].Value != 75 || r.Delta != -10 || r.Model == "" || r.Advice == "" {
		t.Fatalf("%+v %v", r, err)
	}
	t.Logf("%s days=%d latest=%.2f delta=%.2f %s", r.Model, len(r.Points), r.Points[13].Value, r.Delta, r.Advice)
	v.Agents = []string{"other"}
	if _, err := s.Update(v.ID, datasources.SaveRequest{DataSourceConfig: v.DataSourceConfig}); err != nil {
		t.Fatal(err)
	}
	if _, err := ask("支付率"); err == nil {
		t.Fatal("revocation ignored")
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 1 || strings.Contains(obs.prompts[0], "private-owner") || strings.Contains(obs.prompts[0], "SELECT") {
		t.Fatal("unexpected prompt")
	}
}
