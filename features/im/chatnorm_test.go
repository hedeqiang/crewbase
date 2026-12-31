package im_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// A turn answering a chat message is told to reply like a colleague in
// chat; a turn for a message typed in the app is not.
func TestChatNormOnlyForChatTurns(t *testing.T) {
	e := imtest.New(t)
	for _, s := range []kernel.Spec{llm.Plugin, router.Plugin, agentloop.Plugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Host.Load(mock.Plugin, kernel.LoadOptions{Config: map[string]any{"ids": []string{"m"}}}); err != nil {
		t.Fatal(err)
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "m", Model: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	f := imtest.NewFake()
	if _, err := e.Host.Load(imtest.Plugin("feishu", f), kernel.LoadOptions{Config: map[string]any{
		"channel": "C1", "allowUsers": []string{"u-ada"}, "relayReplies": true,
	}}); err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	g := kernel.Use[*im.Gateway](e.Host.Root(), im.ServicePrefix+"feishu")
	ad, _ := kernel.Use[*llm.Registry](e.Host.Root(), llm.ServiceKey).Get("m")
	m := ad.(*mock.Adapter)
	kernel.Use[*prompt.Assembler](e.Host.Root(), prompt.ServiceKey).Register(e.Host.Root(), prompt.Static("working-memory", 22, "desktop-only-test"))

	g.Message(context.Background(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", MessageID: "m1", Text: "@kai CI 挂了吗", Direct: true})
	imtest.Eventually(t, func() bool { return len(m.Requests()) >= 1 })
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("timed out")
	}
	sys := m.Requests()[0].System
	if !strings.Contains(sys, "team chat (Feishu / Lark)") || !strings.Contains(sys, "tables") || !strings.Contains(sys, "workspace paths") {
		t.Fatalf("missing chat capabilities:\n%s", sys)
	}
	for _, rule := range []string{"100 words", "no headings", "give its path"} {
		if strings.Contains(sys, rule) {
			t.Errorf("chat still prescribes %q", rule)
		}
	}

	for _, in := range []im.Inbound{
		{Chat: "C2", MessageID: "m1", Text: "@kai project two"},
		{Chat: "C1", MessageID: "m2", Text: "@kai new topic"},
		{Chat: "C1", MessageID: "m3", Thread: "m1", Text: "@kai same topic"},
	} {
		in.User.ID = "u-ada"
		g.Message(context.Background(), in)
		if !agentloop.WaitIdle(a, 3*time.Second) {
			t.Fatal("timed out")
		}
	}
	requests := m.Requests()
	if len(requests) != 4 {
		t.Fatalf("requests: %d", len(requests))
	}
	for i, r := range requests {
		raw, _ := json.Marshal(r.Messages)
		if strings.Contains(string(raw), "CI 挂了吗") != (i == 0 || i == 3) {
			t.Errorf("unexpected history in turn %d: %s", i, raw)
		}
		if strings.Contains(r.System, "desktop-only-test") {
			t.Fatal("desktop notes in IM")
		}
		if r.Session == a.Spec().Session {
			t.Fatal("desktop session reused")
		}
	}
	if _, err := a.Enqueue(agent.Input{Text: "typed in the app"}); err != nil {
		t.Fatal(err)
	}
	imtest.Eventually(t, func() bool { return len(m.Requests()) >= 5 })
	if sys := m.Requests()[4].System; strings.Contains(sys, "team chat") || !strings.Contains(sys, "desktop-only-test") {
		t.Fatal("app turn got the chat norm")
	}
}
