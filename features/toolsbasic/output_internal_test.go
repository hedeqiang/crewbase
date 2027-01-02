package toolsbasic

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
)

func TestSpillQuotaEvictionAndStaleDirCleanup(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	origFiles, origBytes, origAge := spillMaxFiles, spillMaxBytes, spillMaxAge
	t.Cleanup(func() {
		spillMaxFiles, spillMaxBytes, spillMaxAge = origFiles, origBytes, origAge
	})
	spillMaxFiles = 3
	spillMaxBytes = 10 << 20
	spillMaxAge = 24 * time.Hour

	// Create a stale sibling session directory older than 24h.
	base := SpillBaseDir()
	staleDir := filepath.Join(base, "sess-stale")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(staleDir, "old.txt")
	if err := os.WriteFile(staleFile, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(staleFile, oldTime, oldTime)
	_ = os.Chtimes(staleDir, oldTime, oldTime)

	call := tools.Call{Workspace: t.TempDir()}
	var created []string
	for i := range 5 {
		body := fmt.Sprintf("spill-%d:%s", i, strings.Repeat("x", 600))
		_, p, trunc := ClipOutput(call, "bash", body, 200)
		if !trunc || p == "" {
			t.Fatalf("iter %d: expected spill", i)
		}
		// Ensure distinct ascending mtimes so eviction order is deterministic.
		ts := time.Now().Add(time.Duration(i-5) * time.Minute)
		_ = os.Chtimes(p, ts, ts)
		created = append(created, p)
	}

	// Stale sibling directory should have been pruned.
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("stale spill directory was not pruned: err=%v", err)
	}

	// File-count quota (3) must have evicted the 2 oldest files and kept the newest 3.
	ents, err := os.ReadDir(SpillDir(call))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 3 {
		t.Fatalf("want 3 files after file-count quota eviction, got %d", len(ents))
	}
	if _, err := os.Stat(created[0]); !os.IsNotExist(err) {
		t.Fatalf("oldest file %s should have been evicted", created[0])
	}
	if _, err := os.Stat(created[4]); err != nil {
		t.Fatalf("newest file %s must be retained: %v", created[4], err)
	}

	// Byte-size quota must evict older files while keeping the newly written file.
	spillMaxFiles = 100
	spillMaxBytes = 1000
	_, newest, trunc := ClipOutput(call, "bash", strings.Repeat("z", 700), 200)
	if !trunc || newest == "" {
		t.Fatal("expected byte-quota spill")
	}
	ents, err = os.ReadDir(SpillDir(call))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || filepath.Join(SpillDir(call), ents[0].Name()) != newest {
		t.Fatalf("expected only newest file to survive 1000-byte quota, got %d entries", len(ents))
	}

	// Single write exceeding spillMaxBytes must be rejected without writing to disk.
	spillMaxBytes = 500
	_, oversized, trunc := ClipOutput(call, "bash", strings.Repeat("q", 900), 200)
	if !trunc || oversized != "" {
		t.Fatalf("expected oversized single spill to be skipped, trunc=%v spill=%q", trunc, oversized)
	}
}
