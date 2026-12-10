package achievements

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey locates the achievements engine in the kernel registry.
const ServiceKey = "achievements.service"

// QueueSize bounds the async event channel so appends never wait.
const QueueSize = 4096

// ScopeGlobal is the scope key for workspace-wide achievement progress.
const ScopeGlobal = "global"

// BadgeView is the JSON view of one badge in SnapshotResponse.
type BadgeView struct {
	ID            string                `json:"id"`
	Category      Category              `json:"category"`
	Scope         ScopeKind             `json:"scope"`
	Tier          int                   `json:"tier"`
	MaxTier       int                   `json:"maxTier"`
	Progress      float64               `json:"progress"`
	NextGoal      float64               `json:"nextGoal"`
	Thresholds    [MaxTier]float64      `json:"thresholds"`
	Unit          string                `json:"unit"`
	XP            int                   `json:"xp"`
	Hidden        bool                  `json:"hidden,omitempty"`
	HiddenLocked  bool                  `json:"hiddenLocked,omitempty"`
	UnlockedTiers map[string]TierUnlock `json:"unlockedTiers,omitempty"`
	Pinned        bool                  `json:"pinned,omitempty"`
	UpdatedAt     string                `json:"updatedAt,omitempty"`
	LegacyAlias   string                `json:"legacyAlias,omitempty"`
}

// AgentSummary lists an agent that can be selected in the scope switcher.
type AgentSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	XP          int    `json:"xp"`
	EarnedCount int    `json:"earnedCount"`
}

// SnapshotResponse is returned by GET /api/achievements.
type SnapshotResponse struct {
	Scope         string         `json:"scope"`
	Ready         bool           `json:"ready"`
	Rank          RankState      `json:"rank"`
	EarnedCount   int            `json:"earnedCount"`
	TotalCount    int            `json:"totalCount"`
	TiersUnlocked int            `json:"tiersUnlocked"`
	TiersTotal    int            `json:"tiersTotal"`
	TierCounts    [MaxTier + 1]int `json:"tierCounts"`
	Pinned        []string       `json:"pinned"`
	Unread        int            `json:"unread"`
	Agents        []AgentSummary `json:"agents"`
	Badges        []BadgeView    `json:"badges"`
}

// AgentContribution shows how much one agent contributed to an A+G badge.
type AgentContribution struct {
	AgentID  string  `json:"agentId"`
	Name     string  `json:"name"`
	Progress float64 `json:"progress"`
	Tier     int     `json:"tier"`
	Share    float64 `json:"share"`
}

// BadgeDetailResponse is returned by GET /api/achievements/{id}.
type BadgeDetailResponse struct {
	Badge        BadgeView           `json:"badge"`
	Contributors []AgentContribution `json:"contributors"`
}

// UnlockEvent is broadcast over SSE ("achievement.unlocked") on tier unlock/upgrade.
type UnlockEvent struct {
	Scope    string       `json:"scope"`
	BadgeID  string       `json:"badgeId"`
	Category Category     `json:"category"`
	PrevTier int          `json:"prevTier"`
	NewTier  int          `json:"newTier"`
	XPDelta  int          `json:"xpDelta"`
	TotalXP  int          `json:"totalXp"`
	RankUp   *RankUpInfo  `json:"rankUp,omitempty"`
	AgentID  string       `json:"agentId,omitempty"`
	At       string       `json:"at"`
}

// RankUpInfo accompanies UnlockEvent when crossing a commander rank threshold.
type RankUpInfo struct {
	Prev int `json:"prev"`
	Next int `json:"next"`
}

// ProfileBadgeView is a compact, backward-compatible badge summary for agent profiles.
type ProfileBadgeView struct {
	ID       string   `json:"id"`
	Earned   bool     `json:"earned"`
	Progress int      `json:"progress"`
	Goal     int      `json:"goal"`
	At       string   `json:"at,omitempty"`
	Tier     int      `json:"tier"`
	MaxTier  int      `json:"maxTier"`
	NextGoal int      `json:"nextGoal"`
	XP       int      `json:"xp"`
	Category Category `json:"category"`
}

// CustomEvent feeds non-session signals (PTY, hooks, library, etc.) into the engine.
type CustomEvent struct {
	AgentID string
	Metric  string
	Delta   float64
	Unique  string // if non-empty, count distinct values instead of additive delta
	SetMax  bool   // if true, track max(cur, Delta)
	At      time.Time
}

// OnCustom lets other plugins emit achievement metrics without hard dependencies.
var OnCustom = kernel.NewEmit[CustomEvent]("achievements/custom")

type queuedItem struct {
	sessionEv *session.Appended
	customEv  *CustomEvent
}

// Service manages incremental achievement tracking, SQLite storage, and queries.
type Service struct {
	store    *sqliteStore
	sessions *session.Store
	agents   *agent.Registry
	gw       *gateway.Gateway
	now      func() time.Time

	mu          sync.Mutex
	counters    map[string]map[string]*counterRow
	badges      map[string]map[string]*badgeRow
	cursors     map[string]int64
	dirtyCursor map[string]bool
	prefs       map[string]string
	dirtyPrefs  map[string]bool

	// Per-session ephemeral tracking (failover recovery, combo, session turn count)
	sessTurns       map[string]int
	sessFailover    map[string]bool
	toolCombo       map[string]int // scope → current error-free tool streak
	autonomyStreak  int

	queue chan queuedItem
	dirty atomic.Bool
	ready atomic.Bool
}

