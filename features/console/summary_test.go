package console

import (
	"reflect"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestSessionSummaryUpdates(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent", Title: "t"})
	m, _ := st.Meta(ss.ID())
	c := newSummaryCache()
	say := func(agent, text string) *LastLine {
		e := ss.MustAppend(session.TypeAssistantMessage, agent, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, text)})
		return &LastLine{Type: e.Type, Text: text, Agent: agent, Time: e.Time}
	}
	check := func(step string, last *LastLine, read int64, unread int) {
		t.Helper()
		got, ok := c.of(st, m)
		if !ok {
			t.Fatalf("%s: row left out", step)
		}
		evs := ss.Events()
		want := SessionSummary{Meta: m, Updated: evs[len(evs)-1].Time, Last: last, Events: int64(len(evs)), Read: read, Unread: unread}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %+v (last %+v), want %+v (last %+v)", step, got, got.Last, want, last)
		}
	}

	start := ss.LastSeq()
	check("empty", nil, start, 0)
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "hi", To: "kai"})
	ss.MustAppend(session.TypeTurnStart, "kai", nil)
	first := say("kai", "hello")
	check("first reply", first, start, 1)
	second := ss.MustAppend(session.TypeTurnStart, "kai", nil)
	say("kai", "working on it")
	last := say("kai", "two")
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "beat", From: "heartbeat"})
	check("one unread per turn", last, start, 2)
	markRead(ss, second.Seq)
	check("read first reply", last, second.Seq, 1)
	ss.MustAppend(session.TypeTurnStart, "kai", nil)
	say("kai", "NO_NUDGE")
	check("quiet heartbeat", last, second.Seq, 1)

	st.SetMaxResident(1)
	other, _ := st.Create(session.Meta{Kind: "agent"})
	_ = other.Events()
	last = say("mia", "three")
	check("from disk", last, second.Seq, 2)
	end := ss.LastSeq()
	if markRead(ss, end+1) != end || markRead(ss, start) != end {
		t.Fatal("read position must stop at the last event and never go back")
	}
	check("caught up", last, end, 0)
}

func TestChannelSummaryVisibility(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	ch, _ := st.Create(session.Meta{Kind: "channel"})
	m, _ := st.Meta(ch.ID())
	c := newSummaryCache()
	ch.MustAppend(session.TypeAssistantMessage, "kai", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "hello")})
	if row, ok := c.of(st, m); !ok || row.Read != ch.LastSeq() || row.Unread != 0 {
		t.Fatalf("channel without a read marker should start caught up: %+v", row)
	}
	ch.MustAppend("channel/state", "", map[string]string{"state": "deleted"})
	if _, ok := c.of(st, m); ok {
		t.Fatal("deleted channel listed")
	}
}

func TestIMSummaryChatType(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	c := newSummaryCache()
	for _, tc := range []struct {
		name, kind, explicit, tag, personal, scope, want string
	}{
		{"legacy private thread", "im", "", "im:lark:b:msg", "dm:private", "scope", "private"},
		{"legacy group", "im", "", "im:lark:b:msg", "", "scope", "group"},
		{"no proof of source", "im", "", "im:lark:b:msg", "", "", ""},
		{"unrelated input", "im", "", "job:other", "dm:private", "scope", ""},
		{"desktop", "agent", "", "im:lark:b:msg", "dm:private", "scope", ""},
		{"explicit type wins", "im", "private", "im:lark:b:msg", "", "scope", "private"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ss, err := st.Create(session.Meta{Kind: tc.kind, Title: "Feishu / Lark · Kai", IMChatType: tc.explicit})
			if err != nil {
				t.Fatal(err)
			}
			m := ss.Meta()
			_, _ = c.of(st, m)
			ss.MustAppend(session.TypeInputQueued, "kai", map[string]string{
				"tag": tc.tag, "senderId": "sender", "personal": tc.personal, "scope": tc.scope,
			})
			for i := 0; i < 2; i++ {
				row, ok := c.of(st, m)
				if !ok || row.IMChatType != tc.want || ss.Meta().IMChatType != tc.explicit {
					t.Fatalf("summary type %q, stored type %q", row.IMChatType, ss.Meta().IMChatType)
				}
				ss.MustAppend(session.TypeUserMessage, "kai", session.UserMessage{Text: "hello"})
			}
		})
	}
}
