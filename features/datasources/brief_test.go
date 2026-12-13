package datasources

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
)

func TestBriefQueryBoundaries(t *testing.T) {
	root := t.TempDir()
	s, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	file := filepath.Join(root, "report.db")
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE rates(day TEXT,succeeded INT,total INT,owner TEXT); INSERT INTO rates VALUES ('2026-12-11',180,200,'private'),('2026-12-12',170,200,'private')"); err != nil {
		t.Fatal(err)
	}
	target := brief.Target{Metric: "支付成功率", Gateway: "team", Chat: "oc_room"}
	scope := brief.Scope{Target: target, Agent: "kai"}
	const query = "SELECT day,succeeded,total FROM rates"
	create := func(q string) DataSourceView {
		v, err := s.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "daily", Driver: DriverSQLite, URL: file, Agents: []string{"kai"}, Verified: []VerifiedQuery{{Brief: &target, Question: "支付成功率", Query: q}}}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := create(query)
	read := func(scope brief.Scope, want error) brief.Draft {
		t.Helper()
		d, err := s.ReadBrief(context.Background(), scope, "session", time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		if err != want {
			t.Fatalf("got %v; want %v", err, want)
		}
		return d
	}
	d := read(scope, nil)
	if !strings.Contains(d.Facts, "下降 5.00") || strings.Contains(d.Facts, "private") || d.Evidence == "" || !s.BriefAllowed(d.Scope) {
		t.Fatal(d)
	}
	bad := scope
	bad.Agent = "other"
	read(bad, brief.ErrScope)
	bad = scope
	bad.Chat = "oc_other"
	read(bad, brief.ErrScope)
	bad = scope
	bad.Gateway = "other"
	read(bad, brief.ErrScope)
	update := func(query string, block bool) {
		c := v.DataSourceConfig
		c.BlockExternalExport = block
		c.Verified = []VerifiedQuery{{Question: "支付成功率", Brief: &target, Query: query}}
		if _, err = s.Update(v.ID, SaveRequest{DataSourceConfig: c}); err != nil {
			t.Fatal(err)
		}
	}
	update(query, true)
	if s.BriefAllowed(d.Scope) {
		t.Fatal("revoked export still allowed")
	}
	read(scope, brief.ErrScope)
	update("DELETE FROM rates", false)
	read(scope, brief.ErrQuery)
	update("SELECT * FROM rates", false)
	read(scope, brief.ErrData)
	update(query, false)
	read(scope, nil)
	create(query)
	read(scope, brief.ErrScope)
}

func TestDailyScopeRevokedByDisablingSchedule(t *testing.T) {
	s, err := NewService(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := VerifiedQuery{Brief: &brief.Target{Gateway: "daily", Chat: "oc_one", Metric: "合成支付成功率"}, Question: "rate", Query: "SELECT 1", BriefSchedule: &brief.Schedule{At: "09:00"}}
	cfg := DataSourceConfig{Name: "sample", Driver: DriverSQLite, URL: filepath.Join(t.TempDir(), "daily.db"), Agents: []string{"kai"}, Verified: []VerifiedQuery{q}}
	v, err := s.Create(SaveRequest{DataSourceConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	scopes := s.DueBriefs("daily", "kai", now)
	if len(scopes) != 1 || !s.BriefAllowed(scopes[0]) || len(s.DueBriefs("daily", "other", now))+len(s.DueBriefs("wrong", "kai", now))+len(s.DueBriefs("daily", "kai", now.Add(-time.Minute))) != 0 {
		t.Fatal("invalid schedule scope")
	}
	q.BriefSchedule = nil
	cfg.Verified = []VerifiedQuery{q}
	if _, err = s.Update(v.ID, SaveRequest{DataSourceConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	if s.BriefAllowed(scopes[0]) || len(s.DueBriefs("daily", "kai", now)) != 0 {
		t.Fatal("old schedule authorized")
	}
	q.BriefSchedule = &brief.Schedule{At: "24:00"}
	if _, err = s.AddVerified(v.ID, q); err == nil {
		t.Fatal("invalid time")
	}
}