func newService(root string, sessions *session.Store, agents *agent.Registry, gw *gateway.Gateway) (*Service, error) {
	st, err := openStore(root)
	if err != nil {
		return nil, err
	}
	counters, badges, cursors, prefs, err := st.loadAll()
	if err != nil {
		_ = st.close()
		return nil, err
	}
	return &Service{
		store:       st,
		sessions:    sessions,
		agents:      agents,
		gw:          gw,
		now:         time.Now,
		counters:    counters,
		badges:      badges,
		cursors:     cursors,
		dirtyCursor: map[string]bool{},
		prefs:       prefs,
		dirtyPrefs:  map[string]bool{},
		sessTurns:   map[string]int{},
		sessFailover: map[string]bool{},
		toolCombo:   map[string]int{},
		queue:       make(chan queuedItem, QueueSize),
	}, nil
}

// Record queues a custom metric update safely from any goroutine.
func (s *Service) Record(ev CustomEvent) {
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	select {
	case s.queue <- queuedItem{customEv: &ev}:
	default:
		s.dirty.Store(true)
	}
}

func (s *Service) enqueueSession(a session.Appended) {
	select {
	case s.queue <- queuedItem{sessionEv: &a}:
	default:
		s.dirty.Store(true)
	}
}

func (s *Service) worker(ctx context.Context) {
	s.catchUpAll(ctx)
	s.ready.Store(true)

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			s.flushNow()
			_ = s.store.close()
			return
		case <-ticker.C:
			s.flushNow()
		case it := <-s.queue:
			var unlocks []UnlockEvent
			s.mu.Lock()
			if it.sessionEv != nil {
				a := *it.sessionEv
				ck := "session:" + a.Session
				cur, known := s.cursors[ck]
				switch {
				case a.Event.Seq <= cur:
				case a.Event.Seq == cur+1 && (known || a.Event.Seq == 1):
					unlocks = append(unlocks, s.applySessionEvent(a.Session, a.Event, false)...)
					s.cursors[ck] = a.Event.Seq
					s.dirtyCursor[ck] = true
				default:
					unlocks = append(unlocks, s.catchUpSessionLocked(a.Session, false)...)
				}
			} else if it.customEv != nil {
				unlocks = append(unlocks, s.applyCustomLocked(*it.customEv, false)...)
			}
			s.mu.Unlock()

			if len(unlocks) > 0 {
				s.flushNow()
				s.publishUnlocks(unlocks)
			}
			if s.dirty.Load() && len(s.queue) == 0 {
				s.dirty.Store(false)
				s.catchUpAll(ctx)
			}
		}
	}
}

func (s *Service) catchUpAll(ctx context.Context) {
	if s.sessions == nil {
		return
	}
	hadBefore := s.prefs["backfilled"] == "1"
	for _, m := range s.sessions.List() {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.catchUpSessionLocked(m.ID, true)
		s.mu.Unlock()
	}
	s.mu.Lock()
	// Ensure existing agents with >=5 turns count toward crew_builder
	for scope, bm := range s.counters {
		if scope == ScopeGlobal {
			continue
		}
		if c := bm["turns_completed"]; c != nil && c.value >= 5 {
			s.addUniqueLocked(ScopeGlobal, "active_agents_unique", scope, nowISO(s.now()), scope, true)
		}
	}
	if !hadBefore {
		s.prefs["backfilled"] = "1"
		s.dirtyPrefs["backfilled"] = true
	}
	// Mark all currently unlocked tiers as notified after silent backfill
	for _, bm := range s.badges {
		for _, b := range bm {
			if b.tier > b.notifiedTier {
				b.notifiedTier = b.tier
				b.dirty = true
			}
		}
	}
	s.mu.Unlock()
	s.flushNow()
}

func (s *Service) catchUpSessionLocked(sessID string, silent bool) []UnlockEvent {
	ss, err := s.sessions.Get(sessID)
	if err != nil {
		return nil
	}
	ck := "session:" + sessID
	cur := s.cursors[ck]
	var unlocks []UnlockEvent
	for _, e := range ss.Since(cur) {
		if e.Seq <= cur {
			continue
		}
		unlocks = append(unlocks, s.applySessionEvent(sessID, e, silent)...)
		cur = e.Seq
	}
	if cur > s.cursors[ck] {
		s.cursors[ck] = cur
		s.dirtyCursor[ck] = true
	}
	return unlocks
}

func (s *Service) flushNow() {
	s.mu.Lock()
	var p flushPayload
	for scope, cm := range s.counters {
		for key, c := range cm {
			if !c.dirty {
				continue
			}
			ex := "{}"
			if len(c.extra) > 0 {
				if b, err := json.Marshal(c.extra); err == nil {
					ex = string(b)
				}
			}
			p.counters = append(p.counters, struct {
				scope, key string
				val        float64
				extraJSON  string
				updatedAt  string
			}{scope: scope, key: key, val: c.value, extraJSON: ex, updatedAt: c.updatedAt})
			c.dirty = false
		}
	}
	for scope, bm := range s.badges {
		for id, b := range bm {
			if !b.dirty {
				continue
			}
			ul := "{}"
			if len(b.unlocked) > 0 {
				if raw, err := json.Marshal(b.unlocked); err == nil {
					ul = string(raw)
				}
			}
			p.badges = append(p.badges, struct {
				scope, id    string
				tier         int
				progress     float64
				unlockedJSON string
				notified     int
				updatedAt    string
			}{scope: scope, id: id, tier: b.tier, progress: b.progress, unlockedJSON: ul, notified: b.notifiedTier, updatedAt: b.updatedAt})
			b.dirty = false
		}
	}
	for ck := range s.dirtyCursor {
		src, cid, ok := strings.Cut(ck, ":")
		if ok {
			p.cursors = append(p.cursors, struct {
				src, cid string
				seq      int64
			}{src: src, cid: cid, seq: s.cursors[ck]})
		}
		delete(s.dirtyCursor, ck)
	}
	if len(s.dirtyPrefs) > 0 {
		p.prefs = make(map[string]string, len(s.dirtyPrefs))
		for k := range s.dirtyPrefs {
			p.prefs[k] = s.prefs[k]
			delete(s.dirtyPrefs, k)
		}
	}
	s.mu.Unlock()

	if s.store != nil {
		_ = s.store.flush(p)
	}
}

