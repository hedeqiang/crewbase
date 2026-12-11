package process

import (
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
)

func TestScrubSecretsCachedOnVersion(t *testing.T) {
	cs := credentials.New()
	if err := cs.Set("mem:a", "secret-token"); err != nil {
		t.Fatal(err)
	}
	if err := cs.Set("mem:b", "abc"); err != nil { // too short to scrub
		t.Fatal(err)
	}
	g := &generation{}
	first := g.secrets(cs)
	if !slices.Equal(first, []string{"secret-token"}) {
		t.Fatalf("secrets %v", first)
	}
	// unchanged version: the cached slice is reused, no new copy
	if again := g.secrets(cs); &again[0] != &first[0] {
		t.Fatal("secrets recomputed without a version change")
	}
	// a new value bumps the version and is picked up, longest first
	if err := cs.Set("mem:c", "secret-token-longer"); err != nil {
		t.Fatal(err)
	}
	got := g.secrets(cs)
	if !slices.Equal(got, []string{"secret-token-longer", "secret-token"}) {
		t.Fatalf("after set %v", got)
	}
	// another service is never served from this cache
	other := credentials.New()
	if v := g.secrets(other); len(v) != 0 {
		t.Fatalf("other service %v", v)
	}
}
