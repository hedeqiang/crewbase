package tools

import (
	"context"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestLoadedInMatchesLoadedIncrementally(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent"})
	check := func() {
		t.Helper()
		for _, agent := range []string{"a", "b"} {
			want := Loaded(ss.Events(), agent)
			if got := LoadedIn(ss, agent); !slices.Equal(got, want) {
				t.Fatalf("%s: LoadedIn %v, Loaded %v", agent, got, want)
			}
		}
	}
	check()
	if add, _ := MarkLoaded(ss, "a", []string{"x", "y"}, ViaSearch); !slices.Equal(add, []string{"x", "y"}) {
		t.Fatalf("added %v", add)
	}
	check()
	if add, _ := MarkLoaded(ss, "a", []string{"y", "z"}, ViaNative); !slices.Equal(add, []string{"z"}) {
		t.Fatalf("added %v", add)
	}
	MarkLoaded(ss, "b", []string{"z"}, ViaCall)
	check()
	l := LoadsIn(ss, "a")
	if l.First["z"] != 3 || !l.NonNative["x"] || l.NonNative["z"] {
		t.Fatalf("%+v", l)
	}
	// the returned projection is a copy
	l.Order[0] = "changed"
	check()
	// still right once the session's events were dropped from RAM
	st.SetMaxResident(1)
	other, _ := st.Create(session.Meta{Kind: "agent"})
	_ = other.Events()
	if ss.Loaded() {
		t.Fatal("session still resident")
	}
	MarkLoaded(ss, "a", []string{"w"}, ViaSearch)
	check()
}

func TestLoadedDefinitionsTrackNewToolWithSameName(t *testing.T) {
	st, _ := session.NewStore(nil, t.TempDir())
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent"})
	old := &Tool{Name: "code__review", Source: "code", Category: CategoryRead, Params: Schema(map[string]any{"id": Prop("string", "target")}, "id")}
	if err := MarkDefinitions(ss, "a", []*Tool{old}, ViaSearch, false); err != nil {
		t.Fatal(err)
	}
	seq := ss.LastSeq()
	if err := MarkDefinitions(ss, "a", []*Tool{old}, ViaSearch, false); err != nil || ss.LastSeq() != seq {
		t.Fatal("duplicate unchanged search")
	}
	next := *old
	next.Category = CategoryPublish
	if DefinitionChanged(ss, "a", old) || !DefinitionChanged(ss, "a", &next) {
		t.Fatal("category drift not detected")
	}
	next = *old
	next.Params = Schema(map[string]any{"path": Prop("string", "new target")}, "path")
	if !DefinitionChanged(ss, "a", &next) || DefinitionChanged(ss, "other", &next) {
		t.Fatal("schema version ignored or shared across agents")
	}
	if err := MarkDefinitions(ss, "a", []*Tool{&next}, ViaCall, false); err != nil {
		t.Fatal(err)
	}
	if DefinitionChanged(ss, "a", &next) || !DefinitionChanged(ss, "a", old) || len(LoadedIn(ss, "a")) != 1 {
		t.Fatal("stale or duplicated projection")
	}
}

func TestAmbiguousWriteNeedsConfirmation(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	st, _ := session.NewStore(nil, "")
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent"})
	reg := NewRegistry(h)
	tool := &Tool{Name: "docs__edit", Load: LoadDeferred, Category: CategoryWrite, Execute: func(context.Context, Call) (Result, error) { return Text("ran"), nil }}
	reg.Register(h.Root(), tool)
	ss.MustAppend(session.TypeTurnStart, "a", nil)
	if err := MarkDefinitions(ss, "a", []*Tool{tool}, ViaSearch, true); err != nil {
		t.Fatal(err)
	}
	// An exact-name retry during this turn cannot bypass confirmation.
	if err := MarkDefinitions(ss, "a", []*Tool{tool}, ViaSelect, false); err != nil {
		t.Fatal(err)
	}
	x := reg.Run(t.Context(), h.Root(), Call{ID: "first", Agent: "a", Mode: "host", Session: ss, Name: tool.Name, Args: []byte("{}")})
	if !x.Denied || x.Result.Content == "ran" {
		t.Fatal("executed ambiguous write without approval")
	}
	ss.MustAppend(session.TypeTurnStart, "a", nil)
	if ambiguousMatch(ss, "a", tool.Name) {
		t.Fatal("ambiguity leaked into new task")
	}
}
