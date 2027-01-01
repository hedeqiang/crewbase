package memory

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestProcedureRequiresVerificationAfterLastChange(t *testing.T) {
	event := func(kind string, payload any) session.Event {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return session.Event{Agent: "a", Type: kind, Data: data}
	}
	read := event(session.TypeToolResult, session.ToolResultData{Name: "read_file"})
	write := event(session.TypeToolResult, session.ToolResultData{Name: "write_file"})
	events := []session.Event{event(session.TypeTurnStart, agentloop.TurnStart{Input: "i"}), read, write, read, write}
	if got := procedureSteps(events, "a", "i", false); len(got) != 0 {
		t.Fatalf("learned from a stale read: %v", got)
	}
	if got := procedureSteps(events, "a", "i", true); !slices.Equal(got, []string{"inspect", "change", "readback"}) {
		t.Fatalf("missing host readback after final write: %v", got)
	}
}

func TestVerifiedSkillsEvolveAndExpireOnFeedback(t *testing.T) {
	var f personalFile
	p := procedure{Session: "s", Scope: "owner", Project: "p", Topics: []string{"reconcile"}, Steps: []string{"inspect", "change", "readback", "untrusted"}}
	if !f.evolve(p, true) || !f.evolve(p, true) || len(f.Procedures) != 1 || f.Procedures[0].Successes != 2 {
		t.Fatal(f)
	}
	got := f.guidance("p", "核算实收")
	if !strings.Contains(got, "re-open") || strings.Contains(got, "untrusted") || f.guidance("other", "核算实收") != "" || f.guidance("p", "翻译") != "" {
		t.Fatal(got)
	}
	f.evolve(p, false)
	f.evolve(p, false)
	if f.guidance("p", "对账") != "" {
		t.Fatal("ineffective procedure is still preferred")
	}
	p.Steps = []string{"inspect", "recompute", "change", "readback"}
	f.evolve(p, true)
	if !strings.Contains(f.guidance("p", "reconcile payments"), "recompute") {
		t.Fatal(f)
	}
	if applyPersonalChange(&f, personalChange{Action: "clear"}, time.Now()) != nil || len(f.Procedures) != 0 {
		t.Fatal("clear retained procedures")
	}
}
