package alerts_test

import (
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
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