func (s *Service) publishUnlocks(unlocks []UnlockEvent) {
	if s.gw == nil || len(unlocks) == 0 {
		return
	}
	hub := s.gw.Hub()
	if hub == nil {
		return
	}
	for _, u := range unlocks {
		if u.Scope == ScopeGlobal {
			hub.Publish("achievement.unlocked", u)
		}
	}
}

// ---- Metric primitives (mu held) ----

func (s *Service) counterLocked(scope, key string) *counterRow {
	if s.counters[scope] == nil {
		s.counters[scope] = map[string]*counterRow{}
	}
	c := s.counters[scope][key]
	if c == nil {
		c = &counterRow{extra: map[string]any{}}
		s.counters[scope][key] = c
	}
	return c
}

func (s *Service) badgeLocked(scope, id string) *badgeRow {
	if s.badges[scope] == nil {
		s.badges[scope] = map[string]*badgeRow{}
	}
	b := s.badges[scope][id]
	if b == nil {
		b = &badgeRow{unlocked: map[string]TierUnlock{}}
		s.badges[scope][id] = b
	}
	return b
}

func (s *Service) totalXPLocked(scope string) int {
	total := 0
	for _, b := range s.badges[scope] {
		total += CumTierXP(b.tier)
	}
	return total
}

func (s *Service) evalMetricLocked(scope, key string, val float64, atISO, agentID string, silent bool) []UnlockEvent {
	defs := metricToBadges[key]
	if len(defs) == 0 {
		return nil
	}
	var unlocks []UnlockEvent
	for _, d := range defs {
		if scope != ScopeGlobal && d.Scope == ScopeGlobalOnly {
			continue
		}
		b := s.badgeLocked(scope, d.ID)
		oldTier := b.tier
		newTier := d.TierFor(val)
		if val > b.progress {
			b.progress = val
			b.updatedAt = atISO
			b.dirty = true
		}
		if newTier > oldTier {
			prevRank := RankForXP(s.totalXPLocked(scope)).Level
			b.tier = newTier
			b.updatedAt = atISO
			b.dirty = true
			for lv := oldTier + 1; lv <= newTier; lv++ {
				k := strconv.Itoa(lv)
				if _, exists := b.unlocked[k]; !exists {
					b.unlocked[k] = TierUnlock{At: atISO, Agent: agentID}
				}
			}
			newTotalXP := s.totalXPLocked(scope)
			nextRank := RankForXP(newTotalXP).Level
			if !silent && newTier > b.notifiedTier {
				b.notifiedTier = newTier
				ev := UnlockEvent{
					Scope:    scope,
					BadgeID:  d.ID,
					Category: d.Category,
					PrevTier: oldTier,
					NewTier:  newTier,
					XPDelta:  CumTierXP(newTier) - CumTierXP(oldTier),
					TotalXP:  newTotalXP,
					AgentID:  agentID,
					At:       atISO,
				}
				if scope == ScopeGlobal && nextRank > prevRank {
					ev.RankUp = &RankUpInfo{Prev: prevRank, Next: nextRank}
				}
				unlocks = append(unlocks, ev)
			} else if silent {
				b.notifiedTier = newTier
			}
		}
	}
	return unlocks
}

func (s *Service) incLocked(scope, key string, delta float64, atISO, agentID string, silent bool) []UnlockEvent {
	if delta == 0 {
		return nil
	}
	c := s.counterLocked(scope, key)
	c.value += delta
	c.updatedAt = atISO
	c.dirty = true
	return s.evalMetricLocked(scope, key, c.value, atISO, agentID, silent)
}

func (s *Service) incBothLocked(agentID, key string, delta float64, atISO string, silent bool) []UnlockEvent {
	var out []UnlockEvent
	out = append(out, s.incLocked(ScopeGlobal, key, delta, atISO, agentID, silent)...)
	if agentID != "" {
		out = append(out, s.incLocked(agentID, key, delta, atISO, agentID, silent)...)
	}
	return out
}

func (s *Service) setMaxLocked(scope, key string, val float64, atISO, agentID string, silent bool) []UnlockEvent {
	c := s.counterLocked(scope, key)
	if val <= c.value {
		return nil
	}
	c.value = val
	c.updatedAt = atISO
	c.dirty = true
	return s.evalMetricLocked(scope, key, c.value, atISO, agentID, silent)
}

func (s *Service) setMaxBothLocked(agentID, key string, val float64, atISO string, silent bool) []UnlockEvent {
	var out []UnlockEvent
	out = append(out, s.setMaxLocked(ScopeGlobal, key, val, atISO, agentID, silent)...)
	if agentID != "" {
		out = append(out, s.setMaxLocked(agentID, key, val, atISO, agentID, silent)...)
	}
	return out
}

func (s *Service) addUniqueLocked(scope, key, member, atISO, agentID string, silent bool) []UnlockEvent {
	if member == "" {
		return nil
	}
	c := s.counterLocked(scope, key)
	if c.extra == nil {
		c.extra = map[string]any{}
	}
	if _, ok := c.extra[member]; ok {
		return nil
	}
	c.extra[member] = true
	c.value = float64(len(c.extra))
	c.updatedAt = atISO
	c.dirty = true
	return s.evalMetricLocked(scope, key, c.value, atISO, agentID, silent)
}

func (s *Service) addUniqueBothLocked(agentID, key, member, atISO string, silent bool) []UnlockEvent {
	var out []UnlockEvent
	out = append(out, s.addUniqueLocked(ScopeGlobal, key, member, atISO, agentID, silent)...)
	if agentID != "" {
		out = append(out, s.addUniqueLocked(agentID, key, member, atISO, agentID, silent)...)
	}
	return out
}

