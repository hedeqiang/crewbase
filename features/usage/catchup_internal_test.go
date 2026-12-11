package usage

import (
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
)

// catch-up streams the logs: no session is loaded, and one with nothing new
// since the cursor is not read again
func TestCatchUpStreamsWithoutLoading(t *testing.T) {
	dir := t.TempDir()
	st, _ := session.NewStore(nil, dir)
	ss, _ := st.Create(session.Meta{Kind: "agent", Agents: []string{"kai"}})
	ss.Append(session.TypeTurnEnd, "kai", agentloop.TurnEnd{Status: "completed"})
	st.Close()

	st2, _ := session.NewStore(nil, dir)
	defer st2.Close()
	tr := &tracker{sessions: st2, now: time.Now, cursor: map[string]int64{}, stats: map[string]*agentStats{}}
	tr.mu.Lock()
	tr.catchUp(ss.ID())
	tr.catchUp(ss.ID()) // nothing new: nothing counted twice
	tr.mu.Unlock()
	if tr.cursor[ss.ID()] != 2 || st2.Resident() != 0 {
		t.Fatalf("cursor %d resident %d", tr.cursor[ss.ID()], st2.Resident())
	}
	if p := tr.Profile("kai"); p.Turns != 1 {
		t.Fatalf("turns %d", p.Turns)
	}
	h, _ := st2.Get(ss.ID())
	h.Append(session.TypeTurnEnd, "kai", agentloop.TurnEnd{Status: "completed"})
	tr.mu.Lock()
	tr.catchUp(ss.ID())
	tr.mu.Unlock()
	if p := tr.Profile("kai"); p.Turns != 2 || h.Loaded() {
		t.Fatalf("turns %d loaded %v", p.Turns, h.Loaded())
	}
}
