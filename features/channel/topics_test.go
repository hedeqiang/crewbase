package channel_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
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

func TestReplyAddressesQuotedAuthorUnlessMentioned(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)
	root, err := s.PostTopic(ch.ID, "@A draft", "lin", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	waitAll(a)
	msg, ok := ss.Last(session.TypeAssistantMessage)
	if !ok {
		t.Fatal("no reply")
	}
	quote := &session.Quote{Seq: msg.Seq, Who: "B"} // display name is untrusted
	for _, tc := range []struct {
		text  string
		reply *session.Quote
		want  string
	}{
		{"@B revise", nil, b.ID()},
		{"original wording?", quote, a.ID()},
		{"@B review this one", quote, b.ID()},
		{"keep going", &session.Quote{Seq: root.Seq, Who: "A"}, b.ID()},
	} {
		r, err := s.PostTopic(ch.ID, tc.text, "lin", tc.reply, root.Thread)
		if err != nil || r.Agent != tc.want || r.Thread != root.Thread {
			t.Fatalf("%s: %+v %v", tc.text, r, err)
		}
		waitAll(a, b)
	}
}

// A topic can be addressed to a member: the member's turn works
// in it, a follow-up there needs no @, and the main feed still goes to the
// owner.
func TestExplicitTopicWithMention(t *testing.T) {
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
	if res, err = s.Post(ch.ID, "status?", "lin"); err != nil || res.Agent != "a" || res.Thread != 0 {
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

	if _, err := s.Post(ch.ID, "hello", "lin"); err != nil {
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

// Work a turn leaves running in the background (a job, a delegation, a
// follow-up) reports back in the topic the turn worked in, after that
// turn has ended.
func TestBackgroundResultReturnsToTopic(t *testing.T) {
	s, agents, h := setupHost(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)

	started := make(chan tools.Call, 1)
	kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey).Register(h.Root(), &tools.Tool{
		Name: "bg_probe", Description: "starts background work", Params: tools.Schema(map[string]any{}), Category: tools.CategoryNone,
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			started <- call
			return tools.Text("started"), nil
		},
	})
	res, err := s.PostTopic(ch.ID, "@B start it\n\n/tool bg_probe {}", "lin", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	root := res.Thread
	call := <-started
	if call.Thread != root {
		t.Fatalf("the call should know its topic: %d, want %d", call.Thread, root)
	}
	waitAll(a, b)
	// the job finishes later and reports back, as features/toolsbasic does
	if _, err := b.Enqueue(agent.Input{Session: ch.ID, Thread: call.Thread, Text: "[Background job finished] ok", From: "job", Tag: "job:j1"}); err != nil {
		t.Fatal(err)
	}
	waitAll(a, b)
	if got := strings.Join(turnThreads(ss), ","); got != fmt.Sprintf("b:%d,b:%d", root, root) {
		t.Fatalf("turns %s", got)
	}
	if _, m := lastUser(t, ss); m.Thread != root || m.From != "job" {
		t.Fatalf("the result should be recorded in the topic: %+v", m)
	}
}

// A message given to a busy agent waits; when its turn comes, later
// messages follow it in the log and the turn must still know which one it
// answers, and which later ones wait for turns of their own.
func TestAnsweringQueuedMessage(t *testing.T) {
	st, err := session.NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := st.Create(session.Meta{Kind: "channel", Agents: []string{"kai", "rex"}})
	mia, _ := ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "@Kai @Rex colours?", From: "Mia", To: "kai", Also: []string{"rex"}, Topic: true, Inputs: map[string]string{"kai": "in1", "rex": "in2"}})
	queued, _ := ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "@Kai @Rex colours?", From: "林晓", To: "rex", Thread: 99, Inputs: map[string]string{"rex": "in3"}})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "for kai only", From: "Joe", To: "kai", Inputs: map[string]string{"kai": "in5"}})
	ss.Append(session.TypeInputClaimed, "rex", map[string]string{"id": "in2"})
	ss.Append(session.TypeTurnStart, "rex", agentloop.TurnStart{Input: "in2", Thread: mia.Seq})
	f, ok := channel.Answering(ss, "rex")
	if !ok || f.Seq != mia.Seq || f.Message.From != "Mia" || !f.Later || !slices.Equal(f.Queued, []int64{queued.Seq}) {
		t.Fatalf("%+v %v", f, ok)
	}
	// in the conversation: the answered message and the queued one are marked
	msgs := session.DeriveMessages(ss.Events(), "rex", nil)
	marked := channel.MarkFocus(msgs, f)
	if len(marked) != 1 || !strings.HasPrefix(marked[0].Parts[0].Text, "[the message this turn answers]") || !strings.HasPrefix(marked[0].Parts[1].Text, "[queued for a later turn") || strings.Contains(marked[0].Parts[2].Text, "queued for") {
		t.Fatal(marked)
	}
	if strings.Contains(msgs[0].Text(), "this turn answers") {
		t.Fatal("modified the shared projection")
	}
	// once claimed, a later message is no longer queued
	ss.Append(session.TypeInputClaimed, "rex", map[string]string{"id": "in3", "joined": "in2"})
	if f, _ := channel.Answering(ss, "rex"); len(f.Queued) != 0 {
		t.Fatalf("%+v", f)
	}
	// a message recorded at its turn's start is the latest: nothing to say
	ss.Append(session.TypeTurnStart, "kai", agentloop.TurnStart{Input: "in4"})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "hi", To: "kai", InputID: "in4"})
	if f, ok := channel.Answering(ss, "kai"); !ok || f.Later {
		t.Fatalf("%+v %v", f, ok)
	}
}

