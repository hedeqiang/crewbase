package ids

import (
	"regexp"
	"testing"
)

func TestNew(t *testing.T) {
	re := regexp.MustCompile(`^ds_[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for range 100 {
		id := New("ds_", 6)
		if !re.MatchString(id) {
			t.Fatalf("bad id %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
	if got := New("x", 0); got != "x" {
		t.Fatalf("zero bytes: %q", got)
	}
	if got := New("", 4); len(got) != 8 {
		t.Fatalf("len: %q", got)
	}
}
