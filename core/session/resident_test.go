package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustStore(t *testing.T, dir string) *Store {
	t.Helper()
	st, err := NewStore(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

func checkDense(t *testing.T, evs []Event) {
	t.Helper()
	for i, e := range evs {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
}

func TestEvictionKeepsAtMostMaxResident(t *testing.T) {
	st := mustStore(t, t.TempDir())
	st.SetMaxResident(2)
	var all []*Session
	for i := 0; i < 5; i++ {
		ss, err := st.Create(Meta{Kind: "agent"})
		if err != nil {
			t.Fatal(err)
		}
		ss.Append(TypeUserMessage, "", UserMessage{Text: fmt.Sprint("hi ", i)})
		_ = ss.Events()
		all = append(all, ss)
	}
	if n := st.Resident(); n != 2 {
		t.Fatalf("resident = %d, want 2", n)
	}
	if all[0].Loaded() || !all[4].Loaded() {
		t.Fatalf("oldest should be hollowed, newest loaded")
	}
	// a hollowed session keeps counting and reloads on read
	ev, err := all[0].Append(TypeUserMessage, "", UserMessage{Text: "again"})
	if err != nil || ev.Seq != 3 {
		t.Fatalf("append after eviction: seq %d err %v", ev.Seq, err)
	}
	evs := all[0].Events()
	if len(evs) != 3 {
		t.Fatalf("%d events after reload", len(evs))
	}
	checkDense(t, evs)
	if st.Resident() != 2 {
		t.Fatalf("resident = %d after reload", st.Resident())
	}
}

func TestPinnedSessionIsNotEvicted(t *testing.T) {
	st := mustStore(t, t.TempDir())
	st.SetMaxResident(1)
	a, _ := st.Create(Meta{Kind: "agent"})
	unpin := a.Pin()
	_ = a.Events()
	b, _ := st.Create(Meta{Kind: "agent"})
	_ = b.Events()
	c, _ := st.Create(Meta{Kind: "agent"})
	_ = c.Events()
	if !a.Loaded() {
		t.Fatal("pinned session was evicted")
	}
	unpin()
	unpin() // idempotent
	d, _ := st.Create(Meta{Kind: "agent"})
	_ = d.Events()
	if a.Loaded() {
		t.Fatal("unpinned session stayed resident beyond the cap")
	}
}

func TestDroppedHandleReloadsCountFromDisk(t *testing.T) {
	st := mustStore(t, t.TempDir())
	st.SetMaxResident(1)
	id := func() string {
		ss, _ := st.Create(Meta{Kind: "agent"})
		for i := 0; i < 5; i++ {
			ss.Append(TypeUserMessage, "", UserMessage{Text: "x"})
		}
		ss.Close()
		return ss.ID()
	}()
	other, _ := st.Create(Meta{Kind: "agent"})
	_ = other.Events() // evicts the first from the LRU
	for i := 0; i < 10 && st.lookup(id) != nil; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if st.lookup(id) != nil {
		t.Skip("handle not collected (GC timing)")
	}
	ss, err := st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if ss.LastSeq() != 6 || ss.Loaded() {
		t.Fatalf("lastSeq %d loaded %v", ss.LastSeq(), ss.Loaded())
	}
	ev, _ := ss.Append(TypeUserMessage, "", UserMessage{Text: "y"})
	if ev.Seq != 7 {
		t.Fatalf("seq %d after reload, want 7", ev.Seq)
	}
	checkDense(t, ss.Events())
}

func TestConcurrentAccessWithEvictionRace(t *testing.T) {
	st := mustStore(t, t.TempDir())
	st.SetMaxResident(1)
	var ids []string
	for i := 0; i < 4; i++ {
		ss, _ := st.Create(Meta{Kind: "agent", Agents: []string{"a"}})
		ids = append(ids, ss.ID())
	}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				id := ids[(w+i)%len(ids)]
				ss, err := st.Get(id)
				if err != nil {
					t.Error(err)
					return
				}
				switch i % 6 {
				case 0, 1:
					if _, err := ss.Append(TypeUserMessage, "", UserMessage{Text: "m"}); err != nil {
						t.Error(err)
					}
				case 2:
					_ = ss.DeriveMessages("a", nil, DeriveOptions{})
				case 3:
					_ = st.Scan(id, 0, func(Event) bool { return true })
				case 4:
					if _, err := st.Info(id); err != nil {
						t.Error(err)
					}
				case 5:
					_ = Fold(ss, "count", func(n *int, _ Event) { *n++ }, func(n *int) int { return *n })
					_, _ = ss.Last(TypeUserMessage)
				}
				if i%17 == 0 {
					runtime.GC()
				}
			}
		}(w)
	}
	wg.Wait()
	for _, id := range ids {
		ss, _ := st.Get(id)
		evs := ss.Events()
		checkDense(t, evs)
		if int64(len(evs)) != ss.LastSeq() {
			t.Fatalf("%s: %d events, lastSeq %d", id, len(evs), ss.LastSeq())
		}
		if n := Fold(ss, "count", func(n *int, _ Event) { *n++ }, func(n *int) int { return *n }); n != len(evs) {
			t.Fatalf("fold %d, want %d", n, len(evs))
		}
	}
	// a fresh store sees the same logs
	st2 := mustStore(t, st.dir)
	for _, id := range ids {
		ss, _ := st2.Get(id)
		checkDense(t, ss.Events())
	}
}