func (s *Service) applyCustomLocked(ev CustomEvent, silent bool) []UnlockEvent {
	atISO := nowISO(ev.At)
	if ev.Unique != "" {
		return s.addUniqueBothLocked(ev.AgentID, ev.Metric, ev.Unique, atISO, silent)
	}
	if ev.SetMax {
		return s.setMaxBothLocked(ev.AgentID, ev.Metric, ev.Delta, atISO, silent)
	}
	return s.incBothLocked(ev.AgentID, ev.Metric, ev.Delta, atISO, silent)
}

// ---- Session event classification ----

func classifyWorkKind(tool string) string {
	has := func(ps ...string) bool {
		for _, p := range ps {
			if strings.HasPrefix(tool, p) {
				return true
			}
		}
		return false
	}
	switch {
	case has("git_", "edit_file", "write_file", "apply_patch", "bash", "shell", "run_", "job_", "delete_file", "preview_"):
		return "code"
	case has("web_", "read_url", "browser_", "browser", "library_search", "library_read", "history_", "deepwiki"):
		return "research"
	case has("library_save", "show_page", "note_"):
		return "writing"
	case has("task_", "goal_", "followup_", "plan_"):
		return "planning"
	case has("memory_", "team_memory_"):
		return "memory"
	case has("delegate", "handover", "subagent", "spawn_"):
		return "team"
	case has("image_", "video_"):
		return "media"
	case has("computer_"):
		return "computer"
	case has("read_file", "list_dir", "ocr_", "glob", "grep"):
		return "files"
	case strings.Contains(tool, "__"):
		return "connectors"
	}
	return ""
}

