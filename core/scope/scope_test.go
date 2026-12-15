package scope

import (
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/kernel"
)

func TestShadowingDisposedInAnyOrder(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	r := New[string](nil)
	a, b, c := h.Root().Fork(""), h.Root().Fork(""), h.Root().Fork("")
	r.Register(a, "x", "A")
	r.Register(b, "x", "B")
	r.Register(c, "x", "C")
	if v, _ := r.Get("", "x"); v != "C" {
		t.Fatal(v)
	}
	a.Dispose() // oldest first: must not come back later
	if v, _ := r.Get("", "x"); v != "C" {
		t.Fatal(v)
	}
	c.Dispose()
	if v, _ := r.Get("", "x"); v != "B" {
		t.Fatalf("want B, got %s", v)
	}
	b.Dispose()
	if _, ok := r.Get("", "x"); ok {
		t.Fatal("stale entry resurrected")
	}
}

func TestAgentShadowAndRestrict(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	r := New[string](nil)
	r.Register(h.Root(), "t", "global")
	ag := h.Root().Fork("kai")
	r.Register(ag, "t", "kai's")
	if v, _ := r.Get("kai", "t"); v != "kai's" {
		t.Fatal(v)
	}
	if v, _ := r.Get("nova", "t"); v != "global" {
		t.Fatal(v)
	}
	r.Restrict(ag, func(n string) bool { return n != "t" })
	if _, ok := r.Get("kai", "t"); ok || len(r.Visible("kai")) != 0 {
		t.Fatal("restricted")
	}
	ag.Dispose()
	if v, _ := r.Get("kai", "t"); v != "global" {
		t.Fatal(v)
	}
	if _, exists := r.agents["kai"]; exists {
		t.Fatal("expected empty agent sub-map to be deleted on dispose")
	}
}

func TestVisibleTracksLiveOrderAndRestrictions(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	r := New[int](nil)
	a, b, c := h.Root().Fork("kai"), h.Root().Fork("kai"), h.Root().Fork("kai")
	r.Register(h.Root(), "x", 1)
	r.Register(a, "x", 2)
	r.Register(h.Root(), "y", 3)
	r.Register(b, "x", 4)
	r.Register(c, "x", 5)
	r.Register(h.Root(), "z", 6)
	check := func(agent string, want ...Named[int]) {
		t.Helper()
		got := r.Visible(agent)
		if !slices.Equal(got, want) {
			t.Fatalf("%s visible = %v, want %v", agent, got, want)
		}
		for _, e := range got {
			if v, ok := r.Get(agent, e.Name); !ok || v != e.Value {
				t.Fatal("lookup disagrees with list", e)
			}
		}
	}
	x, y, z := Named[int]{"x", 1}, Named[int]{"y", 3}, Named[int]{"z", 6}
	b.Dispose()
	check("kai", y, Named[int]{"x", 5}, z)
	check("", x, y, z)
	c.Dispose()
	check("kai", Named[int]{"x", 2}, y, z)
	allow := false
	r.Restrict(a, func(name string) bool { return allow || name != "x" })
	r.Restrict(h.Root(), func(name string) bool { return name != "z" })
	check("kai", y)
	check("other", x, y)
	allow = true
	check("kai", Named[int]{"x", 2}, y)
	a.Dispose()
	check("kai", x, y)
}
