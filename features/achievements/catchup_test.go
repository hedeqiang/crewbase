package achievements

import (
	"context"
	"sync"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// the boot catch-up streams logs instead of loading every session, and
// skips sessions with nothing past their stored cursor
func TestCatchUpAllDoesNotLoadSessions(t *testing.T) {
	sdir := t.TempDir()
	st, _ := session.NewStore(nil, sdir)
	var ids []string
	for i := 0; i < 3; i++ {
		ss, _ := st.Create(session.Meta{Kind: "agent", Agents: []string{"nova"}})
		ss.Append(session.TypeToolResult, "nova", llm.ToolResult{Name: "read_file"})
		ids = append(ids, ss.ID())
	}
	st.Close()

	st2, _ := session.NewStore(nil, sdir)
	defer st2.Close()
	svc, err := newService(t.TempDir(), st2, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.store.close()
	svc.catchUpAll(context.Background())
	if st2.Resident() != 0 {
		t.Fatalf("%d sessions loaded", st2.Resident())
	}
	for _, id := range ids {
		if c := svc.cursors["session:"+id]; c != 2 {
			t.Fatalf("cursor %d", c)
		}
	}
	// nothing new: the cursors stay, nothing is applied twice
	svc.mu.Lock()
	if u := svc.catchUpSessionLocked(ids[0], true); len(u) != 0 {
		t.Fatalf("unlocks %v", u)
	}
	svc.mu.Unlock()
	h, _ := st2.Get(ids[0])
	h.Append(session.TypeToolResult, "nova", llm.ToolResult{Name: "read_file"})
	svc.mu.Lock()
	svc.catchUpSessionLocked(ids[0], true)
	svc.mu.Unlock()
	if c := svc.cursors["session:"+ids[0]]; c != 3 || h.Loaded() {
		t.Fatalf("cursor %d loaded %v", c, h.Loaded())
	}
}

// B-07 & B-22: Concurrent catchUpAll + prefs writes + flushNow + store close
// must be race-free, and a failed flush must restore dirty flags.
func TestCatchUpPrefsRaceAndFlushErrorRecovery(t *testing.T) {
	sdir := t.TempDir()
	st, _ := session.NewStore(nil, sdir)
	defer st.Close()
	ss, _ := st.Create(session.Meta{Kind: "agent", Agents: []string{"nova"}})
	_, _ = ss.Append(session.TypeToolResult, "nova", llm.ToolResult{Name: "read_file"})

	svc, err := newService(t.TempDir(), st, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 20 {
			svc.catchUpAll(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			svc.MarkSeen()
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			svc.flushNow()
		}
	}()
	wg.Wait()

	// Closing the underlying DB before flushNow simulates a SQLite error:
	// dirty flags must be restored rather than silently lost.
	_ = svc.store.close()
	svc.mu.Lock()
	svc.prefs["retry_key"] = "v1"
	svc.dirtyPrefs["retry_key"] = true
	svc.mu.Unlock()
	svc.flushNow()
	svc.mu.Lock()
	stillDirty := svc.dirtyPrefs["retry_key"]
	svc.mu.Unlock()
	if !stillDirty {
		t.Fatal("expected dirtyPrefs flag to be restored after failed flush")
	}
}