func (s *Service) trackActiveDayLocked(scope, day, atISO, agentID string, silent bool) []UnlockEvent {
	var unlocks []UnlockEvent
	c := s.counterLocked(scope, "active_days_set")
	if c.extra == nil {
		c.extra = map[string]any{}
	}
	if _, seen := c.extra[day]; !seen {
		c.extra[day] = true
		c.value = float64(len(c.extra))
		c.updatedAt = atISO
		c.dirty = true
		best := computeBestStreak(c.extra)
		unlocks = append(unlocks, s.setMaxLocked(scope, "best_streak_days", float64(best), atISO, agentID, silent)...)
	}

	// Best single-day turns sprint
	dc := s.counterLocked(scope, "day_turns_map")
	if dc.extra == nil {
		dc.extra = map[string]any{}
	}
	cur := 0.0
	if raw, ok := dc.extra[day]; ok {
		switch v := raw.(type) {
		case float64:
			cur = v
		case int:
			cur = float64(v)
		}
	}
	cur++
	dc.extra[day] = cur
	// Trim old days beyond 60 entries to keep JSON tiny
	if len(dc.extra) > 60 {
		keys := make([]string, 0, len(dc.extra))
		for k := range dc.extra {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, old := range keys[:len(keys)-30] {
			delete(dc.extra, old)
		}
	}
	dc.updatedAt = atISO
	dc.dirty = true
	unlocks = append(unlocks, s.setMaxLocked(scope, "best_day_turns", cur, atISO, agentID, silent)...)
	return unlocks
}

func computeBestStreak(daysMap map[string]any) int {
	if len(daysMap) == 0 {
		return 0
	}
	days := make([]string, 0, len(daysMap))
	for d := range daysMap {
		days = append(days, d)
	}
	sort.Strings(days)
	best, run := 0, 0
	var prev time.Time
	for _, d := range days {
		ts, err := time.ParseInLocation("2006-01-02", d, time.Local)
		if err != nil {
			continue
		}
		if run > 0 && int(math.Round(ts.Sub(prev).Hours()/24)) == 1 {
			run++
		} else {
			run = 1
		}
		if run > best {
			best = run
		}
		prev = ts
	}
	return best
}

func (s *Service) trackApprovalWeekLocked(scope, week string, rejected bool, atISO, agentID string, silent bool) []UnlockEvent {
	c := s.counterLocked(scope, "approval_weeks_map")
	if c.extra == nil {
		c.extra = map[string]any{}
	}
	decidedKey := week + ":d"
	rejKey := week + ":r"
	asInt := func(k string) int {
		if raw, ok := c.extra[k]; ok {
			switch v := raw.(type) {
			case float64:
				return int(v)
			case int:
				return v
			}
		}
		return 0
	}
	d := asInt(decidedKey) + 1
	r := asInt(rejKey)
	if rejected {
		r++
	}
	c.extra[decidedKey] = float64(d)
	c.extra[rejKey] = float64(r)
	c.updatedAt = atISO
	c.dirty = true

	// Count weeks with >= 3 decisions and 0 rejections
	seenWeeks := map[string]bool{}
	for k := range c.extra {
		if wk, _, ok := strings.Cut(k, ":"); ok {
			seenWeeks[wk] = true
		}
	}
	cleanWeeks := 0
	for wk := range seenWeeks {
		if asInt(wk+":d") >= 3 && asInt(wk+":r") == 0 {
			cleanWeeks++
		}
	}
	return s.setMaxLocked(scope, "clean_approval_weeks", float64(cleanWeeks), atISO, agentID, silent)
}

func (s *Service) applySessionEvent(sessID string, e session.Event, silent bool) []UnlockEvent {
	var unlocks []UnlockEvent
	ts := e.Time
	if ts.IsZero() {
		ts = s.now()
	}
	local := ts.In(time.Local)
	atISO := nowISO(ts)
	day := local.Format("2006-01-02")
	yr, wk := local.ISOWeek()
	week := fmt.Sprintf("%04d-W%02d", yr, wk)
	ag := e.Agent

	switch e.Type {
	case session.TypeCreated:
		var m struct {
			ForkOf string `json:"forkOf"`
		}
		if e.Decode(&m) == nil && m.ForkOf != "" {
			unlocks = append(unlocks, s.incLocked(ScopeGlobal, "session_forks", 1, atISO, ag, silent)...)
		}

	case session.TypeUserMessage:
		var u session.UserMessage
		if e.Decode(&u) == nil {
			if len(u.Use) > 0 {
				unlocks = append(unlocks, s.incBothLocked(ag, "slash_uses", 1, atISO, silent)...)
				for _, inv := range u.Use {
					if inv.Kind == session.InvokeSkill && inv.Name != "" {
						unlocks = append(unlocks, s.addUniqueBothLocked(ag, "skills_unique", inv.Name, atISO, silent)...)
					}
				}
			}
			if len(u.Attachments) > 0 {
				unlocks = append(unlocks, s.incBothLocked(ag, "docs_and_attachments", float64(len(u.Attachments)), atISO, silent)...)
			}
		}

	case session.TypeTurnEnd:
		var d struct {
			Status string `json:"status"`
			Tag    string `json:"tag"`
		}
		if e.Decode(&d) == nil && d.Status == "completed" {
			unlocks = append(unlocks, s.incBothLocked(ag, "turns_completed", 1, atISO, silent)...)
			unlocks = append(unlocks, s.trackActiveDayLocked(ScopeGlobal, day, atISO, ag, silent)...)
			if ag != "" {
				unlocks = append(unlocks, s.trackActiveDayLocked(ag, day, atISO, ag, silent)...)
				if tc := s.counterLocked(ag, "turns_completed"); tc.value >= 5 {
					unlocks = append(unlocks, s.addUniqueLocked(ScopeGlobal, "active_agents_unique", ag, atISO, ag, silent)...)
				}
			}
			// Session depth marathon
			s.sessTurns[sessID]++
			unlocks = append(unlocks, s.setMaxBothLocked(ag, "longest_session_turns", float64(s.sessTurns[sessID]), atISO, silent)...)

			// Secret time-of-day & weekend Easter eggs
			h := local.Hour()
			if h >= 0 && h < 5 {
				unlocks = append(unlocks, s.incBothLocked(ag, "night_turns", 1, atISO, silent)...)
			} else if h >= 5 && (h < 7 || (h == 7 && local.Minute() < 30)) {
				unlocks = append(unlocks, s.incBothLocked(ag, "dawn_turns", 1, atISO, silent)...)
			}
			wd := local.Weekday()
			if wd == time.Saturday || wd == time.Sunday {
				unlocks = append(unlocks, s.incBothLocked(ag, "weekend_turns", 1, atISO, silent)...)
			}
			// Failover recovery Easter egg
			if s.sessFailover[sessID] {
				s.sessFailover[sessID] = false
				unlocks = append(unlocks, s.incBothLocked(ag, "failover_recoveries", 1, atISO, silent)...)
			}
			// Channel turns (session id starting with ch_ or tagged)
			if strings.HasPrefix(sessID, "ch_") || strings.HasPrefix(sessID, "channel_") {
				unlocks = append(unlocks, s.incBothLocked(ag, "channel_actions", 1, atISO, silent)...)
			}
			if d.Tag == "heartbeat" {
				unlocks = append(unlocks, s.incBothLocked(ag, "heartbeat_runs", 1, atISO, silent)...)
				s.autonomyStreak++
				unlocks = append(unlocks, s.setMaxLocked(ScopeGlobal, "autonomy_best_streak", float64(s.autonomyStreak), atISO, ag, silent)...)
			}
		} else if d.Tag == "heartbeat" && d.Status == "failed" {
			s.autonomyStreak = 0
		}

	case session.TypeAssistantMessage:
		var m session.AssistantMessage
		if e.Decode(&m) == nil {
			toks := float64(m.Usage.InputTokens + m.Usage.OutputTokens)
			if toks > 0 {
				unlocks = append(unlocks, s.incBothLocked(ag, "tokens_total", toks, atISO, silent)...)
			}
			if m.Model.Model != "" {
				modelRef := m.Model.Model
				if m.Model.Provider != "" {
					modelRef = m.Model.Provider + "/" + m.Model.Model
				}
				unlocks = append(unlocks, s.addUniqueBothLocked(ag, "models_unique", modelRef, atISO, silent)...)
			}
		}

	case session.TypeToolResult:
		var r llm.ToolResult
		if e.Decode(&r) != nil || r.Name == "" {
			return nil
		}
		if r.IsError {
			s.toolCombo[ScopeGlobal] = 0
			if ag != "" {
				s.toolCombo[ag] = 0
			}
			return nil
		}
		unlocks = append(unlocks, s.incBothLocked(ag, "tool_success", 1, atISO, silent)...)
		// Error-free tool combo Easter egg
		s.toolCombo[ScopeGlobal]++
		unlocks = append(unlocks, s.setMaxLocked(ScopeGlobal, "best_tool_combo", float64(s.toolCombo[ScopeGlobal]), atISO, ag, silent)...)
		if ag != "" {
			s.toolCombo[ag]++
			unlocks = append(unlocks, s.setMaxLocked(ag, "best_tool_combo", float64(s.toolCombo[ag]), atISO, ag, silent)...)
		}

		if k := classifyWorkKind(r.Name); k != "" {
			unlocks = append(unlocks, s.addUniqueBothLocked(ag, "work_kinds_unique", k, atISO, silent)...)
		}
		if strings.Contains(r.Name, "__") {
			unlocks = append(unlocks, s.incBothLocked(ag, "mcp_calls", 1, atISO, silent)...)
		}

		switch r.Name {
		case "edit_file", "write_file", "apply_patch", "git_hunk_apply":
			unlocks = append(unlocks, s.incBothLocked(ag, "code_edits", 1, atISO, silent)...)
		case "grep_search", "glob_files", "read_file":
			unlocks = append(unlocks, s.incBothLocked(ag, "code_searches", 1, atISO, silent)...)
		case "bash", "job_output":
			unlocks = append(unlocks, s.incBothLocked(ag, "shell_runs", 1, atISO, silent)...)
		case "git_commit", "git_push":
			unlocks = append(unlocks, s.incBothLocked(ag, "git_commits", 1, atISO, silent)...)
		case "git_pr_create", "git_pr_review", "git_pr_merge":
			unlocks = append(unlocks, s.incBothLocked(ag, "git_prs", 1, atISO, silent)...)
		case "git_worktree_spawn", "git_conflict_resolve":
			unlocks = append(unlocks, s.incBothLocked(ag, "git_worktrees", 1, atISO, silent)...)
		case "plan_propose":
			unlocks = append(unlocks, s.incBothLocked(ag, "plans_approved", 1, atISO, silent)...)
		case "goal_complete":
			unlocks = append(unlocks, s.incBothLocked(ag, "goals_completed", 1, atISO, silent)...)
		case "goal_checkpoint":
			unlocks = append(unlocks, s.incBothLocked(ag, "goal_checkpoints", 1, atISO, silent)...)
		case "task_plan", "task_add":
			unlocks = append(unlocks, s.incBothLocked(ag, "tasks_planned", 1, atISO, silent)...)
		case "task_update":
			if strings.Contains(strings.ToLower(r.Content), "done") || strings.Contains(strings.ToLower(r.Content), "completed") {
				unlocks = append(unlocks, s.incBothLocked(ag, "tasks_completed", 1, atISO, silent)...)
			}
		case "ask_user":
			unlocks = append(unlocks, s.incBothLocked(ag, "clarifications", 1, atISO, silent)...)
		case "memory_add":
			unlocks = append(unlocks, s.incBothLocked(ag, "memories_added", 1, atISO, silent)...)
		case "memory_search", "history_search", "history_read":
			unlocks = append(unlocks, s.incBothLocked(ag, "memory_recalls", 1, atISO, silent)...)
		case "team_memory_add":
			unlocks = append(unlocks, s.incBothLocked(ag, "team_memories_added", 1, atISO, silent)...)
		case "library_save":
			unlocks = append(unlocks, s.incBothLocked(ag, "library_saved", 1, atISO, silent)...)
		case "library_search", "library_read":
			unlocks = append(unlocks, s.incBothLocked(ag, "library_reads", 1, atISO, silent)...)
		case "task_progress", "note_read":
			unlocks = append(unlocks, s.incBothLocked(ag, "working_notes", 1, atISO, silent)...)
		case "delegate":
			unlocks = append(unlocks, s.incBothLocked(ag, "subagent_delegations", 1, atISO, silent)...)
		case "handover":
			unlocks = append(unlocks, s.incBothLocked(ag, "channel_actions", 1, atISO, silent)...)
		case "lark_cli", "lark_skill":
			unlocks = append(unlocks, s.incBothLocked(ag, "im_interactions", 1, atISO, silent)...)
		case "skill_load":
			unlocks = append(unlocks, s.addUniqueBothLocked(ag, "skills_unique", strings.TrimSpace(r.Content[:min(len(r.Content), 48)]), atISO, silent)...)
		case "show_page", "preview_open":
			unlocks = append(unlocks, s.incBothLocked(ag, "artifacts_created", 1, atISO, silent)...)
		case "image_generate", "video_generate":
			unlocks = append(unlocks, s.incBothLocked(ag, "media_generated", 1, atISO, silent)...)
		default:
			switch {
			case r.Name == "browser" || strings.HasPrefix(r.Name, "browser_"):
				unlocks = append(unlocks, s.incBothLocked(ag, "browser_calls", 1, atISO, silent)...)
			case strings.HasPrefix(r.Name, "computer_"):
				unlocks = append(unlocks, s.incBothLocked(ag, "computer_calls", 1, atISO, silent)...)
			case strings.HasPrefix(r.Name, "artideck_") || strings.HasPrefix(r.Name, "openartifact_") || strings.HasPrefix(r.Name, "artifact_"):
				unlocks = append(unlocks, s.incBothLocked(ag, "artifacts_created", 1, atISO, silent)...)
			case strings.HasPrefix(r.Name, "agentdocs_") || strings.HasPrefix(r.Name, "docs_"):
				unlocks = append(unlocks, s.incBothLocked(ag, "docs_and_attachments", 1, atISO, silent)...)
			}
		}

	case session.TypeCompaction:
		unlocks = append(unlocks, s.incBothLocked(ag, "compactions", 1, atISO, silent)...)

	case session.TypeApprovalDecided:
		var d struct {
			Outcome string `json:"outcome"`
		}
		if e.Decode(&d) == nil && (d.Outcome == "allowed-once" || d.Outcome == "rejected") {
			rej := d.Outcome == "rejected"
			unlocks = append(unlocks, s.trackApprovalWeekLocked(ScopeGlobal, week, rej, atISO, ag, silent)...)
			if ag != "" {
				unlocks = append(unlocks, s.trackApprovalWeekLocked(ag, week, rej, atISO, ag, silent)...)
			}
		}

	case session.TypeReaction, session.TypePin:
		unlocks = append(unlocks, s.incLocked(ScopeGlobal, "reactions_and_pins", 1, atISO, ag, silent)...)

	case session.TypeModelSwitched:
		s.sessFailover[sessID] = true

	case "session/rewind", "rewind":
		unlocks = append(unlocks, s.incBothLocked(ag, "rewinds", 1, atISO, silent)...)

	case "arena/picked":
		unlocks = append(unlocks, s.incLocked(ScopeGlobal, "arena_picks", 1, atISO, ag, silent)...)

	case "media/generated":
		unlocks = append(unlocks, s.incBothLocked(ag, "media_generated", 1, atISO, silent)...)

	case "preview/opened":
		unlocks = append(unlocks, s.incBothLocked(ag, "artifacts_created", 1, atISO, silent)...)

	case "goal/status":
		var g struct {
			Status string `json:"status"`
		}
		if e.Decode(&g) == nil && g.Status == "completed" {
			unlocks = append(unlocks, s.incBothLocked(ag, "goals_completed", 1, atISO, silent)...)
		}

	case "goal/checkpoint":
		unlocks = append(unlocks, s.incBothLocked(ag, "goal_checkpoints", 1, atISO, silent)...)

	case "board/task":
		var bt struct {
			Status string `json:"status"`
		}
		if e.Decode(&bt) == nil && (bt.Status == "done" || bt.Status == "completed") {
			unlocks = append(unlocks, s.incBothLocked(ag, "tasks_completed", 1, atISO, silent)...)
		}

	case "routine/run":
		unlocks = append(unlocks, s.incBothLocked(ag, "routine_runs", 1, atISO, silent)...)
		s.autonomyStreak++
		unlocks = append(unlocks, s.setMaxLocked(ScopeGlobal, "autonomy_best_streak", float64(s.autonomyStreak), atISO, ag, silent)...)

	case "workflow/run":
		unlocks = append(unlocks, s.incLocked(ScopeGlobal, "workflow_runs", 1, atISO, ag, silent)...)
		s.autonomyStreak++
		unlocks = append(unlocks, s.setMaxLocked(ScopeGlobal, "autonomy_best_streak", float64(s.autonomyStreak), atISO, ag, silent)...)
	}

	return unlocks
}

// ---- Read / Query APIs ----

func (s *Service) pinnedLocked() []string {
	raw := s.prefs["pinned"]
	if raw == "" {
		return []string{}
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return []string{}
	}
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if d, ok := LookupBadge(id); ok && !seen[d.ID] && len(out) < 5 {
			seen[d.ID] = true
			out = append(out, d.ID)
		}
	}
	return out
}

