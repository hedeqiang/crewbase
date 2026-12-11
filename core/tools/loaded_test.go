package tools

import (
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/session"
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
