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

func TestOneAnswerAndRecheckWhileWaiting(t *testing.T) {
	for _, action := range []string{"delete", "policy", "approve", "disk"} {
		t.Run(action, func(t *testing.T) {
			h := kernel.NewHost(nil)
			defer h.Close()
			svc := NewService(h, time.Second)
			in := NewInbox(nil)
			svc.AddResponder(h.Root(), in)
			store, _ := session.NewStore(h, "")
			ss, _ := store.Create(session.Meta{})
			other, _ := store.Create(session.Meta{})
			req := Request{CallID: "same", Agent: "kai", Tool: "send", Rememberable: true}
			Asked.Listen(h.Root(), func(r Request) {
				if r.Session != ss.ID() {
					t.Error("wrong scope")
					return
				}
				if svc.Ask(t.Context(), other, req).Outcome != OutcomeUnavailable {
					t.Error("duplicate request accepted")
				}
				stale := r
				stale.Asked = r.Asked.Add(-time.Second)
				if in.DecidePending(stale, Decision{Outcome: OutcomeAllowedOnce}) {
					t.Error("stale response accepted")
				}
				switch action {
				case "delete":
					if err := ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true }); err != nil {
						t.Error(err)
					}
				case "policy":
					ss.MustAppend(session.TypeApprovalPolicy, "", PolicyData{Policy: PolicyNever})
				case "disk":
					ss.SetFailAppend(context.Canceled)
				}
				if !in.DecidePending(r, Decision{Outcome: OutcomeAllowedOnce, Remember: true}) || in.Decide(r.CallID, Decision{Outcome: OutcomeRejected}) || len(in.Pending()) != 0 {
					t.Error("answer was not claimed exactly once")
				}
			})
			d := svc.Ask(t.Context(), ss, req)
			if (d.Outcome == OutcomeAllowedOnce) != (action == "approve") || d.Remember != (action == "approve") {
				t.Fatalf("%+v", d)
			}
		})
	}
}
