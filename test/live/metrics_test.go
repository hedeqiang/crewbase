//go:build live

package live

import (
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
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
	if _, err := e.Host.Load(audit.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": dir}}); err != nil {
		t.Fatal(err)
	}
	log := kernel.Use[*audit.Service](e.Host.Root(), audit.ServiceKey)
	s, err := datasources.NewService(dir, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := datasources.VerifiedQuery{Question: "合成支付成功率", Query: "SELECT day,segment,numerator,denominator FROM sample", Metric: &datasources.Metric{Name: "合成支付成功率", Aliases: []string{"支付率"}, Owner: "private-owner", Definition: "成功笔数除以总笔数", Kind: "rate", Unit: "%", Dimension: "渠道"}}
	q.Brief = &brief.Target{Metric: q.Metric.Name, Chat: "oc_bound", Gateway: "feishu"}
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
	for _, prefix := range []string{"datasource/query", "datasource/metric"} {
		records, err := log.Log().Query(time.Time{}, time.Time{}, prefix, 0)
		if err != nil || len(records) != 1 || !strings.Contains(string(records[0].Data), r.Evidence) {
			t.Fatal("missing evidence", prefix, err)
		}
		if prefix == "datasource/metric" && (!strings.Contains(string(records[0].Data), r.Revision) || strings.Contains(string(records[0].Data), "mobile")) {
			t.Fatal("invalid metric audit")
		}
	}
	t.Logf("%s days=%d latest=%.2f delta=%.2f %s", r.Model, len(r.Points), r.Points[13].Value, r.Delta, r.Advice)
	if len(r.Contributions) != 2 || r.Contributions[0].Segment != "mobile" || math.Abs(r.Contributions[0].Impact+10) > 1e-8 {
		t.Fatal("unexpected ranking")
	}
	if err := e.Host.Root().Provide(datasources.ServiceKey, s); err != nil {
		t.Fatal(err)
	}
	f := imtest.NewFake()
	g, err := im.Start(e.Host.Root(), "feishu", im.Config{BriefOnly: true, Channel: "oc_bound", AllowChats: []string{"oc_bound", "oc_other"}, AllowUsers: []string{"user"}, DefaultAgent: a.ID(), StateDir: t.TempDir(), RelayReplies: true}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	msg := im.Inbound{Chat: "oc_other", Direct: true, User: im.User{ID: "user"}, MessageID: "1", Text: "问数 近14天支付率为什么下降？"}
	g.Message(t.Context(), msg)
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	if f.Posts()[0].Msg.Body != brief.ErrScope.Error() {
		t.Fatal("wrong chat")
	}
	msg.Chat = "oc_bound"
	g.Message(t.Context(), msg)
	req := e.WaitPending(1)[0]
	if !req.DesktopOnly || !strings.Contains(req.Preview, "mobile") || !strings.Contains(req.Preview, "近 14 天") || !strings.Contains(req.Preview, r.Revision) || strings.Contains(req.Preview, "private-owner") {
		t.Fatal("invalid private preview")
	}
	if !e.Inbox.Decide(req.CallID, approval.Decision{By: "desktop", Outcome: approval.OutcomeAllowedOnce}) {
		t.Fatal("approval missing")
	}
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 3 })
	if f.Posts()[2].Msg.Body != req.Preview {
		t.Fatal("preview mismatch")
	}
	v.Agents = []string{"other"}
	if _, err := s.Update(v.ID, datasources.SaveRequest{DataSourceConfig: v.DataSourceConfig}); err != nil {
		t.Fatal(err)
	}
	if _, err := ask("支付率"); err == nil {
		t.Fatal("revocation ignored")
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 2 || strings.Contains(obs.prompts[0], "private-owner") || strings.Contains(obs.prompts[0], "SELECT") {
		t.Fatal("unexpected prompt")
	}
}

func TestLocalMetricWatch(t *testing.T) {
	e, a, obs := localAgent(t)
	root := e.Host.Root()
	dir := t.TempDir()
	path := filepath.Join(dir, "watch.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE demo(day TEXT,segment TEXT,numerator INT,denominator INT);
 INSERT INTO demo VALUES ('2026-12-10','mobile',90,100),('2026-12-11','mobile',75,100),('2026-12-12','mobile',70,100),('2026-12-13','mobile',95,100)`); err != nil {
		t.Fatal(err)
	}
	open := func() *datasources.Service {
		s, err := datasources.NewService(dir, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	q := datasources.VerifiedQuery{Question: "成功率", Query: "SELECT day,segment,numerator,denominator FROM demo", Metric: &datasources.Metric{Name: "成功率", Owner: "ops", Definition: "成功笔数除以总笔数", Kind: "rate", Unit: "%", Dimension: "渠道"},
		Alert: &datasources.MetricAlert{Rule: "below", Threshold: 80, Agent: a.ID(), At: "09:00", MinSamples: 100, BriefOnBreach: true},
		Brief: &brief.Target{Metric: "成功率", Gateway: "feishu", Chat: "oc_a"}, BriefSchedule: &brief.Schedule{At: "09:00"}}
	_, err = s.Create(datasources.SaveRequest{DataSourceConfig: datasources.DataSourceConfig{Name: "watch", Driver: datasources.DriverSQLite, URL: path, Agents: []string{a.ID()}, Verified: []datasources.VerifiedQuery{q}}})
	if err != nil {
		t.Fatal(err)
	}
	tick := func(day, hour, want int) {
		now := time.Date(2026, 12, day, hour, 0, 0, 0, time.FixedZone("CST", 8*3600))
		if err := s.CheckMetricAlerts(t.Context(), root, now); err != nil {
			t.Fatal(err)
		}
		if got := len(e.Notify.Recent()); got != want {
			t.Fatalf("day %d notifications %d want %d", day, got, want)
		}
	}
	tick(12, 8, 0)
	tick(12, 9, 1)
	notice := e.Notify.Recent()[0]
	if !notice.DesktopOnly || !strings.Contains(notice.Body, "75.00%") || !strings.Contains(notice.Body, "mobile") || !strings.Contains(notice.Title, "预警") {
		t.Fatal(notice)
	}
	s.Close()
	s = open()
	tick(12, 15, 1)
	tick(13, 9, 1)
	tick(14, 9, 2)
	tick(14, 11, 2)
	if !strings.Contains(e.Notify.Recent()[1].Title, "恢复") {
		t.Fatal("missing recovery")
	}
	for _, day := range []int{12, 14} {
		now := time.Date(2026, 12, day, 2, 0, 0, 0, time.UTC)
		scopes := s.DueBriefs("feishu", a.ID(), now)
		if len(scopes) != 1 {
			t.Fatal("missing schedule")
		}
		draft, err := s.ReadBrief(t.Context(), scopes[0], "synthetic", now)
		if day == 12 && (err != nil || !strings.Contains(draft.Facts, "指标预警")) || day == 14 && err != brief.ErrQuiet {
			t.Fatal("incorrect conditional approval", err)
		}
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 1 {
		t.Fatal("duplicate inference")
	}
	t.Log("one private breach, restart deduplicated, recovery and gated Feishu draft verified")
}
