package console

import (
	"reflect"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// the cached, incremental row matches one computed from the whole log
func TestSummaryCacheMatchesFullComputation(t *testing.T) {
	dir := t.TempDir()
	st, _ := session.NewStore(nil, dir)
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent", Title: "t"})
	c := newSummaryCache()
	say := func(agent, text string) {
		ss.Append(session.TypeAssistantMessage, agent, session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, text)})
	}
	check := func(step string) {
		t.Helper()
		m, _ := st.Meta(ss.ID())
		got, ok := c.of(st, m)
		if !ok {
			t.Fatalf("%s: row left out", step)
		}
		evs := ss.Events()
		read := readSeq(ss)
		want := SessionSummary{Meta: m, Updated: evs[len(evs)-1].Time, Last: lastLine(ss), Events: int64(len(evs)), Read: read, Unread: unread(ss, read)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s:\n got %+v\nwant %+v", step, got, want)
		}
	}
	check("empty")
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "hi", To: "kai"})
	ss.Append(session.TypeTurnStart, "kai", map[string]any{})
	say("kai", "hello")
	check("first turn")
	ss.Append(session.TypeTurnStart, "kai", map[string]any{})
	say("kai", "one")
	say("kai", "two")
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "beat", From: "heartbeat"})
	check("more")
	markRead(ss, 5)
	check("read moved")
	say("kai", "NO_NUDGE")
	check("quiet")
	st.SetMaxResident(1)
	other, _ := st.Create(session.Meta{Kind: "agent"})
	_ = other.Events() // ss is no longer resident: rows come from the log on disk
	say("mia", "three")
	check("streamed")

	ch, _ := st.Create(session.Meta{Kind: "channel"})
	m, _ := st.Meta(ch.ID())
	if _, ok := c.of(st, m); !ok {
		t.Fatal("channel left out")
	}
	ch.Append("channel/state", "", map[string]string{"state": "deleted"})
	if _, ok := c.of(st, m); ok {
		t.Fatal("deleted channel listed")
	}
}
