package achievements

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestCatalogIntegrity(t *testing.T) {
	if len(Catalog) < 55 {
		t.Fatalf("expected >= 55 badges, got %d", len(Catalog))
	}
	seen := map[string]bool{}
	for _, d := range Catalog {
		if d.ID == "" || d.Metric == "" {
			t.Fatalf("badge missing id or metric: %+v", d)
		}
		if seen[d.ID] {
			t.Fatalf("duplicate badge id: %s", d.ID)
		}
		seen[d.ID] = true
		for i := 1; i < MaxTier; i++ {
			if d.Thresholds[i] <= d.Thresholds[i-1] {
				t.Fatalf("badge %s thresholds not strictly ascending: %v", d.ID, d.Thresholds)
			}
		}
	}
	// Verify legacy aliases resolve cleanly
	for _, legacy := range []string{"first-pr", "streak-7", "tools-100", "clean-week", "first-memory", "turns-50", "versatile"} {
		if _, ok := LookupBadge(legacy); !ok {
			t.Fatalf("legacy alias %q did not resolve", legacy)
		}
	}
}

func TestTierUpgradeHiddenMaskingAndPersistence(t *testing.T) {
	dir := t.TempDir()
	svc, err := newService(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Hidden badges must be masked at tier 0
	snap := svc.Snapshot(ScopeGlobal)
	var night BadgeView
	for _, b := range snap.Badges {
		if b.ID == "night_owl" {
			night = b
		}
	}
	if !night.HiddenLocked || night.Tier != 0 {
		t.Fatalf("expected night_owl hiddenLocked at tier 0, got %+v", night)
	}

	// Record 5 git_pr_merge tool calls -> Lv.1 (1) then Lv.2 (5)
	svc.mu.Lock()
	var unlocks []UnlockEvent
	for i := 0; i < 5; i++ {
		ev := session.Event{
			Seq:   int64(i + 1),
			Type:  session.TypeToolResult,
			Agent: "nova",
			Time:  time.Date(2026, 12, 10, 2, 15, 0, 0, time.Local),
		}
		ev.Data, _ = json.Marshal(llm.ToolResult{Name: "git_pr_merge", Content: "merged"})
		unlocks = append(unlocks, svc.applySessionEvent("s1", ev, false)...)
	}
	// Record 3 midnight turns -> unlocks hidden night_owl Lv.1
	for i := 0; i < 3; i++ {
		ev := session.Event{
			Seq:   int64(10 + i),
			Type:  session.TypeTurnEnd,
			Agent: "nova",
			Time:  time.Date(2026, 12, 10, 2, 20+i, 0, 0, time.Local),
		}
		ev.Data, _ = json.Marshal(map[string]any{"status": "completed"})
		unlocks = append(unlocks, svc.applySessionEvent("s1", ev, false)...)
	}
	svc.mu.Unlock()
	svc.flushNow()

	gotPRLv1, gotPRLv2, gotNight := false, false, false
	for _, u := range unlocks {
		if u.Scope != ScopeGlobal {
			continue
		}
		if u.BadgeID == "git_pr_merger" && u.NewTier == 1 {
			gotPRLv1 = true
		}
		if u.BadgeID == "git_pr_merger" && u.NewTier == 2 {
			gotPRLv2 = true
		}
		if u.BadgeID == "night_owl" && u.NewTier == 1 {
			gotNight = true
		}
	}
	if !gotPRLv1 || !gotPRLv2 || !gotNight {
		t.Fatalf("expected PR Lv1, PR Lv2, and night_owl Lv1 unlocks; got %+v", unlocks)
	}

	// Pin showcase & mark seen
	pinned := svc.SetPinned([]string{"git_pr_merger", "night_owl", "bogus_id"})
	if len(pinned) != 2 {
		t.Fatalf("expected 2 valid pinned badges, got %v", pinned)
	}
	svc.MarkSeen()

	// Reopen from SQLite and verify state survived restart
	_ = svc.store.close()
	svc2, err := newService(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.store.close()

	snap2 := svc2.Snapshot(ScopeGlobal)
	if snap2.Rank.XP < CumTierXP(2)+CumTierXP(1) {
		t.Fatalf("expected XP >= %d after reload, got %d", CumTierXP(2)+CumTierXP(1), snap2.Rank.XP)
	}
	if len(snap2.Pinned) != 2 {
		t.Fatalf("expected 2 pinned after reload, got %v", snap2.Pinned)
	}
	det, err := svc2.Detail("git_pr_merger")
	if err != nil || det.Badge.Tier != 2 || len(det.Contributors) != 1 || det.Contributors[0].AgentID != "nova" {
		t.Fatalf("unexpected detail after reload: %+v err=%v", det, err)
	}
	// Agent profile badges should reflect nova's upgraded tier
	pb := svc2.AgentProfileBadges("nova")
	foundPR := false
	for _, b := range pb {
		if b.ID == "git_pr_merger" && b.Tier == 2 && b.Earned {
			foundPR = true
		}
	}
	if !foundPR {
		t.Fatalf("expected git_pr_merger tier 2 in AgentProfileBadges, got %+v", pb)
	}
}

func TestWorkerQueueAndClose(t *testing.T) {
	dir := t.TempDir()
	svc, err := newService(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		svc.worker(ctx)
		close(done)
	}()
	svc.Record(CustomEvent{AgentID: "nova", Metric: "pty_sessions", Delta: 1})
	svc.Record(CustomEvent{AgentID: "nova", Metric: "hook_executions", Delta: 5})
	time.Sleep(80 * time.Millisecond)
	cancel()
	<-done

	svc2, err := newService(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.store.close()
	det, err := svc2.Detail("pty_pilot")
	if err != nil || det.Badge.Tier != 1 {
		t.Fatalf("expected pty_pilot tier 1 persisted, got %+v err=%v", det, err)
	}
}
