package routines

import (
	"os"
	"testing"
	"time"
)

func TestBriefsSavedAtomically(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s := &Service{dir: dir, briefs: []Brief{{Time: at}}}
	s.saveBriefsLocked()
	s.briefs = append(s.briefs, Brief{Time: at.Add(24 * time.Hour)})
	s.saveBriefsLocked()

	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "briefs.json" {
		t.Fatalf("temp files left behind: %v", ents)
	}
	if st, err := os.Stat(dir + "/briefs.json"); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	r := &Service{dir: dir}
	r.loadBriefs()
	if len(r.briefs) != 2 || !r.lastBrief.Equal(at.Add(24*time.Hour)) {
		t.Fatalf("reloaded %+v", r.briefs)
	}
}
