package console

import (
	"context"
	"fmt"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func search(st *session.Store, ids []string, q string, visible func(string) bool, limit int) []SearchHit {
	hits, err := searchSessions(context.Background(), st, ids, q, visible, limit)
	if err != nil {
		panic(err)
	}
	return hits
}

func TestSearchSessions(t *testing.T) {
	st, _ := session.NewStore(nil, "")
	a, _ := st.Create(session.Meta{Kind: "agent"})
	b, _ := st.Create(session.Meta{Kind: "agent"})
	a.Append(session.TypeUserMessage, "", session.UserMessage{Text: "整理一下 Q3 季度报告的要点", To: "kai"})
	a.Append(session.TypeAssistantMessage, "kai", session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, "Q3 季度报告：营收增长 12%。")})
	b.Append(session.TypeUserMessage, "", session.UserMessage{Text: "secret q3 plan", To: "mia"})
	all := func(string) bool { return true }
	ids := []string{a.ID(), b.ID()}
	hits := search(st, ids, "q3", all, 0)
	if len(hits) != 3 || hits[0].Session != b.ID() {
		t.Fatalf("%+v", hits)
	}
	if hits[1].Agent != "kai" || hits[1].Snippet == "" {
		t.Fatalf("%+v", hits[1])
	}
	// not visible: not found
	if hits := search(st, ids, "q3", func(id string) bool { return id == a.ID() }, 0); len(hits) != 2 {
		t.Fatalf("%+v", hits)
	}
	if len(search(st, []string{a.ID()}, "q", all, 0)) != 0 {
		t.Fatal("one letter searched")
	}
	if s := snippetAround("aaaa bbbb cccc dddd eeee ffff gggg", "dddd", 12); s != "…cccc dddd e…" && s == "" {
		t.Fatal(s)
	}
}

func TestSearchCapsHitsPerSessionAndOverall(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	var ids []string
	for i := 0; i < 12; i++ {
		ss, _ := st.Create(session.Meta{Kind: "agent"})
		for j := 0; j < 20; j++ {
			ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: fmt.Sprintf("needle %d/%d", i, j)})
		}
		ids = append(ids, ss.ID())
	}
	st.SetMaxResident(2) // most logs are streamed from disk
	all := func(string) bool { return true }
	hits := search(st, ids, "needle", all, 0)
	if len(hits) != maxSearchHits {
		t.Fatalf("%d hits", len(hits))
	}
	per := map[string]int{}
	for i, h := range hits {
		per[h.Session]++
		if i > 0 && h.Time.After(hits[i-1].Time) {
			t.Fatal("not newest first")
		}
	}
	for id, n := range per {
		if n > maxHitsPerSession {
			t.Fatalf("%s: %d hits", id, n)
		}
	}
	// the newest session's newest message comes first
	if hits[0].Session != ids[11] || hits[0].Seq != 21 {
		t.Fatalf("%+v", hits[0])
	}
	if n := len(search(st, ids, "needle", all, 1000)); n != 12*maxHitsPerSession {
		t.Fatalf("limit: %d hits", n)
	}
	if n := len(search(st, ids, "needle", all, 7)); n != 7 {
		t.Fatalf("limit 7: %d hits", n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := searchSessions(ctx, st, ids, "needle", all, 0); err == nil {
		t.Fatal("cancelled search returned hits")
	}
}
