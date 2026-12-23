package channel_test

import (
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// "@Ana count, @Ben write about it" starts both at once. Ben waits, and is
// started again by Ana's result, once.
func TestWaitForMember(t *testing.T) {
	svc, reg, h := setupHost(t)
	a, _ := reg.Create(agent.Spec{Name: "Ana"})
	b, _ := reg.Create(agent.Spec{Name: "Ben"})
	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("mock")
	waiting := make(chan struct{})
	ad.(*mock.Adapter).Script = func(req llm.Request) (llm.Response, error) {
		reply := func(s string) (llm.Response, error) {
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, s)}, nil
		}
		if strings.Contains(req.System, "Your ID: "+a.ID()) {
			<-waiting // still working while Ben decides to wait
			return reply("42 rows")
		}
		var all strings.Builder
		for _, m := range req.Messages {
			all.WriteString(m.Text() + "\n")
		}
		if strings.Contains(all.String(), "finished the part you were waiting for") {
			if !strings.Contains(all.String(), "42 rows") {
				t.Error("started without the result in view")
			}
			return reply("title: 42 rows")
		}
		return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
			{Type: "text", Text: "Waiting for Ana's count."},
			{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "w1", Name: "wait_for_member", Args: []byte(`{"member":"@Ana"}`)}}}}}, nil
	}
	ch, err := svc.Create("pair", []string{a.ID(), b.ID()}, "", "desktop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Post(ch.ID, "@Ana count the rows. @Ben write a title with the count", ""); err != nil {
		t.Fatal(err)
	}
	ss, _ := reg.Sessions().Get(ch.ID)
	waitAll(b)
	if _, ok := ss.Last(channel.TypeWait); !ok {
		t.Fatal("no wait recorded")
	}
	close(waiting)
	waitAll(a, b)
	var said []string
	for _, e := range ss.Events() {
		var m session.AssistantMessage
		if e.Type == session.TypeAssistantMessage && e.Decode(&m) == nil {
			said = append(said, e.Agent+": "+m.Message.Text())
		}
	}
	want := []string{b.ID() + ": Waiting for Ana's count.", a.ID() + ": 42 rows", b.ID() + ": title: 42 rows"}
	if strings.Join(said, "|") != strings.Join(want, "|") {
		t.Fatalf("said %q, want %q", said, want)
	}
}

// Waiting for someone who has nothing to do would never end.
func TestWaitForIdleMemberIsRefused(t *testing.T) {
	svc, reg := setup(t)
	a, _ := reg.Create(agent.Spec{Name: "Ana"})
	b, _ := reg.Create(agent.Spec{Name: "Ben"})
	ch, _ := svc.Create("pair", []string{a.ID(), b.ID()}, "", "desktop")
	for _, member := range []string{"Ana", "Ben", "Nobody"} {
		if _, err := svc.Post(ch.ID, "@Ben\n\n/tool wait_for_member {\"member\":\""+member+"\"}", ""); err != nil {
			t.Fatal(err)
		}
		waitAll(b)
	}
	ss, _ := reg.Sessions().Get(ch.ID)
	var got []string
	for _, e := range ss.Events() {
		var r session.ToolResultData
		if e.Type == session.TypeToolResult && e.Decode(&r) == nil {
			got = append(got, r.Content)
		}
	}
	if len(got) != 3 || !strings.Contains(got[0], "not working on anything") || !strings.Contains(got[1], "cannot wait") || !strings.Contains(got[2], "not a unique member") {
		t.Fatalf("results %q", got)
	}
}