// SetPinned saves up to 5 pinned badge IDs for the Showcase.
func (s *Service) SetPinned(ids []string) []string {
	s.mu.Lock()
	out := make([]string, 0, 5)
	seen := map[string]bool{}
	for _, id := range ids {
		if d, ok := LookupBadge(id); ok && !seen[d.ID] && len(out) < 5 {
			seen[d.ID] = true
			out = append(out, d.ID)
		}
	}
	raw, _ := json.Marshal(out)
	s.prefs["pinned"] = string(raw)
	s.dirtyPrefs["pinned"] = true
	s.mu.Unlock()
	s.flushNow()
	return out
}

// MarkSeen records the last-viewed timestamp to clear the unread indicator.
func (s *Service) MarkSeen() {
	s.mu.Lock()
	s.prefs["last_seen"] = nowISO(s.now())
	s.dirtyPrefs["last_seen"] = true
	s.mu.Unlock()
	s.flushNow()
}

func (s *Service) buildBadgeViewLocked(scope string, d BadgeDef, pinSet map[string]bool) BadgeView {
	b := s.badges[scope][d.ID]
	tier := 0
	progress := 0.0
	var unlocked map[string]TierUnlock
	updatedAt := ""
	if b != nil {
		tier = b.tier
		progress = b.progress
		updatedAt = b.updatedAt
		if len(b.unlocked) > 0 {
			unlocked = make(map[string]TierUnlock, len(b.unlocked))
			for k, v := range b.unlocked {
				unlocked[k] = v
			}
		}
	} else if c := s.counters[scope][d.Metric]; c != nil {
		progress = c.value
		tier = d.TierFor(progress)
	}
	hiddenLocked := d.Hidden && tier == 0
	view := BadgeView{
		ID:            d.ID,
		Category:      d.Category,
		Scope:         d.Scope,
		Tier:          tier,
		MaxTier:       MaxTier,
		Progress:      progress,
		NextGoal:      d.NextGoal(tier),
		Thresholds:    d.Thresholds,
		Unit:          d.Unit,
		XP:            CumTierXP(tier),
		Hidden:        d.Hidden,
		HiddenLocked:  hiddenLocked,
		UnlockedTiers: unlocked,
		Pinned:        pinSet[d.ID],
		UpdatedAt:     updatedAt,
		LegacyAlias:   d.LegacyAlias,
	}
	if hiddenLocked {
		view.Progress = 0
		view.NextGoal = 0
		view.Thresholds = [MaxTier]float64{}
	}
	return view
}

