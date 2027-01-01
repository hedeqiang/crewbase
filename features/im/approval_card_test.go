package im_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/alerts"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

// Hold the interim edit until the desktop has already decided.
type delayedApproval struct {
	*imtest.Fake
	started, release, final chan struct{}
}

func (f *delayedApproval) Edit(ctx context.Context, ref im.Ref, m im.Message) error {
	if strings.HasPrefix(m.Title, "待桌面处理") {
		close(f.started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.release:
		}
	} else {
		close(f.final)
	}
	return f.Fake.Edit(ctx, ref, m)
}

func TestApprovalDesktopDecisionOutlastsSlowDeferEdit(t *testing.T) {
	e := imtest.New(t)
	f := &delayedApproval{imtest.NewFake(), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	_, err := im.Start(e.Host.Root(), "fake", im.Config{Channel: "C1", AllowUsers: []string{"u-ada"}}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	ev := f.Events(t)
	done := e.RunTool(e.Agent("Kai"), "deploy")
	req := e.WaitPending(1)[0]
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	card := f.Posts()[0]
	for _, b := range card.Msg.Buttons {
		if b.Label == im.LabelLater {
			ev.Action(context.Background(), im.Action{User: im.User{ID: "u-ada"}, Ref: card.Ref, Value: b.Value})
		}
	}
	imtest.Recv(t, (<-chan struct{})(f.started))
	e.Inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"})
	if exe := imtest.Recv(t, done); exe.Outcome != approval.OutcomeRejected {
		t.Fatal(exe.Outcome)
	}
	select {
	case <-f.final:
		t.Error("final edit raced the interim edit")
	case <-time.After(100 * time.Millisecond):
	}
	close(f.release)
	imtest.Eventually(t, func() bool { return len(f.Edits()) == 2 })
	got := f.Edits()[1].Msg
	if got.Title != "已拒绝 · Kai" || len(got.Buttons) != 0 || !strings.Contains(got.Footer, "desktop") {
		t.Fatalf("last edit: %+v", got)
	}
}

// Simulate an IM post whose receipt comes back after both the user's
// button press and the desktop decision.
type delayedReceipt struct {
	*imtest.Fake
	release chan struct{}
}

func (f *delayedReceipt) Post(ctx context.Context, m im.Message) (im.Ref, error) {
	ref, err := f.Fake.Post(ctx, m)
	<-f.release
	return ref, err
}

func TestApprovalCardUsesRecordedWinner(t *testing.T) {
	e := imtest.New(t)
	f := &delayedReceipt{imtest.NewFake(), make(chan struct{})}
	release := sync.OnceFunc(func() { close(f.release) })
	defer release()
	_, err := im.Start(e.Host.Root(), "fake", im.Config{Channel: "C1", AllowUsers: []string{"u-ada"}}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	ev := f.Events(t)
	done := e.RunTool(e.Agent("Kai"), "deploy")
	req := e.WaitPending(1)[0]
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	card := f.Posts()[0]
	press := im.Action{User: im.User{ID: "u-ada"}, Ref: card.Ref, Value: card.Msg.Buttons[0].Value}
	if card.Msg.Buttons[0].Label != im.LabelAllow || !strings.Contains(ev.Action(context.Background(), press), "已提交批准") {
		t.Fatal("expected the IM click to reach the responder")
	}
	e.Inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"})
	if exe := imtest.Recv(t, done); exe.Outcome != approval.OutcomeRejected {
		t.Fatal(exe.Outcome)
	}
	release()
	imtest.Eventually(t, func() bool { return len(f.Edits()) == 1 })
	if got := f.Edits()[0].Msg; got.Title != "已拒绝 · Kai" || !strings.Contains(got.Footer, "desktop") || len(got.Buttons) != 0 {
		t.Fatalf("expected desktop decision, got %+v", got)
	}
}

func TestFeishuMembersCannotClaimApproverCard(t *testing.T) {
	e := imtest.New(t)
	f := imtest.NewFake()
	_, err := im.Start(e.Host.Root(), "feishu", im.Config{
		Channel: "one", AllowUsers: []string{"reader", "reviewer", "other"},
		ChatUsers: map[string][]string{"one": {"reader", "reviewer"}, "two": {"other"}},
		Approvers: []string{"reviewer", "other", "outsider"},
	}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	ev := f.Events(t)
	done := e.RunTool(e.Agent("Kai"), "deploy")
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	card := f.Posts()[0]
	click := im.Action{Ref: card.Ref, Value: card.Msg.Buttons[0].Value}
	for _, id := range []string{"reader", "other", "outsider"} {
		click.User.ID = id
		if !strings.Contains(ev.Action(t.Context(), click), "没有权限") {
			t.Fatal(id)
		}
	}
	click.User.ID = "reviewer"
	if !strings.Contains(ev.Action(t.Context(), click), "已提交批准") || imtest.Recv(t, done).Outcome != approval.OutcomeAllowedOnce {
		t.Fatal("approver blocked")
	}
}

func TestRetiredCardCannotDecidePendingDesktopRequest(t *testing.T) {
	e := imtest.New(t)
	f, g := start(t, e, nil)
	done := e.RunTool(e.Agent("Kai"), "deploy")
	req := e.WaitPending(1)[0]
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	card := f.Posts()[0]
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	imtest.Eventually(t, func() bool { return g.Status().Pending == 0 })
	click := im.Action{User: im.User{ID: "u-ada"}, Ref: card.Ref, Value: card.Msg.Buttons[0].Value}
	if !strings.Contains(g.Action(t.Context(), click), "停用") {
		t.Fatal("old card still enabled")
	}
	_, next := start(t, e, map[string]any{"allowUsers": []string{"u-ada"}})
	if !strings.Contains(next.Action(t.Context(), click), "已经处理过") {
		t.Fatal("old card claimed on new gateway")
	}
	if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"}) || imtest.Recv(t, done).Outcome != approval.OutcomeRejected {
		t.Fatal("desktop lost request")
	}
}

func TestApprovalReminderRespectsTeam(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	f, _ := start(t, e, map[string]any{"team": agent.DefaultTeam, "approvals": false})
	n := notify.Notification{Kind: notify.KindNeedsYou, Agent: a.ID(), Session: a.Spec().Session, Body: "deploy"}
	e.Notify.Send(t.Context(), n)
	if posts := f.Posts(); len(posts) != 1 || posts[0].Msg.Body != n.Body {
		t.Fatal("notification-only gateway missed its team's reminder")
	}
	if err := a.Update(func(s *agent.Spec) { s.Team = "other" }); err != nil {
		t.Fatal(err)
	}
	e.Notify.Send(t.Context(), n)
	if len(f.Posts()) != 1 {
		t.Fatal("reminder sent outside the agent's team")
	}
}

func TestQueuedApprovalRechecksTeam(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := imtest.New(t)
		if _, err := e.Host.Load(alerts.Plugin, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
		a := e.Agent("Kai")
		f, g := start(t, e, map[string]any{"team": agent.DefaultTeam})
		// Use up the initial burst so the card queues for three seconds.
		for range 5 {
			if _, err := g.Test(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		before := len(f.Posts())
		done := e.RunTool(a, "deploy")
		req := e.WaitPending(1)[0]
		// The fallback reminder queues two seconds after the card.
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if g.Status().Pending != 1 {
			t.Fatal("card did not queue")
		}
		if err := a.Update(func(s *agent.Spec) { s.Team = "other" }); err != nil {
			t.Fatal(err)
		}
		// Let both the card and the plain-text reminder clear the limiter.
		time.Sleep(8 * time.Second)
		synctest.Wait()
		if got := f.Posts()[before:]; len(got) != 0 {
			t.Errorf("approval sent outside the agent's team: %+v", got)
		}
		if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected}) || imtest.Recv(t, done).Outcome != approval.OutcomeRejected {
			t.Fatal("desktop lost request")
		}
	})
}

func TestIMReviewsStayInOriginRoom(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	if _, err := e.Host.Load(alerts.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	f, g := start(t, e, map[string]any{"defaultAgent": a.ID(), "channel": "A", "ratePerMinute": 6000})
	other := imtest.NewFake()
	if _, err := im.Start(e.Host.Root(), "another", im.Config{Channel: "A", AllowUsers: []string{"u-ada"}}, func(*im.Gateway) (im.Transport, error) { return other, nil }); err != nil {
		t.Fatal(err)
	}
	for i, room := range []string{"A", "B"} {
		g.Message(t.Context(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: room, Direct: true, MessageID: "question", Text: "synthetic"})
		in, ok := a.Claim()
		if !ok {
			t.Fatal("input missing")
		}
		ss, err := e.Agents.Sessions().Get(in.Session)
		if err != nil {
			t.Fatal(err)
		}
		call := tools.Call{Agent: a.ID(), Session: ss, OriginInput: in.ID, Name: "deploy", ID: session.NewID("call"), Args: []byte("{}")}
		done := make(chan tools.Execution, 1)
		go func() { done <- e.Tools.Run(t.Context(), e.Host.Root(), call) }()
		req := e.WaitPending(1)[0]
		imtest.Eventually(t, func() bool { return len(e.Notify.Recent()) == i+1 })
		if !e.Notify.Recent()[i].DesktopOnly {
			t.Fatal("generic alert can escape the room")
		}
		if room == "A" {
			imtest.Eventually(t, func() bool { return len(f.Posts()) == 2 })
			card := f.Posts()[1]
			if card.Ref.Chat != "A" || card.Msg.ReplyTo != "question" || card.Msg.Thread != "question" || len(card.Msg.Buttons) == 0 {
				t.Fatalf("wrong card destination: %+v", card)
			}
			g.Action(t.Context(), im.Action{User: im.User{ID: "u-ada"}, Ref: card.Ref, Value: card.Msg.Buttons[0].Value})
			if imtest.Recv(t, (<-chan tools.Execution)(done)).Outcome != approval.OutcomeAllowedOnce {
				t.Fatal("allowed origin failed")
			}
		} else {
			if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected}) || imtest.Recv(t, (<-chan tools.Execution)(done)).Outcome != approval.OutcomeRejected {
				t.Fatal("desktop fallback failed")
			}
		}
	}
	if len(other.Posts()) != 0 || len(f.Posts()) != 3 {
		t.Fatal("cross-room approval")
	}
}
