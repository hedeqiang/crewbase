package im_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestPrivateMemoryOnDirectMessagesOnly(t *testing.T) {
	e := imtest.New(t)
	for _, s := range []kernel.Spec{llm.Plugin, agentloop.Plugin, memory.PersonalPlugin, mock.Plugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{Config: map[string]any{"ids": []string{"m"}}}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "m", Model: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	f, g := start(t, e, map[string]any{"relayReplies": true, "allowUsers": []string{"u-ada", "u-ben"}, "ratePerMinute": 1000})
	ad, _ := kernel.Use[*llm.Registry](e.Host.Root(), llm.ServiceKey).Get("m")
	m := ad.(*mock.Adapter)
	n := 0
	send := func(user string, private bool, text string) {
		t.Helper()
		n++
		id := fmt.Sprint(n)
		g.Message(context.Background(), im.Inbound{User: im.User{ID: user}, Chat: "C1", Thread: id, MessageID: id, Text: "@kai " + text, Direct: true, Private: private})
		if !agentloop.WaitIdle(a, 3*time.Second) {
			t.Fatal("agent is busy")
		}
	}
	send("u-ada", true, "我叫 Starling")
	send("u-ben", true, "我叫什么？")
	send("u-ada", false, "我叫 GroupOnly")
	send("u-ada", true, "我叫什么？")
	tailReminder := func(req llm.Request) string {
		if len(req.Messages) == 0 {
			return ""
		}
		last := req.Messages[len(req.Messages)-1]
		for i := len(last.Parts) - 1; i >= 0; i-- {
			if last.Parts[i].Type == "text" && strings.HasPrefix(last.Parts[i].Text, "<system-reminder>") {
				return last.Parts[i].Text
			}
		}
		return ""
	}
	r := m.Requests()
	if len(r) != 4 || strings.Contains(r[3].System, "Starling") ||
		strings.Contains(tailReminder(r[1])+tailReminder(r[2]), "Starling") ||
		strings.Contains(tailReminder(r[3]), "GroupOnly") ||
		!strings.Contains(tailReminder(r[3]), "Starling") {
		t.Fatalf("broken DM isolation or recall (%d requests)", len(r))
	}
	send("u-ada", true, "/memory")
	if len(m.Requests()) != 4 {
		t.Fatal("memory commands must not reach a model")
	}
	posts := f.Posts()
	if !strings.Contains(posts[len(posts)-1].Msg.Body, "Starling") {
		t.Fatal("expected DM list")
	}
	id := strings.Fields(strings.Split(posts[len(posts)-1].Msg.Body, "\n")[1])[0]
	send("u-ada", true, "/memory edit "+id+" 我叫 Robin")
	send("u-ada", true, "/memory")
	posts = f.Posts()
	if !strings.Contains(posts[len(posts)-1].Msg.Body, "Robin") {
		t.Fatal("could not correct DM memory")
	}
	send("u-ada", true, "/memory clear")
	posts = f.Posts()
	_, rev, ok := strings.Cut(posts[len(posts)-1].Msg.Body, "/memory clear ")
	if !ok {
		t.Fatal("clear requires confirmation")
	}
	send("u-ada", true, "/memory clear "+rev)
	send("u-ada", true, "我叫什么？")
	if r := m.Requests(); len(r) != 5 || strings.Contains(r[4].System+tailReminder(r[4]), "Robin") {
		t.Fatal("forgotten DM note returned")
	}
}
