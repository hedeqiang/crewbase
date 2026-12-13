//go:build live

package live

import (
	"context"
	"database/sql"
	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
)

func TestLocalFeishuAdvice(t *testing.T) {
	_, a, obs := localAgent(t)
	facts, err := brief.Facts("支付成功率", []brief.Day{{Date: "2026-12-11", Success: 180, Total: 200}, {Date: "2026-12-12", Success: 170, Total: 200}}, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	advice, err := brief.Suggest(ctx, obs, a.Spec().Models[0].Model, facts)
	if err != nil || advice == "" {
		t.Fatal(err)
	}
	t.Log(advice)
}

func dailySource(t *testing.T, e *imtest.Env, agent, chat string) (*datasources.Service, datasources.DataSourceView) {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "synthetic.db")
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	today := time.Now().In(time.FixedZone("CST", 8*3600))
	day := func(i int) string { return today.AddDate(0, 0, i).Format(time.DateOnly) }
	if _, err = db.Exec("CREATE TABLE rates(day TEXT,succeeded INT,total INT,owner TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO rates VALUES (?,180,200,'private@example.test'),(?,170,200,'private@example.test')", day(-2), day(-1)); err != nil {
		t.Fatal(err)
	}
	svc, err := datasources.NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Host.Root().Defer(svc.Close)
	if err = e.Host.Root().Provide(datasources.ServiceKey, svc); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Create(datasources.SaveRequest{DataSourceConfig: datasources.DataSourceConfig{Name: "合成样本", Driver: datasources.DriverSQLite, URL: file, Agents: []string{agent}, Verified: []datasources.VerifiedQuery{{Question: "合成支付成功率", Query: "SELECT day,succeeded,total FROM rates", Brief: &brief.Target{Metric: "合成支付成功率", Gateway: "feishu", Chat: chat}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return svc, v
}

func TestLocalFeishuBrief(t *testing.T) {
	e, a, obs := localAgent(t)
	svc, ds := dailySource(t, e, a.ID(), "oc_a")
	f := imtest.NewFake()
	g, err := im.Start(e.Host.Root(), "feishu", im.Config{DefaultAgent: a.ID(), Channel: "oc_other", AllowUsers: []string{"tester"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	ask := func(room, id string) {
		msg := im.Inbound{User: im.User{ID: "tester"}, Chat: room, MessageID: id, Direct: true, Text: "简报 合成支付成功率"}
		g.Message(t.Context(), msg)
		g.Message(t.Context(), msg)
	}
	ask("oc_b", "denied")
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	if f.Posts()[0].Msg.Body != brief.ErrScope.Error() {
		t.Fatal("unexpected scope response")
	}
	for i, id := range []string{"reject", "approve", "revoke"} {
		ask("oc_a", id)
		req := e.WaitPending(1)[0]
		if !req.DesktopOnly || req.Tool != "feishu_brief" || !strings.Contains(req.Preview, "下降 5.00 个百分点") || !strings.Contains(req.Preview, "170/200") || !strings.Contains(req.Preview, "建议核查") || strings.Contains(req.Preview, "private") || req.Rememberable {
			t.Fatal("invalid preview")
		}
		if len(f.Posts()) != 2+i*2 || strings.Contains(f.Posts()[1+i*2].Msg.Body, "170/200") {
			t.Fatal("premature publication")
		}
		outcome := approval.OutcomeAllowedOnce
		if id == "reject" {
			outcome = approval.OutcomeRejected
		}
		if id == "revoke" {
			ds.BlockExternalExport = true
			if _, err = svc.Update(ds.ID, datasources.SaveRequest{DataSourceConfig: ds.DataSourceConfig}); err != nil {
				t.Fatal(err)
			}
		}
		if id == "approve" {
			g.Connected(false, context.DeadlineExceeded)
		}
		if !e.Inbox.Decide(req.CallID, approval.Decision{By: "desktop", Outcome: outcome}) {
			t.Fatal("missing approval")
		}
		if id == "approve" {
			imtest.Eventually(t, func() bool { issues := g.DeliveryIssues(); return len(issues) == 1 && issues[0].Waiting })
			if len(f.Posts()) != 2+i*2 {
				t.Fatal("offline publication")
			}
			g.Connected(true, nil)
			g.Connected(true, nil)
		}
		imtest.Eventually(t, func() bool { return len(f.Posts()) == 3+i*2 })
		got := f.Posts()[2+i*2]
		if got.Msg.ReplyTo != id || got.Msg.Chat != "oc_a" {
			t.Fatal("wrong destination")
		}
		if id == "approve" {
			if got.Msg.Body != req.Preview {
				t.Fatal("preview changed")
			}
			ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(req.Session)
			if err != nil {
				t.Fatal(err)
			}
			imtest.Eventually(t, func() bool {
				for _, ev := range ss.Events() {
					var receipt struct{ CallID, MessageID string }
					if ev.Type == "im/brief_delivered" && ev.Decode(&receipt) == nil && receipt.MessageID == got.Ref.ID && receipt.CallID == req.CallID {
						return true
					}
				}
				return false
			})
		} else if !strings.Contains(got.Msg.Body, "未发送") || strings.Contains(got.Msg.Body, "170/200") {
			t.Fatal("unapproved data")
		}
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 3 || strings.Contains(strings.Join(obs.prompts, ""), "private") {
		t.Fatal("invalid model inputs")
	}
}

func TestLocalFeishuScheduled(t *testing.T) {
	e, a, obs := localAgent(t)
	ds, v := dailySource(t, e, a.ID(), "oc_daily")
	v.Verified[0].BriefSchedule = &brief.Schedule{At: "00:00"}
	if _, err := ds.Update(v.ID, datasources.SaveRequest{DataSourceConfig: v.DataSourceConfig}); err != nil {
		t.Fatal(err)
	}
	f := imtest.NewFake()
	cfg := im.Config{DefaultAgent: a.ID(), Channel: "oc_daily", BriefOnly: true, AllowUsers: []string{"one"}, RelayReplies: true, StateDir: t.TempDir()}
	load := func() *im.Gateway {
		_, err := e.Host.Load(kernel.Spec{Name: "daily", Apply: func(c *kernel.Context) error {
			_, err := im.Start(c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return f, nil })
			return err
		}}, kernel.LoadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return kernel.Use[*im.Gateway](e.Host.Root(), im.ServicePrefix+"feishu")
	}
	g := load()
	req := e.WaitPending(1)[0]
	if !req.DesktopOnly || len(f.Posts()) != 0 || !strings.Contains(req.Summary, "定时简报") || !strings.Contains(req.Preview, "170/200") || req.Rememberable {
		t.Fatal("invalid pending draft")
	}
	if !e.Inbox.Decide(req.CallID, approval.Decision{By: "desktop", Outcome: approval.OutcomeAllowedOnce}) {
		t.Fatal("missing approval")
	}
	imtest.Eventually(t, func() bool {
		return len(g.BriefRuns()) == 1 && g.BriefRuns()[0].State == "delivered" && len(g.DeliveryIssues()) == 0
	})
	post := f.Posts()[0].Msg
	if post.Chat != "oc_daily" || post.ReplyTo != "" || post.Thread != "" || post.Body != req.Preview {
		t.Fatal("wrong scheduled delivery")
	}
	if !e.Host.Unload("daily") {
		t.Fatal("unload")
	}
	g = load()
	imtest.Eventually(t, func() bool { return g.Status().Connected })
	runs := g.BriefRuns()
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(runs) != 1 || runs[0].State != "delivered" || len(obs.prompts) != 1 || len(f.Posts()) != 1 {
		t.Fatal("duplicate firing or missing receipt on restart")
	}
}