func TestInfoAndScanDoNotLoad(t *testing.T) {
	dir := t.TempDir()
	st := mustStore(t, dir)
	ss, _ := st.Create(Meta{Kind: "agent", Title: "t"})
	for i := 0; i < 9; i++ {
		ss.Append(TypeUserMessage, "", UserMessage{Text: fmt.Sprint(i)})
	}
	st.Close()

	st2 := mustStore(t, dir)
	in, err := st2.Info(ss.ID())
	if err != nil || in.LastSeq != 10 || in.Title != "t" || in.LastTime.IsZero() {
		t.Fatalf("%+v %v", in, err)
	}
	var seqs []int64
	if err := st2.Scan(ss.ID(), 7, func(e Event) bool { seqs = append(seqs, e.Seq); return true }); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seqs) != "[8 9 10]" {
		t.Fatalf("scan %v", seqs)
	}
	seqs = nil
	_ = st2.Scan(ss.ID(), 0, func(e Event) bool { seqs = append(seqs, e.Seq); return len(seqs) < 2 })
	if fmt.Sprint(seqs) != "[1 2]" {
		t.Fatalf("early stop %v", seqs)
	}
	if st2.lookup(ss.ID()) != nil || st2.Resident() != 0 {
		t.Fatal("Info/Scan made a handle or loaded events")
	}
	// a handle with its events not loaded: Scan streams, stays unloaded
	h, _ := st2.Get(ss.ID())
	if h.Loaded() || h.LastSeq() != 10 {
		t.Fatalf("Get loaded=%v lastSeq=%d", h.Loaded(), h.LastSeq())
	}
	n := 0
	_ = st2.Scan(ss.ID(), 0, func(Event) bool { n++; return true })
	if n != 10 || h.Loaded() {
		t.Fatalf("scan %d loaded %v", n, h.Loaded())
	}
	if v, _ := st2.LastSeq(ss.ID()); v != 10 {
		t.Fatalf("LastSeq %d", v)
	}
}

func TestSidecarBackfillAndTailCatchUp(t *testing.T) {
	dir := t.TempDir()
	st := mustStore(t, dir)
	ss, _ := st.Create(Meta{Kind: "agent", Title: "old"})
	ss.Append(TypeUserMessage, "", UserMessage{Text: "a"})
	id := ss.ID()
	st.Close()
	// an old data dir: meta.json without the log position
	meta, _ := json.Marshal(Meta{ID: id, Kind: "agent", Title: "old"})
	os.WriteFile(filepath.Join(dir, id, metaFileName), meta, 0o600)

	st2 := mustStore(t, dir)
	if v, err := st2.LastSeq(id); err != nil || v != 2 {
		t.Fatalf("LastSeq %d %v", v, err)
	}
	sc, ok := readSidecar(filepath.Join(dir, id))
	if !ok || sc.Log == nil || sc.Log.Seq != 2 {
		t.Fatalf("sidecar not backfilled: %+v", sc)
	}

	// the log grows behind a stale sidecar (crash before it was written)
	line, _ := json.Marshal(Event{V: 1, Seq: 3, Time: time.Now().UTC(), Session: id, Type: "session/meta", Data: json.RawMessage(`{"id":"` + id + `","kind":"agent","title":"new"}`)})
	f, _ := os.OpenFile(filepath.Join(dir, id, logName()), os.O_APPEND|os.O_WRONLY, 0)
	f.Write(append(line, '\n'))
	f.Close()
	st3 := mustStore(t, dir)
	in, err := st3.Info(id)
	if err != nil || in.LastSeq != 3 || in.Title != "new" {
		t.Fatalf("%+v %v", in, err)
	}
	h, _ := st3.Get(id)
	if ev, _ := h.Append(TypeUserMessage, "", UserMessage{Text: "b"}); ev.Seq != 4 {
		t.Fatalf("seq %d", ev.Seq)
	}
}

