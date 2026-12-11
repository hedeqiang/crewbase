package agentloop

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// refGeneric and refNative are the full-rescan versions planState replaced.
func refGeneric(events []session.Event, agentID string, now time.Time) []string {
	var cold int64
	var last time.Time
	for _, e := range events {
		if e.Agent != agentID && !(e.Type == session.TypeCompaction && e.Agent == "") {
			continue
		}
		switch e.Type {
		case session.TypeCompaction:
			cold = e.Seq
		case session.TypeStepStart:
			if !last.IsZero() && e.Time.Sub(last) > cacheTTL {
				cold = e.Seq
			}
			last = e.Time
		case session.TypeAssistantMessage:
			last = e.Time
		}
	}
	if !last.IsZero() && now.Sub(last) > cacheTTL {
		return tools.Loaded(events, agentID)
	}
	var before []session.Event
	for _, e := range events {
		if e.Seq < cold {
			before = append(before, e)
		}
	}
	return tools.Loaded(before, agentID)
}

func refNative(events []session.Event, agentID string) []string {
	var compacted int64
	for _, e := range events {
		if e.Type == session.TypeCompaction && (e.Agent == agentID || e.Agent == "") {
			compacted = e.Seq
		}
	}
	var before []session.Event
	for _, e := range events {
		if e.Seq < compacted {
			before = append(before, e)
		}
	}
	keep := map[string]bool{}
	for _, n := range tools.LoadedVia(before, agentID, nil) {
		keep[n] = true
	}
	for _, n := range tools.LoadedVia(events, agentID, func(v string) bool { return v != tools.ViaNative }) {
		keep[n] = true
	}
	var out []string
	for _, n := range tools.Loaded(events, agentID) {
		if keep[n] {
			out = append(out, n)
		}
	}
	return out
}

func TestPlanStateFoldMatchesRescan(t *testing.T) {
	st, _ := session.NewStore(nil, "")
	ss, _ := st.Create(session.Meta{Kind: "agent"})
	fold := func() planState {
		return session.Fold(ss, "agentloop/plan|a",
			func(p *planState, e session.Event) { p.step(e, "a") },
			func(p *planState) planState { return p.clone() })
	}
	vias := []string{tools.ViaNative, tools.ViaSearch, tools.ViaCall}
	for i := 0; i < 40; i++ {
		agent := []string{"a", "b"}[i%3/2]
		switch i % 5 {
		case 0, 3:
			tools.MarkLoaded(ss, agent, []string{fmt.Sprint("t", i%7), fmt.Sprint("t", i%4)}, vias[i%3])
		case 1:
			ss.Append(session.TypeStepStart, agent, nil)
		case 2:
			ss.Append(session.TypeAssistantMessage, agent, session.AssistantMessage{})
		case 4:
			if i%10 == 4 {
				ss.Append(session.TypeCompaction, []string{"", "a", "b"}[i%3], session.CompactionData{})
			}
		}
		evs := ss.Events()
		p := fold()
		for _, now := range []time.Time{time.Now(), time.Now().Add(2 * cacheTTL)} {
			if got, want := p.generic(now), refGeneric(evs, "a", now); !slices.Equal(got, want) {
				t.Fatalf("step %d generic: %v, want %v", i, got, want)
			}
		}
		if got, want := p.native(), refNative(evs, "a"); !slices.Equal(got, want) {
			t.Fatalf("step %d native: %v, want %v", i, got, want)
		}
	}
}
