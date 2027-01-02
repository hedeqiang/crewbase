package teams

import (
	"sync"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/members"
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
		{gateway.Event{Type: "mcp"}, false, true, true},
		{gateway.Event{Type: "mcp.status"}, false, true, true},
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

// B-21: Verify TeamVisible/Update/List/onMember concurrency safety,
// Move rejects Primary/KindChat, and agentAct/sessionAct trace parent chains
// and fail closed when parents are deleted.
func TestTeamsRBACAndConcurrencyRegressions(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	s := &Service{
		c:      h.Root(),
		agents: agents,
		items: map[string]*Team{
			agent.DefaultTeam: {ID: agent.DefaultTeam, Name: "Default", Visibility: Public, People: []Person{{ID: "owner", Role: RoleLead}, {ID: "bob", Role: RoleViewer}}},
			"t-child":         {ID: "t-child", Name: "Child", Visibility: Private, People: []Person{{ID: "owner", Role: RoleLead}, {ID: "bob", Role: RoleMember}}},
		},
	}

	// 1. Move must reject Primary and KindChat.
	primary, err := agents.Create(agent.Spec{Name: "Boss", Primary: true})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := agents.Create(agent.Spec{Name: "DM", Kind: agent.KindChat, Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Move(primary.ID(), "t-child"); err == nil {
		t.Fatal("Move must reject Primary agent")
	}
	if _, err := s.Move(chat.ID(), "t-child"); err == nil {
		t.Fatal("Move must reject KindChat agent")
	}

	// 2. Ephemeral subagent & subagent session must trace parent chain in agentAct/sessionAct.
	parent, err := agents.Create(agent.Spec{Name: "Parent", Team: agent.DefaultTeam})
	if err != nil {
		t.Fatal(err)
	}
	parentSS, _ := parent.Session()
	childAgent, err := agents.Create(agent.Spec{Name: "Sub", Team: "t-child", Ephemeral: true, Parent: parent.ID()})
	if err != nil {
		t.Fatal(err)
	}
	childSS, err := agents.Sessions().Create(session.Meta{Kind: "subagent", Parent: parentSS.ID(), Agents: []string{childAgent.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	bob := Who{ID: "bob", HostRole: "member"}
	// bob is only viewer in DefaultTeam (parent) and member in t-child (child).
	if s.agentAct(bob, childAgent) {
		t.Fatal("agentAct must deny acting on ephemeral child when caller cannot act on parent")
	}
	if s.sessionAct(bob, childSS.ID()) {
		t.Fatal("sessionAct must deny acting on subagent session when caller cannot act on parent session")
	}
	// When parent agent is deleted, AgentVisible and agentAct must fail closed for non-admins.
	if err := agents.Delete(parent.ID()); err != nil {
		t.Fatal(err)
	}
	if s.AgentVisible(bob, childAgent) {
		t.Fatal("AgentVisible must fail closed for non-admin when ephemeral parent is deleted")
	}
	if s.agentAct(bob, childAgent) {
		t.Fatal("agentAct must fail closed for non-admin when ephemeral parent is deleted")
	}

	// 3. Concurrent TeamVisible, Update, List, and onMember("removed") must be race-free.
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = s.TeamVisible(bob, "t-child")
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 50 {
			vis := Private
			if i%2 == 0 {
				vis = Public
			}
			_, _ = s.Update("t-child", Input{Visibility: vis})
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			for _, v := range s.List() {
				for _, p := range v.People {
					_ = p.ID
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			s.onMember(members.Event{Kind: "added", Member: members.Member{ID: "temp-user", Role: "member"}})
			s.onMember(members.Event{Kind: "removed", Member: members.Member{ID: "temp-user", Role: "member"}})
		}
	}()
	wg.Wait()
}
