package teams

import (
	"testing"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type fakePeople map[string]string // device → host role

func (f fakePeople) MemberIDOf(dev string) string { return "m-" + dev }
func (f fakePeople) HostRoleOf(dev string) string { return f[dev] }

func TestEventFilterFailsClosedAndSkipsUnscopedEvents(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	if err := h.Root().Provide("members", people(fakePeople{"bob": "member", "ann": "admin"})); err != nil {
		t.Fatal(err)
	}
	s := &Service{c: h.Root(), items: map[string]*Team{
		"pub":    {ID: "pub", Visibility: Public},
		"secret": {ID: "secret", Visibility: Private},
	}}
	cases := []struct {
		e              gateway.Event
		bob, ann, host bool
	}{
		// unscoped events reach everyone without resolving them
		{gateway.Event{Type: "models.changed"}, true, true, true},
		// admin-only types
		{gateway.Event{Type: "members.changed"}, false, true, true},
		{gateway.Event{Type: "devices.changed"}, false, true, true},
		{gateway.Event{Type: "computer.state"}, false, true, true},
		// unreadable scope: admins only
		{gateway.Event{Type: "x", Malformed: true}, false, true, true},
		{gateway.Event{Type: "x", Keys: gateway.EventKeys{Team: "secret"}}, false, true, true},
		{gateway.Event{Type: "x", Keys: gateway.EventKeys{Team: "pub"}}, true, true, true},
		// unknown / deleted agent or session fails closed (admins only)
		{gateway.Event{Type: "agent.status", Keys: gateway.EventKeys{Agent: "gone"}}, false, true, true},
		{gateway.Event{Type: "agent.updated", Keys: gateway.EventKeys{ID: "gone"}}, false, true, true},
		{gateway.Event{Type: "agent.updated"}, false, true, true},
		{gateway.Event{Type: "session.event", Keys: gateway.EventKeys{Session: "gone"}}, false, true, true},
		{gateway.Event{Type: "channel.owner", Keys: gateway.EventKeys{Channel: "gone"}}, false, true, true},
		{gateway.Event{Type: "board.changed", Keys: gateway.EventKeys{Root: "gone"}}, false, true, true},
		// agent.deleted obeys team, personal chat owner, or fails closed when unscoped
		{gateway.Event{Type: "agent.deleted", Keys: gateway.EventKeys{ID: "gone"}}, false, true, true},
		{gateway.Event{Type: "agent.deleted", Keys: gateway.EventKeys{ID: "gone", Team: "secret"}}, false, true, true},
		{gateway.Event{Type: "agent.deleted", Keys: gateway.EventKeys{ID: "gone", Team: "pub"}}, true, true, true},
		{gateway.Event{Type: "agent.deleted", Keys: gateway.EventKeys{ID: "chat-bob"}, Data: map[string]string{"id": "chat-bob", "owner": "m-bob"}}, true, false, false},
		// unscoped achievement.unlocked / git.changed fail closed to admins only
		{gateway.Event{Type: "achievement.unlocked"}, false, true, true},
		{gateway.Event{Type: "achievement.unlocked", Keys: gateway.EventKeys{Agent: "gone"}}, false, true, true},
		{gateway.Event{Type: "git.changed"}, false, true, true},
		{gateway.Event{Type: "git.changed", Keys: gateway.EventKeys{Agent: "gone"}}, false, true, true},
		{gateway.Event{Type: "git.changed", Keys: gateway.EventKeys{Session: "gone"}}, false, true, true},
	}
	for _, c := range cases {
		for dev, want := range map[string]bool{"bob": c.bob, "ann": c.ann, "": c.host} {
			if got := s.eventVisible(dev, &c.e); got != want {
				t.Errorf("%+v for %q: got %v want %v", c.e, dev, got, want)
			}
		}
	}
}
