package channel_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
)

// turnThreads lists each agent's turns as agent:thread, in log order.
func turnThreads(ss *session.Session) []string {
	var out []string
	for _, e := range ss.Events() {
		if e.Type == session.TypeTurnStart {
			var t agentloop.TurnStart
			e.Decode(&t)
			out = append(out, fmt.Sprintf("%s:%d", e.Agent, t.Thread))
		}
	}
	return out
}

func lastUser(t *testing.T, ss *session.Session) (session.Event, session.UserMessage) {
	t.Helper()
	for e := range ss.Backward() {
		if e.Type == session.TypeUserMessage {
			var m session.UserMessage
			e.Decode(&m)
			return e, m
		}
	}
	t.Fatal("no user message")
	return session.Event{}, session.UserMessage{}
}

// A message that @mentions a member opens a topic: the member's turn works
// in it, a follow-up there needs no @, and the main feed still goes to the
// owner.
func TestMentionOpensTopic(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)

	res, err := s.PostTopic(ch.ID, "@B check the numbers", "lin", nil, 0)
	if err != nil || res.Agent != "b" || res.Seq == 0 || res.Thread != res.Seq {
		t.Fatalf("%+v %v", res, err)
	}
	root := res.Seq
	if _, m := lastUser(t, ss); !m.Topic || m.Thread != 0 {
		t.Fatalf("root message %+v", m)
	}
	waitAll(a, b)

	// a follow-up in the topic names nobody: it goes to the topic's member
	res, err = s.PostTopic(ch.ID, "and the totals", "lin", nil, root)
	if err != nil || res.Agent != "b" || res.Thread != root {
		t.Fatalf("%+v %v", res, err)
	}
	if _, m := lastUser(t, ss); m.Thread != root || m.Topic {
		t.Fatalf("follow-up %+v", m)
	}
	waitAll(a, b)

	// replying in the topic to b's answer lands in the same topic
	var answer int64
	for e := range ss.Backward() {
		if e.Type == session.TypeAssistantMessage && e.Agent == "b" {
			answer = e.Seq
			break
		}
	}
	if res, err = s.PostTopic(ch.ID, "thanks", "lin", nil, answer); err != nil || res.Thread != root {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b)

	// the main feed: no @, no topic, the owner answers
	if res, err = s.PostTopic(ch.ID, "status?", "lin", nil, 0); err != nil || res.Agent != "a" || res.Thread != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b)

	want := fmt.Sprintf("b:%d,b:%d,b:%d,a:0", root, root, root)
	if got := strings.Join(turnThreads(ss), ","); got != want {
		t.Fatalf("turns %s, want %s", got, want)
	}
	// b reads which messages are in its topic
	msgs := fmt.Sprint(session.DeriveMessages(ss.Events(), "b", agents.Names()))
	if !strings.Contains(msgs, fmt.Sprintf("[opens topic #%d]", root)) || !strings.Contains(msgs, fmt.Sprintf("[in topic #%d]", root)) {
		t.Fatalf("b should see the topic markers: %s", msgs)
	}
	// Post (IM, routines) keeps the flat channel
	if res, err = s.Post(ch.ID, "@B flat", "lin"); err != nil || res.Thread != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b)
}

// A handover made in a topic keeps the work in it, and the receiver is
// who the topic's next message goes to.
func TestHandoverStaysInTopic(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)

	res, err := s.PostTopic(ch.ID, "@A draft it\n\n"+handoverCmd("b", "review the draft"), "lin", nil, 0)
	if err != nil || res.Agent != "a" {
		t.Fatalf("%+v %v", res, err)
	}
	root := res.Thread
	waitAll(a, b)
	if got := strings.Join(turnThreads(ss), ","); got != fmt.Sprintf("a:%d,b:%d", root, root) {
		t.Fatalf("turns %s", got)
	}
	var handed bool
	for _, e := range ss.Events() {
		var m session.UserMessage
		if e.Type == session.TypeUserMessage && e.Decode(&m) == nil && m.To == "b" && m.Thread == root {
			handed = true
		}
	}
	if !handed {
		t.Fatal("the handover should be recorded in the topic")
	}
	if res, err = s.PostTopic(ch.ID, "looks good?", "lin", nil, root); err != nil || res.Agent != "b" {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b)
}

// Replying in a topic to an agent's main-feed answer opens a topic under
// it, addressed to that agent.
func TestTopicUnderAgentReply(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)

	if _, err := s.PostTopic(ch.ID, "hello", "lin", nil, 0); err != nil {
		t.Fatal(err)
	}
	waitAll(a, b)
	var answer int64
	for e := range ss.Backward() {
		if e.Type == session.TypeAssistantMessage {
			answer = e.Seq
			break
		}
	}
	res, err := s.PostTopic(ch.ID, "why?", "lin", nil, answer)
	if err != nil || res.Agent != "a" || res.Thread != answer {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b)
	if _, err := s.PostTopic(ch.ID, "x", "lin", nil, 9999); err == nil {
		t.Fatal("a topic under a missing message")
	}
	if _, err := s.PostTopic(ch.ID, "x", "lin", nil, 1); err == nil {
		t.Fatal("a topic under an event that is not a message")
	}
}