func TestSessionIDValidation(t *testing.T) {
	dir := t.TempDir()
	st := mustStore(t, dir)
	ss, err := st.Create(Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	ss.Append(TypeUserMessage, "", UserMessage{Text: "hi"})
	id := ss.ID()
	for _, bad := range []string{"", ".", "..", "../" + filepath.Base(dir) + "/" + id, "../sessions/" + id, id + "/", "a/b", `a\b`, "-x", "_x", "x y", "x.y", strings.Repeat("a", 129)} {
		if _, err := st.Get(bad); err == nil {
			t.Errorf("Get(%q) succeeded", bad)
		}
		if _, err := st.Create(Meta{ID: bad}); err == nil && bad != "" { // "" = a new id
			t.Errorf("Create(%q) succeeded", bad)
		}
		if _, err := st.Info(bad); err == nil {
			t.Errorf("Info(%q) succeeded", bad)
		}
		if err := st.Scan(bad, 0, func(Event) bool { return true }); err == nil {
			t.Errorf("Scan(%q) succeeded", bad)
		}
	}
	// a case-variant of the id (the same directory on a case-insensitive
	// file system) must not open a second handle on the same log
	if _, err := st.Get(strings.ToUpper(id)); err == nil {
		t.Fatal("case-variant id opened the log")
	}
	st.Close()
	st2 := mustStore(t, dir)
	if _, err := st2.Get(strings.ToUpper(id)); err == nil {
		t.Fatal("case-variant id opened the log (cold)")
	}
	// a log whose meta names another session is refused
	other := filepath.Join(dir, "s_other")
	os.MkdirAll(other, 0o700)
	b, _ := os.ReadFile(filepath.Join(dir, id, logName()))
	os.WriteFile(filepath.Join(other, logName()), b, 0o600)
	if _, err := st2.Get("s_other"); err == nil {
		t.Fatal("log of another session was opened")
	}
	if !ValidID(NewID("s")) || !ValidID("s1") {
		t.Fatal("valid ids refused")
	}
}

func TestStoreStateWithoutLoading(t *testing.T) {
	dir := t.TempDir()
	st := mustStore(t, dir)
	ss, _ := st.Create(Meta{Kind: "agent"})
	if err := st.WriteState(ss.ID(), "read", []byte("1")); err != nil {
		t.Fatal(err)
	}
	if b, err := ss.ReadState("read"); err != nil || string(b) != "1" {
		t.Fatalf("%q %v", b, err)
	}
	if err := st.WriteState(ss.ID(), metaFileName, []byte("x")); err == nil {
		t.Fatal("state may not overwrite meta.json")
	}
	if err := st.WriteState("s_missing", "read", []byte("1")); err == nil {
		t.Fatal("state written for a missing session")
	}
}

func TestBackwardAndFold(t *testing.T) {
	st := mustStore(t, "")
	ss, _ := st.Create(Meta{Kind: "agent"})
	for i := 0; i < 5; i++ {
		ss.Append(TypeUserMessage, "", UserMessage{Text: fmt.Sprint(i)})
	}
	var seqs []int64
	for e := range ss.Backward() {
		seqs = append(seqs, e.Seq)
		if len(seqs) == 3 {
			break
		}
	}
	if fmt.Sprint(seqs) != "[6 5 4]" {
		t.Fatalf("%v", seqs)
	}
	steps := 0
	count := func() int {
		return Fold(ss, "n", func(n *int, _ Event) { steps++; *n++ }, func(n *int) int { return *n })
	}
	if n := count(); n != 6 || steps != 6 {
		t.Fatalf("initial fold: count %d, steps %d", n, steps)
	}
	if n := count(); n != 6 || steps != 6 {
		t.Fatalf("cached fold: count %d, steps %d", n, steps)
	}
	ss.Append(TypeUserMessage, "", UserMessage{Text: "x"})
	if count() != 7 || steps != 7 {
		t.Fatalf("fold after append: steps %d", steps)
	}
}
