package approval

import (
	"context"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// A client that answers the moment it sees approval/asked (an IM button, a
// script) must find the request pending: the inbox is ready before the
// question is announced.
func TestInboxDecideOnAskedEvent(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	svc := NewService(h, 5*time.Second)
	in := NewInbox(nil)
	svc.AddResponder(h.Root(), in)

	decided := make(chan bool, 1)
	Asked.Listen(h.Root(), func(r Request) {
		decided <- in.Decide(r.CallID, Decision{Outcome: OutcomeAllowedOnce})
	})

	st, err := session.NewStore(h, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		id := "c" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		got := svc.Ask(context.Background(), ss, Request{CallID: id, Agent: "kai", Tool: "bash", Category: "exec"})
		if ok := <-decided; !ok {
			t.Fatalf("call %d: Decide on approval/asked found nothing pending", i)
		}
		if got.Outcome != OutcomeAllowedOnce {
			t.Fatalf("call %d: %+v", i, got)
		}
	}
	if p := in.Pending(); len(p) != 0 {
		t.Fatalf("inbox not emptied: %+v", p)
	}
}
