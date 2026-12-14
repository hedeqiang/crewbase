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

func TestCatalogShape(t *testing.T) {
	if len(Catalog) != 120 {
		t.Fatalf("expected 120 badges, got %d", len(Catalog))
	}
	perCat := map[Category]int{}
	for _, d := range Catalog {
		perCat[d.Category]++
		if d.Rarity == "" {
			t.Fatalf("badge %s has no rarity", d.ID)
		}
		if d.Category == CatSecret && !d.Hidden {
			t.Fatalf("secret badge %s is not hidden", d.ID)
		}
	}
	for _, c := range AllCategories {
		if perCat[c] != 12 {
			t.Fatalf("category %s has %d badges, want 12", c, perCat[c])
		}
	}
	inSet := map[string]bool{}
	for _, s := range Sets {
		if len(s.Members) != 5 {
			t.Fatalf("set %s has %d members", s.ID, len(s.Members))
		}
		for _, m := range s.Members {
			if _, ok := catalogByID[m]; !ok {
				t.Fatalf("set %s references unknown badge %s", s.ID, m)
			}
			inSet[m] = true
		}
	}
	for _, q := range QuestPool {
		if len(metricToBadges[q.Metric]) == 0 {
			t.Fatalf("quest %s tracks metric %s that no badge uses", q.ID, q.Metric)
		}
	}
	for i := 1; i < len(Ranks); i++ {
		if Ranks[i].MinXP <= Ranks[i-1].MinXP {
			t.Fatalf("rank curve not ascending at %d", i)
		}
	}
}

func ev(seq int64, typ, agent string, at time.Time, data any) session.Event {
	e := session.Event{Seq: seq, Type: typ, Agent: agent, Time: at}
	e.Data, _ = json.Marshal(data)
	return e
}

func TestFixedMetricsAndSets(t *testing.T) {
	svc, err := newService(t.TempDir(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.store.close()
	at := time.Date(2026, 12, 11, 16, 30, 0, 0, time.Local) // a Friday
	svc.mu.Lock()
	var seq int64
	next := func(typ, agent string, data any) []UnlockEvent {
		seq++
		return svc.applySessionEvent("s1", ev(seq, typ, agent, at, data), false)
	}
	next(session.TypeCreated, "nova", session.Meta{Parent: "main", Kind: "subagent"})
	next(session.TypeCreated, "nova", session.Meta{Parent: "main", Kind: "agent"})
	next(session.TypeRewind, "nova", session.RewindData{From: 1})
	next("goal/status", "nova", map[string]string{"status": "complete"})
	next("routine/run", "nova", map[string]string{"routine": "r1", "key": "job@1", "status": "running"})
	next("routine/run", "nova", map[string]string{"routine": "r1", "key": "job@1", "status": "quiet"})
	next(session.TypeToolResult, "nova", llm.ToolResult{Name: "plan_propose", Content: "User declined the proposed plan"})
	next(session.TypeToolResult, "nova", llm.ToolResult{Name: "git_push", Content: "ok"})
	next(session.TypeTurnStart, "nova", map[string]string{"tag": "heartbeat:nova:1"})
	next(session.TypeTurnEnd, "nova", map[string]string{"status": "completed"})
	next("board/task", "nova", map[string]string{"id": "t1", "status": "done"})
	next("board/task", "nova", map[string]string{"id": "t1", "status": "done"})
	svc.mu.Unlock()

	want := map[string]float64{
		"session_forks": 1, "rewinds": 1, "goals_completed": 1, "routine_runs": 1, "routine_quiet_runs": 1,
		"schedule_triggers": 1, "plans_approved": 0, "friday_pushes": 1, "heartbeat_runs": 1,
		"tasks_completed": 1, "commit_streak_days": 1,
	}
	for k, v := range want {
		if got := svc.counterValueLocked(ScopeGlobal, k); got != v {
			t.Errorf("%s = %v, want %v", k, got, v)
		}
	}

	// A constellation levels up once every member reaches Lv.1.
	svc.mu.Lock()
	var unlocks []UnlockEvent
	for _, m := range setByID["full_stack"].Members {
		d := catalogByID[m]
		unlocks = append(unlocks, svc.incLocked(ScopeGlobal, d.Metric, d.Thresholds[0], nowISO(at), "", false)...)
	}
	svc.mu.Unlock()
	found := false
	for _, u := range unlocks {
		if u.Kind == KindSet && u.SetID == "full_stack" && u.NewTier == 1 && u.XPDelta == SetXP[1] {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected full_stack set level-up, got %+v", unlocks)
	}
	snap := svc.Snapshot(ScopeGlobal)
	if snap.XPBreakdown.Sets != SetXP[1] || snap.Rank.XP != snap.XPBreakdown.Badges+snap.XPBreakdown.Sets {
		t.Fatalf("unexpected xp breakdown %+v rank %+v", snap.XPBreakdown, snap.Rank)
	}
	if _, err := svc.SetTitle("set:full_stack"); err != nil {
		t.Fatalf("set title: %v", err)
	}
	if _, err := svc.SetTitle("set:night_shift"); err == nil {
		t.Fatal("expected locked title to be refused")
	}
	if len(snap.Journal) == 0 {
		t.Fatal("expected journal entries")
	}
}

func TestWeeklyBounties(t *testing.T) {
	svc, err := newService(t.TempDir(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.store.close()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	svc.now = func() time.Time { return now }

	snap := svc.Snapshot(ScopeGlobal)
	if snap.Quests == nil || len(snap.Quests.Quests) != QuestsPerWeek {
		t.Fatalf("expected %d bounties, got %+v", QuestsPerWeek, snap.Quests)
	}
	q := snap.Quests.Quests[0]
	if _, _, err := svc.ClaimQuest(0); err == nil {
		t.Fatal("claiming an unfinished bounty must fail")
	}
	svc.mu.Lock()
	svc.incLocked(ScopeGlobal, q.Metric, q.Target, nowISO(now), "", false)
	ready := svc.checkQuestsLocked(false)
	svc.mu.Unlock()
	if len(ready) != 1 || ready[0].Kind != KindQuest {
		t.Fatalf("expected one quest-ready event, got %+v", ready)
	}
	board, _, err := svc.ClaimQuest(0)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if !board.Quests[0].Claimed || board.ClaimedXP != QuestXP[0] {
		t.Fatalf("unexpected board after claim %+v", board)
	}
	if _, _, err := svc.ClaimQuest(0); err == nil {
		t.Fatal("double claim must fail")
	}
	if _, err := svc.RerollQuest(1); err != nil {
		t.Fatalf("reroll: %v", err)
	}
	if _, err := svc.RerollQuest(2); err == nil {
		t.Fatal("second reroll in a week must fail")
	}
	if svc.Snapshot(ScopeGlobal).XPBreakdown.Quests != QuestXP[0] {
		t.Fatal("quest xp not counted")
	}
	// A new week brings a fresh board.
	now = now.AddDate(0, 0, 7)
	nb := svc.Snapshot(ScopeGlobal).Quests
	if nb.Week == board.Week || nb.RerollsLeft != RerollsPerWeek || nb.Quests[0].Claimed {
		t.Fatalf("expected fresh board, got %+v", nb)
	}
}

func TestBestWeekStreak(t *testing.T) {
	m := map[string]any{"2026-W51": true, "2026-W52": true, "2026-W53": true, "2027-W01": true, "2027-W03": true}
	// 2026 has 53 ISO weeks
	if got := computeBestWeekStreak(m); got != 4 {
		t.Fatalf("best week streak = %d, want 4", got)
	}
}
