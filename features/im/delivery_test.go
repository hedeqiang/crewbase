package im_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

type reactionLog chan string

func (r reactionLog) React(_ context.Context, id string, state im.Reaction) error {
	r <- id + ":" + string(state)
	return nil
}

type groupAssistant struct{ a *agent.Agent }

func (p groupAssistant) Assistant() *agent.Agent { return p.a }
func (groupAssistant) Linked(string) bool        { return false }

func TestPrimaryGroupProgress(t *testing.T) {
	e := imtest.New(t)
	root := e.Host.Root()
	a, err := e.Agents.Create(agent.Spec{Name: "Assistant", Primary: true, Owner: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Provide("primary", groupAssistant{a}); err != nil {
		t.Fatal(err)
	}
	tr := &struct {
		*imtest.Fake
		reactionLog
	}{imtest.NewFake(), make(reactionLog, 4)}
	cfg := im.Config{BriefOnly: true, RelayReplies: true, DefaultAgent: e.Agent("Data").ID(),
		Channel: "room", PrimaryGroups: []string{"room"}, AllowChats: []string{"room"},
		AllowUsers: []string{"ada"}, ChatUsers: map[string][]string{"room": {"ada"}}}
	g, err := im.Start(root, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
	if err != nil {
		t.Fatal(err)
	}
	msg := im.Inbound{User: im.User{ID: "ada"}, Chat: "room", MessageID: "ignored", Text: "query"}
	g.Message(t.Context(), msg)
	msg.MessageID, msg.Thread, msg.Direct = "question", "parent", true
	g.Message(t.Context(), msg)
	in, ok := a.Claim()
	if !ok || imtest.Recv(t, tr.reactionLog) != "question:working" {
		t.Fatal("expected progress only on the addressed message")
	}
	e.EndTurn(a, in, "result")
	if got := imtest.Recv(t, tr.reactionLog); got != "question:done" {
		t.Fatal(got)
	}
	if posts := tr.Posts(); len(posts) != 1 || posts[0].Msg.Body != "result" || posts[0].Msg.ReplyTo != "question" || posts[0].Msg.Report {
		t.Fatalf("unexpected group reply: %+v", posts)
	}
}

type failedUpload struct {
	streamMediaTransport
	reactionLog
}

func (s *failedUpload) SendAttachment(_ context.Context, chat, _ string, att im.Attachment) (im.Ref, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentAtt = append(s.sentAtt, att)
	if len(s.sentAtt) == 1 {
		return im.Ref{}, errors.New("receipt lost")
	}
	return im.Ref{Chat: chat, ID: "sent"}, nil
}

func TestDeliveryResumesOnlyUnconfirmedFiles(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	tr := &failedUpload{reactionLog: make(reactionLog, 4)}
	cfg := im.Config{Channel: "room", DefaultAgent: a.ID(), AllowUsers: []string{"ada"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}
	reload := func() *im.Gateway {
		t.Helper()
		p := kernel.Spec{Name: "test-delivery", Apply: func(c *kernel.Context) error {
			_, err := im.Start(c, "fake", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			return err
		}}
		if _, err := e.Host.Load(p, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
		return kernel.Use[*im.Gateway](e.Host.Root(), im.ServicePrefix+"fake")
	}
	g := reload()
	ctx := context.Background()
	g.Message(ctx, im.Inbound{User: im.User{ID: "ada"}, Chat: "room", MessageID: "m", Direct: true, Text: "report"})
	if got := imtest.Recv(t, tr.reactionLog); got != "m:working" {
		t.Fatal(got)
	}
	in, ok := a.Claim()
	if !ok {
		t.Fatal("no input")
	}
	ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(in.Session)
	if err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(a.Workspace(), "report.csv"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("original")
	if _, err = ss.Append(session.TypeTurnStart, a.ID(), map[string]string{"input": in.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{Attachments: []llm.Attachment{{Path: "report.csv"}}}); err != nil {
		t.Fatal(err)
	}
	e.EndTurn(a, in, "")
	imtest.Eventually(t, func() bool { return len(g.DeliveryIssues()) == 1 })
	issue := g.DeliveryIssues()[0]
	if issue.Remaining != 1 || issue.Chat != "room" {
		t.Fatal(issue)
	}
	if !e.Host.Unload("test-delivery") {
		t.Fatal("unload")
	}
	cfg.AllowUsers = []string{"other"}
	g = reload()
	if err := g.RetryDelivery(ctx, issue.ID); err == nil {
		t.Fatal("allowed after permissions changed")
	}
	if !e.Host.Unload("test-delivery") {
		t.Fatal("unload")
	}
	cfg.AllowUsers = []string{"ada"}
	g = reload()
	if len(g.DeliveryIssues()) != 1 {
		t.Fatal("lost delivery after restart")
	}
	write("different")
	if err := g.RetryDelivery(ctx, issue.ID); err == nil {
		t.Fatal("sent a changed file")
	}
	write("original")
	if len(tr.reactionLog) != 0 {
		t.Fatal("marked done before the upload succeeded")
	}
	if err := g.RetryDelivery(ctx, issue.ID); err != nil {
		t.Fatal(err)
	}
	if got := imtest.Recv(t, tr.reactionLog); got != "m:done" {
		t.Fatal(got)
	}
	if len(g.DeliveryIssues()) != 0 || g.RetryDelivery(ctx, issue.ID) == nil {
		t.Fatal("sent twice")
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.sentAtt) != 2 || string(tr.sentAtt[1].Data) != "original" || len(tr.posts) != 1 || len(tr.edits) != 1 || tr.edits[0].Body != "附件已生成。" {
		t.Fatalf("sent %v posts %v edits %v", tr.sentAtt, tr.posts, tr.edits)
	}
}

type lostCardReceipt struct{ streamMediaTransport }

func (tr *lostCardReceipt) Edit(ctx context.Context, ref im.Ref, m im.Message) error {
	_ = tr.streamMediaTransport.Edit(ctx, ref, m)
	return context.DeadlineExceeded
}

func TestFinalCardUnknownOutcomeRequiresDecision(t *testing.T) {
	for _, action := range []string{"retry", "dismiss"} {
		t.Run(action, func(t *testing.T) {
			e := imtest.New(t)
			a := e.Agent("Kai")
			tr := &lostCardReceipt{}
			g, err := im.Start(e.Host.Root(), "test", im.Config{Channel: "room", DefaultAgent: a.ID(), AllowUsers: []string{"ada"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			if err != nil {
				t.Fatal(err)
			}
			g.Message(context.Background(), im.Inbound{User: im.User{ID: "ada"}, Chat: "room", MessageID: "m", Direct: true, Text: "report"})
			in, ok := a.Claim()
			if !ok {
				t.Fatal("no input")
			}
			e.EndTurn(a, in, "final report")
			imtest.Eventually(t, func() bool { return len(g.DeliveryIssues()) == 1 })
			id := g.DeliveryIssues()[0].ID
			tr.mu.Lock()
			posted := len(tr.posts)
			tr.mu.Unlock()
			if posted != 1 {
				t.Fatalf("posted %d messages before confirmation", posted)
			}
			if action == "retry" {
				err = g.RetryDelivery(context.Background(), id)
			} else {
				err = g.DismissDelivery(id)
			}
			if err != nil || len(g.DeliveryIssues()) != 0 || g.RetryDelivery(context.Background(), id) == nil {
				t.Fatal("resolution failed or replayed", err)
			}
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if action == "retry" && (len(tr.posts) != 2 || tr.posts[1].Body != "final report" || tr.posts[1].ReplyTo != "m") {
				t.Fatal(tr.posts)
			}
			if action == "dismiss" && len(tr.posts) != 1 {
				t.Fatal("dismissal sent a message")
			}
		})
	}
}

type deliveryPair struct {
	a       *agent.Agent
	revoked atomic.Bool
}

func (p *deliveryPair) Assistant() *agent.Agent          { return p.a }
func (p *deliveryPair) Linked(string) bool               { return !p.revoked.Load() }
func (p *deliveryPair) Pair(string, string, string) bool { return false }

type unpairOnPost struct {
	*imtest.Fake
	pair     *deliveryPair
	dial     bool
	attempts atomic.Int32
}

func (tr *unpairOnPost) Post(ctx context.Context, m im.Message) (im.Ref, error) {
	if !strings.HasPrefix(m.Body, "x") { // ignore the routing acknowledgement
		return tr.Fake.Post(ctx, m)
	}
	if tr.attempts.Add(1) == 1 {
		tr.pair.revoked.Store(true)
		if tr.dial {
			return im.Ref{}, &net.OpError{Op: "dial", Err: errors.New("connection failed")}
		}
	}
	return tr.Fake.Post(ctx, m)
}

func TestUnpairStopsPrimaryDelivery(t *testing.T) {
	for _, phase := range []string{"next part", "dial retry"} {
		t.Run(phase, func(t *testing.T) {
			e := imtest.New(t)
			a, err := e.Agents.Create(agent.Spec{Name: "Lead", Primary: true, Owner: "owner"})
			if err != nil {
				t.Fatal(err)
			}
			pair := &deliveryPair{a: a}
			if err := e.Host.Root().Provide("primary", pair); err != nil {
				t.Fatal(err)
			}
			tr := &unpairOnPost{Fake: imtest.NewFake(), pair: pair, dial: phase == "dial retry"}
			cfg := im.Config{Channel: "room", AllowUsers: []string{"ada"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}
			t.Cleanup(e.Host.Close)
			g, err := im.Start(e.Host.Root(), "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
			if err != nil {
				t.Fatal(err)
			}
			g.Message(t.Context(), im.Inbound{User: im.User{ID: "ada"}, Chat: "room", Private: true, Direct: true, MessageID: "m", Text: "report"})
			in, ok := a.Claim()
			if !ok {
				t.Fatal("missing private input")
			}
			e.EndTurn(a, in, strings.Repeat("x", im.MaxRelay+2))
			imtest.Eventually(t, func() bool { return tr.attempts.Load() > 1 || len(g.DeliveryIssues()) > 0 })
			if tr.attempts.Load() != 1 {
				t.Fatal("sent after unpairing")
			}
			issues := g.DeliveryIssues()
			if len(issues) != 1 || g.RetryDelivery(t.Context(), issues[0].ID) == nil || tr.attempts.Load() != 1 {
				t.Fatal("unexpected retry", issues)
			}
		})
	}
}

type privateAwareUpload struct {
	streamMediaTransport
	privateSeen []bool
	failOnce    bool
}

func (s *privateAwareUpload) SendAttachment(ctx context.Context, chat, _ string, att im.Attachment) (im.Ref, error) {
	priv, ok := im.PrivateChat(ctx)
	if !ok {
		return im.Ref{}, errors.New("missing private chat context")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.privateSeen = append(s.privateSeen, priv)
	s.sentAtt = append(s.sentAtt, att)
	if s.failOnce && len(s.sentAtt) == 1 {
		return im.Ref{}, errors.New("transient upload error")
	}
	return im.Ref{Chat: chat, ID: "sent"}, nil
}

func TestDeliveryPersistsPrivateChatContextAcrossRestart(t *testing.T) {
	for _, private := range []bool{false, true} {
		t.Run("private="+map[bool]string{false: "false", true: "true"}[private], func(t *testing.T) {
			e := imtest.New(t)
			a := e.Agent("Kai")
			tr := &privateAwareUpload{failOnce: true}
			cfg := im.Config{Channel: "room", DefaultAgent: a.ID(), AllowUsers: []string{"ada"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}
			reload := func() *im.Gateway {
				t.Helper()
				p := kernel.Spec{Name: "test-priv-delivery", Apply: func(c *kernel.Context) error {
					_, err := im.Start(c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
					return err
				}}
				if _, err := e.Host.Load(p, kernel.LoadOptions{}); err != nil {
					t.Fatal(err)
				}
				return kernel.Use[*im.Gateway](e.Host.Root(), im.ServicePrefix+"feishu")
			}
			g := reload()
			// Quote-reply in P2P has Thread != "" so dm=false, exercising binding.private persistence.
			thread := ""
			if private {
				thread = "m_prev"
			}
			g.Message(t.Context(), im.Inbound{User: im.User{ID: "ada"}, Chat: "room", MessageID: "m1", Thread: thread, Private: private, Direct: true, Text: "report"})
			in, ok := a.Claim()
			if !ok {
				t.Fatal("missing input")
			}
			ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(in.Session)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(a.Workspace(), "out.txt"), []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _ = ss.Append(session.TypeTurnStart, a.ID(), map[string]string{"input": in.ID})
			_, _ = ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{Attachments: []llm.Attachment{{Path: "out.txt"}}})
			e.EndTurn(a, in, "done")
			imtest.Eventually(t, func() bool { return len(g.DeliveryIssues()) == 1 })
			issue := g.DeliveryIssues()[0]

			if !e.Host.Unload("test-priv-delivery") {
				t.Fatal("unload")
			}
			g = reload()
			if err := g.RetryDelivery(t.Context(), issue.ID); err != nil {
				t.Fatal(err)
			}
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if len(tr.posts) != 1 || tr.posts[0].Private != private {
				t.Fatalf("post private = %v, want %v", tr.posts, private)
			}
			if len(tr.privateSeen) != 2 || tr.privateSeen[0] != private || tr.privateSeen[1] != private {
				t.Fatalf("attachment private flags = %v, want [%v %v]", tr.privateSeen, private, private)
			}
		})
	}
}
