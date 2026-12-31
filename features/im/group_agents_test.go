package im_test

import (
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
)

func TestGroupAgentRouting(t *testing.T) {
	e := imtest.New(t)
	kai, ivy := e.Agent("Kai"), e.Agent("Ivy")
	f, g := start(t, e, map[string]any{
		"defaultAgent": kai.ID(), "relayReplies": true, "ratePerMinute": 60000,
		"chatAgents": map[string]any{
			"A": map[string]any{"defaultAgent": ivy.ID(), "allowed": []string{ivy.ID()}},
			"B": map[string]any{"allowed": []string{ivy.ID()}},
			"C": map[string]any{"allowed": []string{}},
			"D": map[string]any{"defaultAgent": ""},
			"E": map[string]any{"defaultAgent": "deleted"},
		},
	})
	send := func(chat, id, thread, text string) {
		g.Message(t.Context(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: chat, MessageID: id, Thread: thread, Text: text, Direct: true})
	}
	send("A", "a1", "", "group override")
	if len(ivy.Queue()) != 1 || ivy.Queue()[0].Text != "group override" {
		t.Fatal("group default not used")
	}
	send("A", "a2", "a1", "continue")
	if len(ivy.Queue()) != 2 || ivy.Queue()[1].Session != ivy.Queue()[0].Session {
		t.Fatal("allowed thread lost")
	}
	send("A", "a3", "", "@Kai forbidden")
	send("A", "a4", "a1", "@kai forbidden in thread")
	send("B", "b1", "", "excluded bot default")
	send("C", "c1", "", "@ivy disabled")
	send("D", "d1", "", "no default")
	send("E", "e1", "", "missing override")
	if len(ivy.Queue()) != 2 || len(kai.Queue()) != 0 {
		t.Fatal("a restricted or unaddressed message reached an agent")
	}
	for _, p := range f.Posts() {
		if p.Msg.Chat == "B" && strings.Contains(p.Msg.Body, "@"+kai.ID()) {
			t.Fatal("help advertised a forbidden agent")
		}
	}
	send("B", "b2", "", "@Ivy explicit")
	send("other", "z1", "", "inherit")
	if len(ivy.Queue()) != 3 || len(kai.Queue()) != 1 || kai.Queue()[0].Text != "inherit" {
		t.Fatal("explicit selection or inheritance failed")
	}
}

func TestGroupRevocationBlocksExistingThreadAndQueuedTurn(t *testing.T) {
	e := imtest.New(t)
	kai, ivy := e.Agent("Kai"), e.Agent("Ivy")
	cfg := map[string]any{"stateDir": t.TempDir(), "relayReplies": true, "defaultAgent": ivy.ID()}
	_, g := start(t, e, cfg)
	in := im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", Direct: true, MessageID: "first", Text: "@kai queued"}
	g.Message(t.Context(), in)
	if len(kai.Queue()) != 1 || !g.AllowsInput(kai.Queue()[0]) {
		t.Fatal("initial request was not authorized")
	}
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	cfg["chatAgents"] = map[string]any{"C1": map[string]any{"allowed": []string{ivy.ID()}}}
	_, next := start(t, e, cfg)
	if !next.Bound("C1", "first") || next.AllowsInput(kai.Queue()[0]) {
		t.Fatal("reload must keep the thread but revoke its authority")
	}
	in.MessageID, in.Thread, in.Text = "second", "first", "continue"
	next.Message(t.Context(), in)
	if len(kai.Queue()) != 1 || len(ivy.Queue()) != 0 {
		t.Fatal("a revoked thread reached an agent")
	}
	in.MessageID, in.Text = "third", "@ivy new question"
	next.Message(t.Context(), in)
	if len(ivy.Queue()) != 1 || ivy.Queue()[0].Session == kai.Queue()[0].Session {
		t.Fatal("explicit switch should open an independent conversation")
	}
}
