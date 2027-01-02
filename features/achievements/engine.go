package achievements

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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
	Rarity        Rarity                `json:"rarity"`
	Sets          []string              `json:"sets,omitempty"`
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
	Scope         string           `json:"scope"`
	Ready         bool             `json:"ready"`
	Rank          RankState        `json:"rank"`
	EarnedCount   int              `json:"earnedCount"`
	TotalCount    int              `json:"totalCount"`
	TiersUnlocked int              `json:"tiersUnlocked"`
	TiersTotal    int              `json:"tiersTotal"`
	TierCounts    [MaxTier + 1]int `json:"tierCounts"`
	Pinned        []string         `json:"pinned"`
	Unread        int              `json:"unread"`
	Agents        []AgentSummary   `json:"agents"`
	Badges        []BadgeView      `json:"badges"`
	Sets          []SetView        `json:"sets"`
	Quests        *QuestBoard      `json:"quests,omitempty"`
	Title         string           `json:"title"`
	Titles        []TitleView      `json:"titles,omitempty"`
	Journal       []JournalEntry   `json:"journal"`
	XPBreakdown   XPBreakdown      `json:"xpBreakdown"`
}

// XPBreakdown shows where a scope's XP comes from.
type XPBreakdown struct {
	Badges int `json:"badges"`
	Sets   int `json:"sets"`
	Quests int `json:"quests"`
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

// Unlock event kinds.
const (
	KindBadge = "badge" // a badge reached a new tier
	KindSet   = "set"   // a constellation reached a new level
	KindQuest = "quest" // a weekly bounty is ready to claim
	KindRank  = "rank"  // a commander rank-up not tied to a badge
)

// UnlockEvent is broadcast over SSE ("achievement.unlocked") on tier unlock/upgrade.
type UnlockEvent struct {
	Kind     string      `json:"kind"`
	Scope    string      `json:"scope"`
	BadgeID  string      `json:"badgeId,omitempty"`
	SetID    string      `json:"setId,omitempty"`
	QuestID  string      `json:"questId,omitempty"`
	Goal     float64     `json:"goal,omitempty"` // bounty target
	Category Category    `json:"category,omitempty"`
	PrevTier int         `json:"prevTier"`
	NewTier  int         `json:"newTier"`
	XPDelta  int         `json:"xpDelta"`
	TotalXP  int         `json:"totalXp"`
	RankUp   *RankUpInfo `json:"rankUp,omitempty"`
	AgentID  string      `json:"agentId,omitempty"`
	Agent    string      `json:"agent,omitempty"` // gateway SSE routing key
	At       string      `json:"at"`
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
	apply     func() []UnlockEvent // runs on the worker with mu held
}

// Service manages incremental achievement tracking, SQLite storage, and queries.
type Service struct {
	store    *sqliteStore
	sessions *session.Store
	agents   *agent.Registry
	gw       *gateway.Gateway
	now      func() time.Time

	flushMu     sync.Mutex
	mu          sync.Mutex
	counters    map[string]map[string]*counterRow
	badges      map[string]map[string]*badgeRow
	cursors     map[string]int64
	dirtyCursor map[string]bool
	prefs       map[string]string
	dirtyPrefs  map[string]bool

	llms *llm.Registry

	// Per-session ephemeral tracking (rebuilt from the log on backfill).
	sess           map[string]*sessState
	toolCombo      map[string]int // scope → current error-free tool streak
	autonomyStreak int
	boardStatus    map[string]string // session|task → last status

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
		sess:        map[string]*sessState{},
		toolCombo:   map[string]int{},
		boardStatus: map[string]string{},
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
			s.flushMu.Lock()
			if s.store != nil {
				_ = s.store.close()
				s.store = nil
			}
			s.flushMu.Unlock()
			return
		case <-ticker.C:
			s.flushNow()
		case it := <-s.queue:
			unlocks := s.applyItem(it)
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

// applyItem applies one queued item under the lock and returns the unlocks
// it caused; the deferred unlock keeps a panic from leaving the service
// locked when the worker is restarted.
func (s *Service) applyItem(it queuedItem) (unlocks []UnlockEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	} else if it.apply != nil {
		unlocks = append(unlocks, it.apply()...)
	}
	unlocks = append(unlocks, s.checkQuestsLocked(false)...)
	return unlocks
}

func (s *Service) catchUpAll(ctx context.Context) {
	if s.sessions == nil {
		return
	}
	s.mu.Lock()
	hadBefore := s.prefs["backfilled"] == "1"
	s.mu.Unlock()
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
	ck := "session:" + sessID
	cur := s.cursors[ck]
	// nothing new since the stored cursor: the log is not read at all
	last, err := s.sessions.LastSeq(sessID)
	if err != nil || last <= cur {
		return nil
	}
	var unlocks []UnlockEvent
	_ = s.sessions.Scan(sessID, cur, func(e session.Event) bool {
		if e.Seq > cur {
			unlocks = append(unlocks, s.applySessionEvent(sessID, e, silent)...)
			cur = e.Seq
		}
		return true
	})
	if cur > s.cursors[ck] {
		s.cursors[ck] = cur
		s.dirtyCursor[ck] = true
	}
	return unlocks
}

func (s *Service) flushNow() {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	if s.store == nil {
		return
	}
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

	if err := s.store.flush(p); err != nil {
		slog.Warn("achievements: sqlite flush failed; restoring dirty flags", "err", err)
		s.mu.Lock()
		for _, c := range p.counters {
			if row := s.counters[c.scope][c.key]; row != nil {
				row.dirty = true
			}
		}
		for _, b := range p.badges {
			if row := s.badges[b.scope][b.id]; row != nil {
				row.dirty = true
			}
		}
		for _, cur := range p.cursors {
			s.dirtyCursor[cur.src+":"+cur.cid] = true
		}
		for k := range p.prefs {
			s.dirtyPrefs[k] = true
		}
		s.mu.Unlock()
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
			if u.Agent == "" && u.AgentID != "" {
				u.Agent = u.AgentID
			}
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
	if c.extra == nil {
		c.extra = map[string]any{}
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

func (s *Service) badgeXPLocked(scope string) int {
	total := 0
	for id, b := range s.badges[scope] {
		if _, ok := catalogByID[id]; ok {
			total += CumTierXP(b.tier)
		}
	}
	return total
}

// totalXPLocked is badge XP plus constellation XP, plus claimed bounty XP
// for the workspace scope.
func (s *Service) totalXPLocked(scope string) int {
	total := s.badgeXPLocked(scope) + s.setXPLocked(scope)
	if scope == ScopeGlobal {
		total += s.questXPLocked()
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
		if newTier <= oldTier {
			continue
		}
		prevRank := RankForXP(s.totalXPLocked(scope)).Level
		prevSets := map[string]int{}
		for _, sid := range badgeToSets[d.ID] {
			prevSets[sid] = s.setLevelLocked(scope, setByID[sid])
		}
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
		if silent {
			b.notifiedTier = newTier
			continue
		}
		var rankUp *RankUpInfo
		if scope == ScopeGlobal && nextRank > prevRank {
			rankUp = &RankUpInfo{Prev: prevRank, Next: nextRank}
		}
		if newTier > b.notifiedTier {
			b.notifiedTier = newTier
			unlocks = append(unlocks, UnlockEvent{
				Kind:     KindBadge,
				Scope:    scope,
				BadgeID:  d.ID,
				Category: d.Category,
				PrevTier: oldTier,
				NewTier:  newTier,
				XPDelta:  CumTierXP(newTier) - CumTierXP(oldTier),
				TotalXP:  newTotalXP,
				RankUp:   rankUp,
				AgentID:  agentID,
				Agent:    agentID,
				At:       atISO,
			})
			rankUp = nil
		}
		for _, sid := range badgeToSets[d.ID] {
			now := s.setLevelLocked(scope, setByID[sid])
			if now > prevSets[sid] {
				unlocks = append(unlocks, UnlockEvent{
					Kind:     KindSet,
					Scope:    scope,
					SetID:    sid,
					PrevTier: prevSets[sid],
					NewTier:  now,
					XPDelta:  SetXP[now] - SetXP[prevSets[sid]],
					TotalXP:  newTotalXP,
					RankUp:   rankUp,
					AgentID:  agentID,
					Agent:    agentID,
					At:       atISO,
				})
				rankUp = nil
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

func (s *Service) trackActiveDayLocked(scope, day, week, atISO, agentID string, silent bool) []UnlockEvent {
	var unlocks []UnlockEvent
	if best, added := s.markDayLocked(scope, "active_days_set", day, atISO); added {
		unlocks = append(unlocks, s.setMaxLocked(scope, "best_streak_days", float64(best), atISO, agentID, silent)...)
		total := s.counterLocked(scope, "active_days_set").value
		unlocks = append(unlocks, s.setMaxLocked(scope, "active_days_total", total, atISO, agentID, silent)...)
	}
	wc := s.counterLocked(scope, "active_weeks_set")
	if _, seen := wc.extra[week]; !seen {
		wc.extra[week] = true
		wc.value = float64(len(wc.extra))
		wc.updatedAt = atISO
		wc.dirty = true
		unlocks = append(unlocks, s.setMaxLocked(scope, "best_streak_weeks", float64(computeBestWeekStreak(wc.extra)), atISO, agentID, silent)...)
	}

	// Distinct agents at work on one day (workspace only)
	if scope == ScopeGlobal && agentID != "" {
		ac := s.counterLocked(scope, "day_agents_map")
		k := day + "|" + agentID
		if _, seen := ac.extra[k]; !seen {
			ac.extra[k] = true
			n := 0
			for key := range ac.extra {
				if strings.HasPrefix(key, day+"|") {
					n++
				}
			}
			if len(ac.extra) > 400 {
				for key := range ac.extra {
					if !strings.HasPrefix(key, day+"|") {
						delete(ac.extra, key)
					}
				}
			}
			ac.updatedAt = atISO
			ac.dirty = true
			unlocks = append(unlocks, s.setMaxLocked(scope, "day_agents_best", float64(n), atISO, agentID, silent)...)
		}
	}

	// Best single-day turns sprint
	dc := s.counterLocked(scope, "day_turns_map")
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

// computeBestWeekStreak finds the longest run of consecutive ISO weeks.
func computeBestWeekStreak(weeks map[string]any) int {
	var mondays []time.Time
	for w := range weeks {
		var y, n int
		if _, err := fmt.Sscanf(w, "%04d-W%02d", &y, &n); err != nil {
			continue
		}
		// ISO week 1 contains Jan 4th.
		jan4 := time.Date(y, 1, 4, 12, 0, 0, 0, time.UTC)
		wd := int(jan4.Weekday())
		if wd == 0 {
			wd = 7
		}
		mondays = append(mondays, jan4.AddDate(0, 0, 1-wd+(n-1)*7))
	}
	sort.Slice(mondays, func(i, j int) bool { return mondays[i].Before(mondays[j]) })
	best, run := 0, 0
	for i, m := range mondays {
		if i > 0 && m.Sub(mondays[i-1]).Hours() > 24*6 && m.Sub(mondays[i-1]).Hours() < 24*8 {
			run++
		} else {
			run = 1
		}
		best = max(best, run)
	}
	return best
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
		Rarity:        d.Rarity,
		Sets:          badgeToSets[d.ID],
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

func (s *Service) buildFilteredBadgeViewLocked(d BadgeDef, allowedAgents []string, pinSet map[string]bool) BadgeView {
	var tier int
	var progress float64
	var unlocked map[string]TierUnlock
	var updatedAt string
	if d.Scope != ScopeGlobalOnly {
		for _, aid := range allowedAgents {
			b := s.badges[aid][d.ID]
			if b != nil {
				progress += b.progress
				if b.updatedAt > updatedAt {
					updatedAt = b.updatedAt
				}
				for k, u := range b.unlocked {
					if unlocked == nil {
						unlocked = map[string]TierUnlock{}
					}
					if prev, ok := unlocked[k]; !ok || (u.At != "" && (prev.At == "" || u.At < prev.At)) {
						unlocked[k] = TierUnlock{At: u.At, Agent: aid}
					}
				}
			} else if c := s.counters[aid][d.Metric]; c != nil {
				progress += c.value
				if c.updatedAt > updatedAt {
					updatedAt = c.updatedAt
				}
			}
		}
		tier = d.TierFor(progress)
	}
	hiddenLocked := d.Hidden && tier == 0
	view := BadgeView{
		ID:            d.ID,
		Category:      d.Category,
		Scope:         d.Scope,
		Rarity:        d.Rarity,
		Sets:          badgeToSets[d.ID],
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
	return s.SnapshotFor(scope, nil, true)
}

// SnapshotFor returns the achievement hall view filtered by caller visibility.
// When visible is non-nil, agent listings, unlock attributions and journal
// entries omit invisible agents; when isAdmin is false and scope is global,
// badge progress is aggregated strictly across visible agents instead of
// exposing workspace-wide totals.
func (s *Service) SnapshotFor(scope string, visible func(agentID string) bool, isAdmin bool) SnapshotResponse {
	if scope == "" || scope == "all" {
		scope = ScopeGlobal
	}
	scope = strings.TrimPrefix(scope, "agent:")
	allow := func(id string) bool { return visible == nil || visible(id) }

	s.mu.Lock()
	defer s.mu.Unlock()

	var pinned []string
	pinSet := map[string]bool{}
	if isAdmin {
		pinned = s.pinnedLocked()
		for _, id := range pinned {
			pinSet[id] = true
		}
	} else {
		pinned = []string{}
	}

	// Build selectable agents summary (filtered by visibility; personal chats excluded).
	agentMap := map[string]string{}
	if s.agents != nil {
		for _, a := range s.agents.List() {
			sp := a.Spec()
			if sp.Kind == agent.KindChat || !allow(a.ID()) {
				continue
			}
			agentMap[a.ID()] = sp.Name
		}
	}
	for sc := range s.badges {
		if sc == ScopeGlobal || !allow(sc) {
			continue
		}
		if s.agents != nil {
			if a, ok := s.agents.Get(sc); ok && a.Spec().Kind == agent.KindChat {
				continue
			}
		}
		if _, ok := agentMap[sc]; !ok {
			agentMap[sc] = sc
		}
	}

	// Visible agent scopes for filtered global aggregation (includes caller's own
	// visible agents if they have badges/counters, never invisible agents).
	allowedScopes := make([]string, 0, len(agentMap))
	allowedSeen := map[string]bool{}
	for aid := range agentMap {
		allowedScopes = append(allowedScopes, aid)
		allowedSeen[aid] = true
	}
	for sc := range s.badges {
		if sc != ScopeGlobal && !allowedSeen[sc] && allow(sc) {
			allowedScopes = append(allowedScopes, sc)
			allowedSeen[sc] = true
		}
	}
	for sc := range s.counters {
		if sc != ScopeGlobal && !allowedSeen[sc] && allow(sc) {
			allowedScopes = append(allowedScopes, sc)
			allowedSeen[sc] = true
		}
	}

	lastSeen := s.prefs["last_seen"]
	unread := 0
	if scope == ScopeGlobal && isAdmin {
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
	filteredTiers := map[string]int{}

	for _, d := range Catalog {
		if scope != ScopeGlobal && d.Scope == ScopeGlobalOnly {
			continue
		}
		var v BadgeView
		if scope == ScopeGlobal && !isAdmin {
			v = s.buildFilteredBadgeViewLocked(d, allowedScopes, pinSet)
			filteredTiers[d.ID] = v.Tier
		} else {
			v = s.buildBadgeViewLocked(scope, d, pinSet)
			if visible != nil && len(v.UnlockedTiers) > 0 {
				for k, u := range v.UnlockedTiers {
					if u.Agent != "" && !allow(u.Agent) {
						u.Agent = ""
						v.UnlockedTiers[k] = u
					}
				}
			}
		}
		badges = append(badges, v)
		tierCounts[v.Tier]++
		if v.Tier > 0 {
			earnedCount++
			tiersUnlocked += v.Tier
			totalXP += v.XP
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
		axp += s.setXPLocked(aid)
		agents = append(agents, AgentSummary{ID: aid, Name: name, XP: axp, EarnedCount: aEarned})
	}
	sort.Slice(agents, func(i, j int) bool {
		if agents[i].XP != agents[j].XP {
			return agents[i].XP > agents[j].XP
		}
		return agents[i].Name < agents[j].Name
	})

	var sets []SetView
	if scope == ScopeGlobal && !isAdmin {
		sets = setViewsFromTiers(filteredTiers)
	} else {
		sets = s.setViewsLocked(scope)
	}
	setXP := 0
	for _, sv := range sets {
		setXP += sv.XP
	}
	breakdown := XPBreakdown{Badges: totalXP, Sets: setXP}
	var quests *QuestBoard
	title := ""
	var titles []TitleView
	if scope == ScopeGlobal && isAdmin {
		breakdown.Quests = s.questXPLocked()
		qb := s.questBoardLocked()
		quests = &qb
		titles = s.titlesLocked()
		if t := s.prefs["title"]; s.titleOwnedLocked(t) {
			title = t
		}
	}
	rank := RankForXP(breakdown.Badges + breakdown.Sets + breakdown.Quests)
	rank.MaxXP = len(badges)*CumTierXP(MaxTier) + len(sets)*SetXP[MaxTier]

	var journal []JournalEntry
	if scope == ScopeGlobal && !isAdmin {
		journal = s.journalForScopesLocked(allowedScopes)
	} else {
		journal = s.journalLocked(scope)
		if visible != nil {
			filtered := make([]JournalEntry, 0, len(journal))
			for _, e := range journal {
				if e.Agent != "" && !allow(e.Agent) {
					continue
				}
				filtered = append(filtered, e)
			}
			journal = filtered
		}
	}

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
		Sets:          sets,
		Quests:        quests,
		Title:         title,
		Titles:        titles,
		Journal:       journal,
		XPBreakdown:   breakdown,
	}
}

// Detail returns one badge's 5-tier progression plus per-agent contribution shares.
func (s *Service) Detail(badgeID string) (*BadgeDetailResponse, error) {
	return s.DetailFor(badgeID, nil, true)
}

// DetailFor returns one badge's progression filtered by caller visibility.
func (s *Service) DetailFor(badgeID string, visible func(agentID string) bool, isAdmin bool) (*BadgeDetailResponse, error) {
	d, ok := LookupBadge(badgeID)
	if !ok {
		return nil, fmt.Errorf("unknown badge %q", badgeID)
	}
	allow := func(id string) bool { return visible == nil || visible(id) }

	s.mu.Lock()
	defer s.mu.Unlock()

	pinSet := map[string]bool{}
	if isAdmin {
		for _, id := range s.pinnedLocked() {
			pinSet[id] = true
		}
	}

	var view BadgeView
	if isAdmin {
		view = s.buildBadgeViewLocked(ScopeGlobal, d, pinSet)
		if visible != nil && len(view.UnlockedTiers) > 0 {
			for k, u := range view.UnlockedTiers {
				if u.Agent != "" && !allow(u.Agent) {
					u.Agent = ""
					view.UnlockedTiers[k] = u
				}
			}
		}
	} else {
		var allowed []string
		seen := map[string]bool{}
		for sc := range s.badges {
			if sc != ScopeGlobal && allow(sc) {
				allowed = append(allowed, sc)
				seen[sc] = true
			}
		}
		for sc := range s.counters {
			if sc != ScopeGlobal && !seen[sc] && allow(sc) {
				allowed = append(allowed, sc)
				seen[sc] = true
			}
		}
		view = s.buildFilteredBadgeViewLocked(d, allowed, pinSet)
	}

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
			if sc == ScopeGlobal || !allow(sc) {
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