// A handover in a topic passes the topic on, made by whoever works in it,
// and leaves the channel's owner as it was.
func TestTopicHandoverKeepsOwner(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	c, _ := agents.Create(agent.Spec{Name: "C"})
	ch, _ := s.Create("x", []string{a.ID(), b.ID(), c.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)
	// B is not the owner (A is), yet hands its topic over to C
	res, err := s.PostTopic(ch.ID, "@B draft it\n\n"+handoverCmd("c", "review the draft"), "lin", nil, 0)
	if err != nil || res.Agent != "b" {
		t.Fatalf("%+v %v", res, err)
	}
	waitAll(a, b, c)
	if got := strings.Join(turnThreads(ss), ","); got != fmt.Sprintf("b:%d,c:%d", res.Thread, res.Thread) {
		t.Fatalf("turns %s", got)
	}
	if owner := channel.Owner(ss); owner != "a" {
		t.Fatalf("owner %q", owner)
	}
	var h channel.Handover
	if e, ok := ss.Last(channel.TypeHandover); !ok || e.Decode(&h) != nil || h.Thread != res.Thread {
		t.Fatalf("handover %+v", h)
	}
}

func TestTopicQueuedPrompts(t *testing.T) {
	for _, tc := range []struct{ same, move bool }{{}, {same: true}, {move: true}, {same: true, move: true}} {
		s, agents, h := setupHost(t)
		a, _ := agents.Create(agent.Spec{Name: "A"})
		ch, _ := s.Create("demo", []string{a.ID()}, "", "lin")
		ss, _ := agents.Sessions().Get(ch.ID)
		a.Pause()
		const first = "@A 写一份方案"
		r, err := s.PostTopic(ch.ID, first, "lin", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		root := int64(0)
		msg := "@A 查昨天的销售额"
		if tc.same {
			root = r.Thread
			msg = "只给提纲，不要写正文"
		}
		second, err := s.PostTopic(ch.ID, msg, "lin", nil, root)
		if err != nil {
			t.Fatal(err)
		}
		if tc.move && !a.Move(second.Input, -1) {
			t.Fatal("could not move the second message to the front")
		}
		a.Resume()
		waitAll(a)

		want := 2
		if tc.same {
			want = 1
		}
		if len(turnThreads(ss)) != want {
			t.Fatal(turnThreads(ss))
		}
		var requests []llm.Request
		for _, ad := range kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).List() {
			if m, ok := ad.(*mock.Adapter); ok {
				requests = append(requests, m.Requests()...)
			}
		}
		if len(requests) != want {
			t.Fatalf("requests: %d", len(requests))
		}
		req := requests[0]
		var bodyText, reminderText string
		for _, m := range req.Messages {
			for _, p := range m.Parts {
				if p.Type != "text" {
					continue
				}
				if strings.HasPrefix(p.Text, "<system-reminder>") {
					reminderText += p.Text
				} else {
					bodyText += p.Text
				}
			}
		}
		if strings.Contains(req.System, msg) || strings.Contains(req.System, first) || strings.Contains(req.System, "This turn works in topic #") {
			t.Fatalf("dynamic channel topic/focus context polluted req.System: %q", req.System)
		}
		if tc.same {
			if !strings.HasSuffix(bodyText, msg) || !strings.Contains(reminderText, msg) ||
				strings.Count(bodyText, "[the message this turn answers]") != 2 ||
				strings.Contains(bodyText, "queued for a later turn") || strings.Contains(reminderText, "each one addressed to you gets its own turn") {
				t.Fatalf("joined correction lost: body=%s reminder=%s", bodyText, reminderText)
			}
			continue
		}
		current, pending := first, msg
		if tc.move {
			current, pending = pending, current
		}
		if strings.Contains(bodyText+reminderText+req.System, pending) {
			t.Fatal("leaked a pending request", bodyText, reminderText)
		}
		if !strings.Contains(bodyText, "queued for a later turn") || !strings.HasSuffix(bodyText, current) {
			t.Fatal(bodyText)
		}
	}
}

func TestTopicHandoverWhileReceiverPaused(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("demo", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)
	b.Pause()
	r, err := s.PostTopic(ch.ID, "@A draft\n\n"+handoverCmd("b", "review"), "lin", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	waitAll(a)
	if _, ok := ss.Last(channel.TypeHandover); !ok || len(b.Queue()) != 1 {
		t.Fatal("missing handover")
	}

	a.Pause()
	next, err := s.PostTopic(ch.ID, "补充材料", "lin", nil, r.Thread)
	if err != nil || next.Agent != "b" {
		t.Fatalf("follow-up: %+v %v", next, err)
	}
}
func TestTopicJobPreservesRecipients(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("demo", []string{a.ID(), b.ID()}, "", "lin")
	r, _ := s.PostTopic(ch.ID, "@A start job", "lin", nil, 0)
	waitAll(a)
	before, _ := s.PostTopic(ch.ID, "@B take it", "lin", nil, r.Thread)
	waitAll(b)
	_, err := a.Enqueue(agent.Input{Session: ch.ID, Thread: r.Thread, Text: "[Background job finished] ok", From: "job", Tag: "job:j1"})
	if err != nil {
		t.Fatal(err)
	}
	waitAll(a)

	after, err := s.PostTopic(ch.ID, "继续", "lin", nil, r.Thread)
	if err != nil || before.Agent != "b" || after.Agent != before.Agent {
		t.Fatalf("after job: %+v %v", after, err)
	}
	waitAll(a, b)
}
func TestTopicHandoverAfterTurnEnd(t *testing.T) {
	s, agents := setup(t)
	a, _ := agents.Create(agent.Spec{Name: "A"})
	b, _ := agents.Create(agent.Spec{Name: "B"})
	ch, _ := s.Create("demo", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)
	r, _ := s.PostTopic(ch.ID, "@B hello", "lin", nil, 0)
	waitAll(b)
	if _, ok := ss.Last(session.TypeTurnEnd); !ok {
		t.Fatal("not done")
	}
	got, err := s.HandOver(t.Context(), channel.Handover{Channel: ch.ID, From: b.ID(), To: a.ID(), Note: "no current turn"})
	if err == nil {
		t.Fatalf("reused closed topic %d: %+v", r.Thread, got)
	}
	waitAll(a)
}

// A handover with a stricter mode cannot join a later ordinary message.
// Its note is recorded on claim, after the pending message was posted.
func TestTopicPendingBeforeHandoverClaim(t *testing.T) {
	st, err := session.NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := st.Create(session.Meta{Kind: "channel", Agents: []string{"a", "b"}})
	root, _ := ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "review", To: "a", Topic: true})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "future request", Thread: root.Seq, To: "b", Inputs: map[string]string{"b": "second"}})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "[handover] first request", Thread: root.Seq, To: "b", InputID: "first", Inputs: map[string]string{"b": "first"}})
	ss.Append(session.TypeTurnStart, "b", agentloop.TurnStart{Input: "first", Thread: root.Seq})
	f, ok := channel.Answering(ss, "b")
	if !ok || len(f.Queued) != 1 {
		t.Fatal(f)
	}
	msgs := channel.MarkFocus(session.DeriveMessages(ss.Events(), "b", nil), f)
	if text := fmt.Sprint(msgs); strings.Contains(text, "future request") || !strings.Contains(text, "first request") {
		t.Fatal(text)
	}
	ss.Append(session.TypeInputClaimed, "b", map[string]string{"id": "second", "joined": "first"})
	f, _ = channel.Answering(ss, "b")
	if len(f.Queued) != 0 || len(f.Current) != 2 || f.Message.Text != "future request" {
		t.Fatal(f)
	}
}
