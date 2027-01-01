package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/features/alerts"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestApprovalStatusFollowsOnlyActiveTurn(t *testing.T) {
	e := imtest.New(t)
	if _, err := e.Host.Load(alerts.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	a := e.Agent("Reports")
	c := e.Host.Root()
	check := func(want agent.Status) {
		t.Helper()
		if st, detail := a.Status(); st != want {
			t.Fatal("status", st, detail, "expected", want)
		}
	}
	req := approval.Request{Agent: a.ID(), Session: "report", Tool: "feishu_brief", CallID: "standalone", DesktopOnly: true}
	approval.Asked.Emit(c, req)
	approval.Decided.Emit(c, approval.DecidedData{Agent: a.ID(), Session: req.Session, CallID: req.CallID})
	check(agent.StatusIdle)
	in, err := a.Enqueue(agent.Input{Text: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Claim(); !ok {
		t.Fatal("claim")
	}
	a.SetStatus(agent.StatusRunning, "")
	approval.Asked.Emit(c, req)
	check(agent.StatusRunning)
	req = approval.Request{Agent: a.ID(), Session: in.Session, CallID: "action"}
	approval.Asked.Emit(c, req)
	check(agent.StatusWaiting)
	d := approval.DecidedData{Agent: a.ID(), Session: in.Session, CallID: "action"}
	approval.Decided.Emit(c, d)
	check(agent.StatusRunning)
	approval.Asked.Emit(c, req)
	a.SetCurrent("", nil)
	a.SetStatus(agent.StatusIdle, "")
	approval.Decided.Emit(c, d)
	check(agent.StatusIdle)
}

type blockingChannel struct {
	started  chan struct{}
	canceled chan struct{}
}

func (b *blockingChannel) Name() string { return "blocking-test" }
func (b *blockingChannel) Send(ctx context.Context, _ notify.Notification) error {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	select {
	case b.canceled <- struct{}{}:
	default:
	}
	return ctx.Err()
}

func TestAlertsWorkerCancelsOnPluginUnload(t *testing.T) {
	e := imtest.New(t)
	if _, err := e.Host.Load(alerts.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	ns := kernel.Use[*notify.Service](e.Host.Root(), notify.ServiceKey)
	ch := &blockingChannel{started: make(chan struct{}, 1), canceled: make(chan struct{}, 1)}
	ns.AddChannel(e.Host.Root(), ch)

	a := e.Agent("AlertsWorker")
	agentloop.TurnEnded.Emit(e.Host.Root(), agentloop.TurnEndEvent{
		Agent:   a.ID(),
		Session: "s1",
		Status:  "failed",
		Error:   "boom",
	})

	select {
	case <-ch.started:
	case <-time.After(2 * time.Second):
		t.Fatal("alert worker did not dispatch notification")
	}

	start := time.Now()
	if !e.Host.Unload(alerts.Plugin.Name) {
		t.Fatal("failed to unload alerts plugin")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("unload took %v, expected prompt cancellation", took)
	}
	select {
	case <-ch.canceled:
	case <-time.After(time.Second):
		t.Fatal("in-flight notify.Send context was not cancelled on alerts unload")
	}
}