// Snapshot returns the full achievement hall view for global or a single agent.
func (s *Service) Snapshot(scope string) SnapshotResponse {
	if scope == "" || scope == "all" {
		scope = ScopeGlobal
	}
	scope = strings.TrimPrefix(scope, "agent:")

	s.mu.Lock()
	defer s.mu.Unlock()

	pinned := s.pinnedLocked()
	pinSet := make(map[string]bool, len(pinned))
	for _, id := range pinned {
		pinSet[id] = true
	}

	lastSeen := s.prefs["last_seen"]
	unread := 0
	if scope == ScopeGlobal {
		for _, b := range s.badges[ScopeGlobal] {
			for _, u := range b.unlocked {
				if u.At != "" && (lastSeen == "" || u.At > lastSeen) {
					unread++
					break
				}
			}
		}
	}

	var badges []BadgeView
	var tierCounts [MaxTier + 1]int
	earnedCount := 0
	tiersUnlocked := 0
	totalXP := 0

	for _, d := range Catalog {
		if scope != ScopeGlobal && d.Scope == ScopeGlobalOnly {
			continue
		}
		v := s.buildBadgeViewLocked(scope, d, pinSet)
		badges = append(badges, v)
		tierCounts[v.Tier]++
		if v.Tier > 0 {
			earnedCount++
			tiersUnlocked += v.Tier
			totalXP += v.XP
		}
	}

	// Build selectable agents summary
	agentMap := map[string]string{}
	if s.agents != nil {
		for _, a := range s.agents.List() {
			sp := a.Spec()
			if sp.Kind != "chat" {
				agentMap[a.ID()] = sp.Name
			}
		}
	}
	for sc := range s.badges {
		if sc != ScopeGlobal {
			if _, ok := agentMap[sc]; !ok {
				agentMap[sc] = sc
			}
		}
	}
	agents := make([]AgentSummary, 0, len(agentMap))
	for aid, name := range agentMap {
		axp := 0
		aEarned := 0
		for _, d := range Catalog {
			if d.Scope == ScopeGlobalOnly {
				continue
			}
			if b := s.badges[aid][d.ID]; b != nil && b.tier > 0 {
				aEarned++
				axp += CumTierXP(b.tier)
			}
		}
		agents = append(agents, AgentSummary{ID: aid, Name: name, XP: axp, EarnedCount: aEarned})
	}
	sort.Slice(agents, func(i, j int) bool {
		if agents[i].XP != agents[j].XP {
			return agents[i].XP > agents[j].XP
		}
		return agents[i].Name < agents[j].Name
	})

	rank := RankForXP(totalXP)
	rank.MaxXP = len(badges) * CumTierXP(MaxTier)

	return SnapshotResponse{
		Scope:         scope,
		Ready:         s.ready.Load(),
		Rank:          rank,
		EarnedCount:   earnedCount,
		TotalCount:    len(badges),
		TiersUnlocked: tiersUnlocked,
		TiersTotal:    len(badges) * MaxTier,
		TierCounts:    tierCounts,
		Pinned:        pinned,
		Unread:        unread,
		Agents:        agents,
		Badges:        badges,
	}
}

