package im_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

type briefDB struct {
	revoked atomic.Bool
	queries atomic.Int32
}

func (db *briefDB) ReadBrief(_ context.Context, s brief.Scope, _ string, _ time.Time) (brief.Draft, error) {
	db.queries.Add(1)
	s.Version = "version-1"
	return brief.Draft{Scope: s, Facts: "reviewed counts", Evidence: "test"}, nil
}
func (db *briefDB) BriefAllowed(s brief.Scope) bool {
	return s.Version == "version-1" && !db.revoked.Load()
}

type briefModel struct{ llm.Adapter }

func (briefModel) ID() string   { return "local" }
func (briefModel) Kind() string { return "local" }
func (briefModel) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "A")}, nil
}

type briefFailure struct {
	*imtest.Fake
	reactionLog
	attempts atomic.Int32
}

func (f *briefFailure) Post(ctx context.Context, m im.Message) (im.Ref, error) {
	if strings.Contains(m.Body, "reviewed counts") && f.attempts.Add(1) == 1 {
		return im.Ref{}, errors.New("no receipt")
	}
	return f.Fake.Post(ctx, m)
}

func TestBriefRetryRechecksAccessAfterRestart(t *testing.T) {
	testBriefRecovery(t, false)
}
func TestOfflineBriefResumesOnceAfterRestart(t *testing.T) {
	testBriefRecovery(t, true)
}
func testBriefRecovery(t *testing.T, offline bool) {
	e := imtest.New(t)
	root := e.Host.Root()
	if _, err := e.Host.Load(llm.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := kernel.Use[*llm.Registry](root, llm.ServiceKey).Register(root, briefModel{}); err != nil {
		t.Fatal(err)
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "local", Model: "test"}}})
	if err != nil {
		t.Fatal(err)
	}
	db := &briefDB{}
	if err := root.Provide("datasources", db); err != nil {
		t.Fatal(err)
	}
	tr := &briefFailure{Fake: imtest.NewFake(), reactionLog: make(reactionLog, 4)}
	cfg := im.Config{DefaultAgent: a.ID(), AllowUsers: []string{"ada"}, StateDir: t.TempDir(), RelayReplies: true, Channel: "oc_elsewhere"}
	load := func() *im.Gateway {
		t.Helper()
		spec := kernel.Spec{Name: "brief-test", Apply: func(c *kernel.Context) error {
			_, err := im.Start(c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			return err
		}}
		if _, err := e.Host.Load(spec, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
		return kernel.Use[*im.Gateway](root, im.ServicePrefix+"feishu")
	}
	g := load()
	imtest.Eventually(t, func() bool { return g.Status().Connected })
	msg := im.Inbound{User: im.User{ID: "ada"}, Chat: "oc_here", MessageID: "question", Direct: true, Text: "/brief success"}
	g.Message(t.Context(), msg)
	req := e.WaitPending(1)[0]
	if got := imtest.Recv(t, tr.reactionLog); got != "question:working" {
		t.Fatal(got)
	}
	if offline {
		g.Connected(false, errors.New("offline"))
	}
	if !e.Inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce, By: "desktop"}) {
		t.Fatal("no approval")
	}
	wait := func(waiting bool) {
		imtest.Eventually(t, func() bool {
			issues := g.DeliveryIssues()
			return len(issues) == 1 && issues[0].Waiting == waiting
		})
	}
	wait(offline)
	if offline && tr.attempts.Load() != 0 {
		t.Fatal("wrote while disconnected")
	}
	if len(tr.Posts()) != 1 || tr.Posts()[0].Msg.Chat != msg.Chat {
		t.Fatal("unexpected public preview")
	}
	if !e.Host.Unload("brief-test") {
		t.Fatal("unload")
	}
	g = load()
	imtest.Eventually(t, func() bool { return g.Status().Connected })
	// The first attempted write loses its response. Subsequent reconnects
	// must leave that ambiguous job alone.
	wait(false)
	if tr.attempts.Load() != 1 || g.DeliveryIssues()[0].Reason != "unconfirmed" {
		t.Fatal("expected exactly one write attempt")
	}
	g.Connected(false, errors.New("offline"))
	g.Connected(true, nil)
	g.Message(t.Context(), msg)
	db.revoked.Store(true)
	if !errors.Is(g.RetryDelivery(t.Context(), req.CallID), brief.ErrScope) || tr.attempts.Load() != 1 {
		t.Fatal("revocation bypassed")
	}
	db.revoked.Store(false)
	if len(tr.reactionLog) != 0 {
		t.Fatal("unexpected reaction before confirmed delivery")
	}
	if err := g.RetryDelivery(t.Context(), req.CallID); err != nil {
		t.Fatal(err)
	}
	if got := imtest.Recv(t, tr.reactionLog); got != "question:done" {
		t.Fatal(got)
	}
	posts := tr.Posts()
	if len(posts) != 2 || posts[0].Msg.Report || !posts[1].Msg.Report || posts[1].Msg.RequestID != req.CallID || posts[1].Msg.Body != req.Preview || posts[1].Msg.ReplyTo != msg.MessageID || db.queries.Load() != 1 || len(g.DeliveryIssues()) != 0 {
		t.Fatal("did not resume only the approved draft")
	}
}

func TestBriefOnlyGatewayLimitsTraffic(t *testing.T) {
	e := imtest.New(t)
	f, g := start(t, e, map[string]any{"allowChats": []string{"C1", "C2"}, "briefOnly": true, "defaultAgent": "kai"})
	kai := e.Agent("Kai")
	for _, room := range []string{"C1", "C2", "C3"} {
		g.Message(t.Context(), im.Inbound{Chat: room, User: im.User{ID: "u-ada"}, MessageID: "m", Text: "@kai ordinary message", Direct: true})
	}
	if len(kai.Queue()) != 0 || len(f.Posts()) != 0 || g.Status().Approvals {
		t.Fatal("unexpected agent turn, post or approval")
	}
	if _, err := g.Post(t.Context(), im.Message{Chat: "C3", Body: "out of scope"}); err == nil {
		t.Fatal("unlisted destination")
	}
	if err := g.Edit(t.Context(), im.Ref{Chat: "C3", ID: "m"}, im.Message{Body: "out of scope"}); err == nil {
		t.Fatal("unlisted edit")
	}
	if _, err := g.Post(t.Context(), im.Message{Chat: "C2", Body: "allowed"}); err != nil {
		t.Fatal(err)
	}
}