// Detail returns one badge's 5-tier progression plus per-agent contribution shares.
func (s *Service) Detail(badgeID string) (*BadgeDetailResponse, error) {
	d, ok := LookupBadge(badgeID)
	if !ok {
		return nil, fmt.Errorf("unknown badge %q", badgeID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pinned := s.pinnedLocked()
	pinSet := make(map[string]bool, len(pinned))
	for _, id := range pinned {
		pinSet[id] = true
	}
	view := s.buildBadgeViewLocked(ScopeGlobal, d, pinSet)

	var contribs []AgentContribution
	if d.Scope == ScopeAgentGlobal && !view.HiddenLocked {
		nameOf := func(id string) string {
			if s.agents != nil {
				if a, ok := s.agents.Get(id); ok {
					return a.Spec().Name
				}
			}
			return id
		}
		sum := 0.0
		for sc, bm := range s.badges {
			if sc == ScopeGlobal {
				continue
			}
			if b := bm[d.ID]; b != nil && b.progress > 0 {
				sum += b.progress
				contribs = append(contribs, AgentContribution{
					AgentID:  sc,
					Name:     nameOf(sc),
					Progress: b.progress,
					Tier:     b.tier,
				})
			}
		}
		sort.Slice(contribs, func(i, j int) bool {
			if contribs[i].Progress != contribs[j].Progress {
				return contribs[i].Progress > contribs[j].Progress
			}
			return contribs[i].Name < contribs[j].Name
		})
		if len(contribs) > 8 {
			contribs = contribs[:8]
		}
		if sum > 0 {
			for i := range contribs {
				contribs[i].Share = contribs[i].Progress / sum
			}
		}
	}
	if contribs == nil {
		contribs = []AgentContribution{}
	}
	return &BadgeDetailResponse{Badge: view, Contributors: contribs}, nil
}

// AgentProfileBadges returns the upgraded badge list for an agent's Profile section.
// It prioritizes earned badges sorted by highest tier, plus the closest next-unlock badges.
func (s *Service) AgentProfileBadges(agentID string) []ProfileBadgeView {
	s.mu.Lock()
	defer s.mu.Unlock()

	var earned []ProfileBadgeView
	var inProg []ProfileBadgeView

	for _, d := range Catalog {
		if d.Scope == ScopeGlobalOnly {
			continue
		}
		b := s.badges[agentID][d.ID]
		tier := 0
		prog := 0.0
		at := ""
		if b != nil {
			tier = b.tier
			prog = b.progress
			if u, ok := b.unlocked[strconv.Itoa(tier)]; ok {
				at = u.At
			}
		}
		if d.Hidden && tier == 0 {
			continue
		}
		next := d.NextGoal(tier)
		v := ProfileBadgeView{
			ID:       d.ID,
			Earned:   tier > 0,
			Progress: int(math.Floor(prog)),
			Goal:     int(math.Ceil(d.Thresholds[0])),
			At:       at,
			Tier:     tier,
			MaxTier:  MaxTier,
			NextGoal: int(math.Ceil(next)),
			XP:       CumTierXP(tier),
			Category: d.Category,
		}
		if tier > 0 {
			earned = append(earned, v)
		} else {
			inProg = append(inProg, v)
		}
	}

	sort.Slice(earned, func(i, j int) bool {
		if earned[i].Tier != earned[j].Tier {
			return earned[i].Tier > earned[j].Tier
		}
		return earned[i].Progress > earned[j].Progress
	})
	sort.Slice(inProg, func(i, j int) bool {
		ri := 0.0
		if inProg[i].Goal > 0 {
			ri = float64(inProg[i].Progress) / float64(inProg[i].Goal)
		}
		rj := 0.0
		if inProg[j].Goal > 0 {
			rj = float64(inProg[j].Progress) / float64(inProg[j].Goal)
		}
		if ri != rj {
			return ri > rj
		}
		return inProg[i].ID < inProg[j].ID
	})

	out := make([]ProfileBadgeView, 0, len(earned)+6)
	out = append(out, earned...)
	need := max(0, 8-len(earned))
	if need > len(inProg) {
		need = len(inProg)
	}
	out = append(out, inProg[:need]...)
	return out
}
