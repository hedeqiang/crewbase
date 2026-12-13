// Package heartbeat implements the Contextual Proactive Heartbeat Engine
// (@crewbase/heartbeat and @crewbase/heartbeat-api).
//
// Each eligible agent is periodically checked using zero-cost local signals
// (stale or unchecked working tasks, pending approvals, blocked or
// reauthorization-waiting goals, snoozed nudges, and an optional user
// checklist). Only when signals exist — and neither quiet hours, daily budget,
// nor agent busy state suppress the check — does the engine enqueue a strictly
// read-only contextual turn. When nothing genuinely needs the user's attention,
// the agent replies NO_NUDGE and stays silent.
package heartbeat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the kernel service key of *Service.
const ServiceKey = "heartbeat"

// Sentinel is the exact token the agent returns when nothing needs the user's attention.
const Sentinel = "NO_NUDGE"

// Pulse outcomes recorded on AgentStatus.LastOutcome.
const (
	OutcomeTriggered         = "triggered"
	OutcomeNudged            = "nudged"
	OutcomeQuiet             = "quiet"
	OutcomeSkippedIdle       = "skipped_idle"
	OutcomeSkippedQuietHours = "skipped_quiet_hours"
	OutcomeSkippedBudget     = "skipped_budget"
	OutcomeSkippedBusy       = "skipped_busy"
	OutcomeError             = "error"
)

// Nudge lifecycle statuses.
const (
	NudgeUnread    = "unread"
	NudgeSeen      = "seen"
	NudgeDismissed = "dismissed"
	NudgeSnoozed   = "snoozed"
	NudgeActed     = "acted"
)

// Configuration bounds and operational limits.
const (
	DefaultIntervalMin = 60
	MinIntervalMin     = 15
	MaxIntervalMin     = 1440

	DefaultMaxNudgesPerDay = 6
	MinNudgesPerDay        = 1
	MaxNudgesPerDay        = 50

	MaxNudges         = 100
	MaxChecklistRunes = 4000
	MaxSnoozeMinutes  = 7 * 24 * 60
	DefaultSnoozeMin  = 60

	staleTaskAge     = 4 * time.Hour
	dismissedWindow  = 7 * 24 * time.Hour
	maxDismissedHint = 8
	maxGoalSessions  = 20
	maxSignals       = 15
	defaultTickEvery = 30 * time.Second
)

// Errors returned by the heartbeat service.
var (
	ErrAgentNotFound = errors.New("heartbeat: agent not found")
	ErrNudgeNotFound = errors.New("heartbeat: nudge not found")
	ErrInvalidConfig = errors.New("heartbeat: invalid config")
	ErrInvalidAction = errors.New("heartbeat: invalid ack action")
)

// ChangeEvent is emitted on Changed for live UI updates.
type ChangeEvent struct {
	Agent string `json:"agent,omitempty"`
}

// Changed fires whenever config, agent heartbeat status, or nudges change.
var Changed = kernel.NewEmit[ChangeEvent]("heartbeat/changed")

// Config is the persisted heartbeat configuration (<root>/heartbeat.json).
type Config struct {
	Enabled            bool                   `json:"enabled"`
	DefaultIntervalMin int                    `json:"defaultIntervalMin"` // default 60, min 15, max 1440
	MaxNudgesPerDay    int                    `json:"maxNudgesPerDay"`    // default 6, min 1, max 50
	RespectQuietHours  bool                   `json:"respectQuietHours"`  // default true
	Agents             map[string]AgentConfig `json:"agents,omitempty"`
}

// AgentConfig holds per-agent overrides.
type AgentConfig struct {
	Enabled     *bool  `json:"enabled,omitempty"`     // nil = inherit global Enabled
	IntervalMin int    `json:"intervalMin,omitempty"` // 0 = inherit DefaultIntervalMin
	Checklist   string `json:"checklist,omitempty"`   // optional custom watch items
}

// DefaultConfig returns the out-of-the-box zero-waste configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:            true,
		DefaultIntervalMin: DefaultIntervalMin,
		MaxNudgesPerDay:    DefaultMaxNudgesPerDay,
		RespectQuietHours:  true,
		Agents:             map[string]AgentConfig{},
	}
}

// Validate checks configuration bounds.
func (cfg Config) Validate() error {
	if cfg.DefaultIntervalMin < MinIntervalMin || cfg.DefaultIntervalMin > MaxIntervalMin {
		return fmt.Errorf("%w: defaultIntervalMin must be between %d and %d", ErrInvalidConfig, MinIntervalMin, MaxIntervalMin)
	}
	if cfg.MaxNudgesPerDay < MinNudgesPerDay || cfg.MaxNudgesPerDay > MaxNudgesPerDay {
		return fmt.Errorf("%w: maxNudgesPerDay must be between %d and %d", ErrInvalidConfig, MinNudgesPerDay, MaxNudgesPerDay)
	}
	for id, ac := range cfg.Agents {
		if ac.IntervalMin != 0 && (ac.IntervalMin < MinIntervalMin || ac.IntervalMin > MaxIntervalMin) {
			return fmt.Errorf("%w: agent %q intervalMin must be 0 or between %d and %d", ErrInvalidConfig, id, MinIntervalMin, MaxIntervalMin)
		}
		if utf8.RuneCountInString(ac.Checklist) > MaxChecklistRunes {
			return fmt.Errorf("%w: agent %q checklist exceeds %d characters", ErrInvalidConfig, id, MaxChecklistRunes)
		}
	}
	return nil
}

func cloneConfig(cfg Config) Config {
	out := cfg
	out.Agents = make(map[string]AgentConfig, len(cfg.Agents))
	for k, v := range cfg.Agents {
		cp := v
		if v.Enabled != nil {
			b := *v.Enabled
			cp.Enabled = &b
		}
		out.Agents[k] = cp
	}
	return out
}

// Nudge is a proactive contextual message surfaced to the user.
type Nudge struct {
	Source      string     `json:"source,omitempty"`
	Digest      string     `json:"digest,omitempty"`
	ID          string     `json:"id"`
	Agent       string     `json:"agent"`
	Session     string     `json:"session"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Signals     []string   `json:"signals,omitempty"`
	Time        time.Time  `json:"time"`
	Status      string     `json:"status"` // "unread", "seen", "dismissed", "snoozed", "acted"
	SnoozeUntil *time.Time `json:"snoozeUntil,omitempty"`
}

func cloneNudge(n Nudge) Nudge {
	cp := n
	cp.Signals = slices.Clone(n.Signals)
	if n.SnoozeUntil != nil {
		t := *n.SnoozeUntil
		cp.SnoozeUntil = &t
	}
	return cp
}

// AgentStatus describes an agent's current heartbeat settings and latest pulse.
type AgentStatus struct {
	Agent       string     `json:"agent"`
	Enabled     bool       `json:"enabled"`
	IntervalMin int        `json:"intervalMin"`
	Checklist   string     `json:"checklist,omitempty"`
	LastPulse   *time.Time `json:"lastPulse,omitempty"`
	LastOutcome string     `json:"lastOutcome,omitempty"`
	LastSignals []string   `json:"lastSignals,omitempty"`
	NextPulse   *time.Time `json:"nextPulse,omitempty"`
}

// PulseResult summarizes the immediate result of triggering or evaluating a pulse.
type PulseResult struct {
	Outcome string   `json:"outcome"`
	Signals []string `json:"signals"`
}

type agentRuntime struct {
	nextBrief   time.Time
	lastPulse   *time.Time
	lastOutcome string
	lastSignals []string
	nextPulse   *time.Time
}

type inFlightPulse struct {
	agent   string
	signals []string
	manual  bool
}

// Service manages contextual heartbeats and proactive nudges.
type Service struct {
	c      *kernel.Context
	agents *agent.Registry
	dir    string

	mu       sync.Mutex
	cfg      Config
	nudges   []Nudge
	runtime  map[string]*agentRuntime
	inFlight map[string]inFlightPulse
	now      func() time.Time
	tickDur  time.Duration
}

// SetClock overrides the clock used for scheduling, staleness, and budgets (for tests).
func (s *Service) SetClock(fn func() time.Time) {
	s.mu.Lock()
	if fn == nil {
		s.now = time.Now
	} else {
		s.now = fn
	}
	s.mu.Unlock()
}

func (s *Service) clock() time.Time {
	s.mu.Lock()
	fn := s.now
	s.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (s *Service) eligible(a *agent.Agent) bool {
	if a == nil {
		return false
	}
	sp := a.Spec()
	return !a.IsChat() && !sp.Ephemeral
}

func (s *Service) agentSettingsLocked(agentID string) (enabled bool, intervalMin int, checklist string) {
	ac := s.cfg.Agents[agentID]
	if s.cfg.Enabled {
		if ac.Enabled == nil {
			enabled = true
		} else {
			enabled = *ac.Enabled
		}
	}
	intervalMin = ac.IntervalMin
	if intervalMin <= 0 {
		intervalMin = s.cfg.DefaultIntervalMin
	}
	if intervalMin < MinIntervalMin {
		intervalMin = DefaultIntervalMin
	}
	checklist = ac.Checklist
	return enabled, intervalMin, checklist
}

func (s *Service) runtimeLocked(agentID string) *agentRuntime {
	rt := s.runtime[agentID]
	if rt == nil {
		rt = &agentRuntime{}
		s.runtime[agentID] = rt
	}
	return rt
}

func (s *Service) ensureNextPulseLocked(agentID string, idx int, now time.Time) *agentRuntime {
	rt := s.runtimeLocked(agentID)
	enabled, intervalMin, _ := s.agentSettingsLocked(agentID)
	if !enabled {
		rt.nextPulse = nil
		return rt
	}
	if rt.nextPulse == nil {
		// Stagger agents slightly to avoid thundering-herd pulses at startup.
		stagger := time.Duration(idx%12) * 15 * time.Second
		t := now.Add(time.Duration(intervalMin)*time.Minute + stagger).UTC()
		rt.nextPulse = &t
	}
	return rt
}

// Config returns a deep copy of the current heartbeat configuration.
func (s *Service) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneConfig(s.cfg)
}

// SetConfig validates, applies, and atomically persists the heartbeat configuration.
func (s *Service) SetConfig(cfg Config) (Config, error) {
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	now := s.clock()
	cp := cloneConfig(cfg)

	s.mu.Lock()
	prev := s.cfg
	s.cfg = cp
	if err := s.saveConfigLocked(); err != nil {
		s.cfg = prev
		s.mu.Unlock()
		return Config{}, err
	}
	// Reconcile nextPulse schedules for active agents.
	idx := 0
	for _, a := range s.agents.List() {
		if !s.eligible(a) {
			continue
		}
		enabled, intervalMin, _ := s.agentSettingsLocked(a.ID())
		rt := s.runtimeLocked(a.ID())
		if !enabled {
			rt.nextPulse = nil
		} else {
			maxNext := now.Add(time.Duration(intervalMin) * time.Minute).UTC()
			if rt.nextPulse == nil || rt.nextPulse.After(maxNext) {
				t := now.Add(time.Duration(intervalMin)*time.Minute + time.Duration(idx%12)*10*time.Second).UTC()
				rt.nextPulse = &t
			}
		}
		idx++
	}
	out := cloneConfig(s.cfg)
	s.mu.Unlock()

	s.emitChanged("")
	return out, nil
}

// QuietNow reports whether notify quiet hours or DND are currently active.
func (s *Service) QuietNow() bool {
	if ns, ok := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey); ok {
		return ns.QuietNow()
	}
	return false
}

// NudgesToday returns the number of proactive nudges created on the current local day.
func (s *Service) NudgesToday() int {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nudgesTodayLocked(now)
}

func (s *Service) nudgesTodayLocked(now time.Time) int {
	loc := now.Location()
	y, m, d := now.Date()
	n := 0
	for _, x := range s.nudges {
		xy, xm, xd := x.Time.In(loc).Date()
		if xy == y && xm == m && xd == d {
			n++
		}
	}
	return n
}

// Statuses returns heartbeat status for every eligible agent, sorted by agent ID.
func (s *Service) Statuses() []AgentStatus {
	now := s.clock()
	all := s.agents.List()
	sort.Slice(all, func(i, j int) bool { return all[i].ID() < all[j].ID() })

	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AgentStatus, 0, len(all))
	idx := 0
	for _, a := range all {
		if !s.eligible(a) {
			continue
		}
		enabled, intervalMin, checklist := s.agentSettingsLocked(a.ID())
		rt := s.ensureNextPulseLocked(a.ID(), idx, now)
		st := AgentStatus{
			Agent:       a.ID(),
			Enabled:     enabled,
			IntervalMin: intervalMin,
			Checklist:   checklist,
			LastOutcome: rt.lastOutcome,
			LastSignals: slices.Clone(rt.lastSignals),
		}
		if rt.lastPulse != nil {
			t := *rt.lastPulse
			st.LastPulse = &t
		}
		if rt.nextPulse != nil {
			t := *rt.nextPulse
			st.NextPulse = &t
		}
		out = append(out, st)
		idx++
	}
	return out
}

// Nudges returns stored nudges newest first.
func (s *Service) Nudges() []Nudge {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Nudge, 0, len(s.nudges))
	for i := len(s.nudges) - 1; i >= 0; i-- {
		out = append(out, cloneNudge(s.nudges[i]))
	}
	return out
}

// GetNudge returns one nudge by ID.
func (s *Service) GetNudge(id string) (Nudge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nudges {
		if n.ID == id {
			return cloneNudge(n), true
		}
	}
	return Nudge{}, false
}

// AckNudge updates a nudge's status ("seen", "dismiss", "snooze", "acted").
func (s *Service) AckNudge(id, action string, snoozeMinutes int) (Nudge, error) {
	now := s.clock()
	var targetStatus string
	var snoozeUntil *time.Time
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "seen":
		targetStatus = NudgeSeen
	case "dismiss", "dismissed":
		targetStatus = NudgeDismissed
	case "acted":
		targetStatus = NudgeActed
	case "snooze", "snoozed":
		if snoozeMinutes == 0 {
			snoozeMinutes = DefaultSnoozeMin
		}
		if snoozeMinutes < 0 || snoozeMinutes > MaxSnoozeMinutes {
			return Nudge{}, fmt.Errorf("%w: snoozeMinutes must be between 1 and %d", ErrInvalidAction, MaxSnoozeMinutes)
		}
		targetStatus = NudgeSnoozed
		t := now.Add(time.Duration(snoozeMinutes) * time.Minute).UTC()
		snoozeUntil = &t
	default:
		return Nudge{}, fmt.Errorf("%w: %q", ErrInvalidAction, action)
	}

	s.mu.Lock()
	idx := -1
	for i := range s.nudges {
		if s.nudges[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return Nudge{}, ErrNudgeNotFound
	}
	prev := s.nudges[idx]
	s.nudges[idx].Status = targetStatus
	s.nudges[idx].SnoozeUntil = snoozeUntil
	if err := s.saveNudgesLocked(); err != nil {
		s.nudges[idx] = prev
		s.mu.Unlock()
		return Nudge{}, err
	}
	updated := cloneNudge(s.nudges[idx])
	s.mu.Unlock()

	s.emitChanged(updated.Agent)
	return updated, nil
}

// WakeSnoozed re-surfaces any snoozed nudges whose SnoozeUntil has elapsed.
// It returns the nudges that were woken.
func (s *Service) WakeSnoozed() []Nudge {
	now := s.clock()
	var woken []Nudge

	s.mu.Lock()
	for i := range s.nudges {
		n := &s.nudges[i]
		if n.Status == NudgeSnoozed && n.SnoozeUntil != nil && !now.Before(*n.SnoozeUntil) {
			n.Status = NudgeUnread
			n.SnoozeUntil = nil
			woken = append(woken, cloneNudge(*n))
		}
	}
	if len(woken) > 0 {
		_ = s.saveNudgesLocked()
	}
	s.mu.Unlock()

	if len(woken) == 0 {
		return nil
	}
	ns, hasNotify := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey)
	for _, n := range woken {
		s.emitChanged(n.Agent)
		if hasNotify {
			ns.Send(context.Background(), notify.Notification{
				Kind:    notify.KindRoutine,
				Title:   "稍后提醒：" + n.Title,
				Body:    textutil.FitRunes(n.Body, 300),
				Agent:   n.Agent,
				Session: n.Session,
			})
		}
	}
	return woken
}

// Pulse triggers an immediate manual contextual pulse for agentID.
// Manual pulses bypass interval, quiet-hours, daily-budget, and idle-signal
// gates while still enforcing read-only mode.
func (s *Service) Pulse(ctx context.Context, agentID string) (PulseResult, error) {
	return s.pulse(ctx, agentID, true)
}

// PulseAuto evaluates all smart gates for agentID and only invokes the model
// when contextual signals or a custom checklist exist.
func (s *Service) PulseAuto(ctx context.Context, agentID string) (PulseResult, error) {
	return s.pulse(ctx, agentID, false)
}

func (s *Service) pulse(ctx context.Context, agentID string, manual bool) (PulseResult, error) {
	a, ok := s.agents.Get(agentID)
	if !ok {
		return PulseResult{}, ErrAgentNotFound
	}
	// Always wake any due snoozed nudges first so they re-surface without LLM cost.
	s.WakeSnoozed()

	now := s.clock()
	s.mu.Lock()
	cfg := cloneConfig(s.cfg)
	_, intervalMin, checklist := s.agentSettingsLocked(agentID)
	nudgesToday := s.nudgesTodayLocked(now)
	dismissed := s.recentDismissedLocked(agentID, now)
	s.mu.Unlock()

	recordSkip := func(outcome string) PulseResult {
		s.mu.Lock()
		rt := s.runtimeLocked(agentID)
		lp := now.UTC()
		np := now.Add(time.Duration(intervalMin) * time.Minute).UTC()
		rt.lastPulse = &lp
		rt.lastOutcome = outcome
		rt.lastSignals = nil
		rt.nextPulse = &np
		s.mu.Unlock()
		s.emitChanged(agentID)
		return PulseResult{Outcome: outcome, Signals: []string{}}
	}

	if !manual {
		if cfg.RespectQuietHours && s.QuietNow() {
			return recordSkip(OutcomeSkippedQuietHours), nil
		}
		if nudgesToday >= cfg.MaxNudgesPerDay {
			return recordSkip(OutcomeSkippedBudget), nil
		}
		if st, _ := a.Status(); st != agent.StatusIdle || len(a.Queue()) > 0 {
			return recordSkip(OutcomeSkippedBusy), nil
		}
	}

	signals := s.collectSignals(a, checklist, now)

	if !manual && a.Spec().Kind == agent.KindAssistant && checklist == "" && len(signals) > 0 {
		// Do not re-query a model for the same unresolved personal reminder.
		for _, n := range s.Nudges() {
			if n.Agent == agentID && n.Source == "" && slices.Equal(n.Signals, signals) && (n.Status == NudgeUnread || n.Status == NudgeSnoozed || now.Sub(n.Time) < 24*time.Hour) {
				return recordSkip(OutcomeSkippedIdle), nil
			}
		}
	}
	if !manual && len(signals) == 0 && strings.TrimSpace(checklist) == "" {
		return recordSkip(OutcomeSkippedIdle), nil
	}

	sid := a.Spec().Session
	if sid == "" {
		s.mu.Lock()
		rt := s.runtimeLocked(agentID)
		lp := now.UTC()
		rt.lastPulse = &lp
		rt.lastOutcome = OutcomeError
		s.mu.Unlock()
		s.emitChanged(agentID)
		return PulseResult{Outcome: OutcomeError, Signals: signals}, errors.New("heartbeat: agent has no primary session")
	}

	pulseID := session.NewID("hb")
	promptText := buildPrompt(signals, checklist, dismissed)

	s.mu.Lock()
	s.inFlight[pulseID] = inFlightPulse{
		agent:   agentID,
		signals: slices.Clone(signals),
		manual:  manual,
	}
	s.mu.Unlock()

	_, err := a.Enqueue(agent.Input{
		Session: sid,
		Text:    promptText,
		From:    "heartbeat",
		Tag:     "heartbeat:" + agentID + ":" + pulseID,
		Mode:    agent.ModeReadOnly,
	})
	if err != nil {
		s.mu.Lock()
		delete(s.inFlight, pulseID)
		rt := s.runtimeLocked(agentID)
		lp := now.UTC()
		rt.lastPulse = &lp
		rt.lastOutcome = OutcomeError
		rt.lastSignals = slices.Clone(signals)
		s.mu.Unlock()
		s.emitChanged(agentID)
		return PulseResult{Outcome: OutcomeError, Signals: signals}, err
	}

	s.mu.Lock()
	rt := s.runtimeLocked(agentID)
	lp := now.UTC()
	np := now.Add(time.Duration(intervalMin) * time.Minute).UTC()
	rt.lastPulse = &lp
	if _, pending := s.inFlight[pulseID]; pending {
		rt.lastOutcome = OutcomeTriggered
	}
	rt.lastSignals = slices.Clone(signals)
	rt.nextPulse = &np
	s.mu.Unlock()

	s.emitChanged(agentID)
	return PulseResult{Outcome: OutcomeTriggered, Signals: nonNil(signals)}, nil
}

// collectSignals gathers zero-cost local contextual signals for agent a.
func (s *Service) collectSignals(a *agent.Agent, checklist string, now time.Time) []string {
	var signals []string
	add := func(sig string) {
		sig = strings.TrimSpace(sig)
		if sig == "" || len(signals) >= maxSignals {
			return
		}
		signals = append(signals, sig)
	}

	// 1. Working memory tasks: stale (> 4h) or with unchecked / blocked items.
	if w, ok := kernel.Lookup[*memory.Working](s.c, memory.WorkingKey); ok {
		for _, task := range w.Tasks(a) {
			age := now.Sub(task.Updated)
			stale := age > staleTaskAge
			body, _ := w.ReadTask(a, task.Name)
			unchecked := countUncheckedItems(body)
			blocked := hasBlockedMarker(body)
			if !stale && unchecked == 0 && !blocked {
				continue
			}
			var parts []string
			if blocked {
				parts = append(parts, "marked blocked")
			}
			if stale {
				parts = append(parts, fmt.Sprintf("stale for %s", formatAge(age)))
			}
			if unchecked > 0 {
				parts = append(parts, fmt.Sprintf("%d unchecked", unchecked))
			}
			label := task.Name
			if task.Title != "" {
				label += " (" + clipOneLine(task.Title, 60) + ")"
			}
			add(fmt.Sprintf("Working task %s: %s", label, strings.Join(parts, ", ")))
		}
	}

	// 2. Pending approvals belonging to this agent.
	if in, ok := kernel.Lookup[*approval.Inbox](s.c, approval.InboxKey); ok {
		for _, req := range in.Pending() {
			if req.Agent != a.ID() {
				continue
			}
			desc := clipOneLine(req.Summary, 80)
			if desc == "" {
				desc = req.Tool
			}
			add(fmt.Sprintf("Pending approval (%s): %s", req.Tool, desc))
		}
	}

	// 3. Blocked or reauthorization-waiting goals belonging to this agent.
	if gs, ok := kernel.Lookup[*goals.Service](s.c, goals.ServiceKey); ok {
		seen := map[string]bool{}
		checkSession := func(sid string) {
			if sid == "" || seen[sid] {
				return
			}
			seen[sid] = true
			g, err := gs.Get(sid)
			if err != nil || g == nil || g.Agent != a.ID() {
				return
			}
			switch {
			case g.Status == goals.StatusBlocked:
				reason := strings.TrimSpace(strings.TrimSpace(g.BlockedReason) + " " + clipOneLine(g.BlockedDetail, 80))
				if reason == "" {
					reason = "needs human input"
				}
				add(fmt.Sprintf("Goal blocked: %s (%s)", clipOneLine(g.Objective, 80), reason))
			case g.Status == goals.StatusActive && !g.Authorized:
				add(fmt.Sprintf("Goal awaiting reauthorization: %s (%d/%d rounds used)", clipOneLine(g.Objective, 80), g.Rounds, g.MaxRounds))
			}
		}

		checkSession(a.Spec().Session)
		if ss := s.agents.Sessions(); ss != nil {
			checked := 0
			for _, m := range ss.List() {
				if m.Deleted || (m.Kind != "agent" && m.Kind != "channel") {
					continue
				}
				if !slices.Contains(m.Agents, a.ID()) {
					continue
				}
				checkSession(m.ID)
				checked++
				if checked >= maxGoalSessions {
					break
				}
			}
		}
	}

	// 4. Custom user checklist on AgentConfig.
	if strings.TrimSpace(checklist) != "" {
		add("Custom watchlist configured")
	}

	return signals
}

func (s *Service) recentDismissedLocked(agentID string, now time.Time) []string {
	seen := map[string]bool{}
	var out []string
	for i := len(s.nudges) - 1; i >= 0 && len(out) < maxDismissedHint; i-- {
		n := s.nudges[i]
		if n.Agent != agentID || n.Status != NudgeDismissed {
			continue
		}
		if now.Sub(n.Time) > dismissedWindow {
			continue
		}
		title := strings.TrimSpace(n.Title)
		if title == "" || seen[title] {
			continue
		}
		seen[title] = true
		out = append(out, title)
	}
	return out
}

func buildPrompt(signals []string, checklist string, dismissed []string) string {
	var b strings.Builder
	b.WriteString("[Proactive context check (read-only)]\n")
	if len(signals) > 0 {
		b.WriteString("\nDetected local signals:\n")
		for _, sig := range signals {
			fmt.Fprintf(&b, "- %s\n", sig)
		}
	} else {
		b.WriteString("\nNo automatic signals detected (manually triggered check).\n")
	}
	if cl := strings.TrimSpace(checklist); cl != "" {
		b.WriteString("\nUser watchlist:\n")
		b.WriteString(cl)
		b.WriteString("\n")
	}
	if len(dismissed) > 0 {
		b.WriteString("\nRecently dismissed reminders (do not repeat similar items):\n")
		for _, title := range dismissed {
			fmt.Fprintf(&b, "- %s\n", title)
		}
	}
	b.WriteString("\nRequirements:\n")
	b.WriteString("1. You are in strict read-only mode: inspect context only, do not modify files or run write actions.\n")
	b.WriteString("2. If nothing genuinely needs the user's immediate attention or decision, reply with exactly " + Sentinel + " and nothing else.\n")
	b.WriteString("3. Otherwise, notify the user directly in 1-3 concise, actionable sentences (in the user's language).\n")
	return b.String()
}

func (s *Service) onTurnEnd(e agentloop.TurnEndEvent) {
	tag := e.Input.Tag
	if !strings.HasPrefix(tag, "heartbeat:") {
		return
	}
	rest := strings.TrimPrefix(tag, "heartbeat:")
	agentID, pulseID, _ := strings.Cut(rest, ":")
	if agentID == "" {
		agentID = e.Agent
	}

	s.mu.Lock()
	fp, hasFP := s.inFlight[pulseID]
	delete(s.inFlight, pulseID)
	s.mu.Unlock()

	var signals []string
	if hasFP {
		signals = fp.signals
	}

	now := s.clock()
	if e.Status != "completed" {
		s.mu.Lock()
		rt := s.runtimeLocked(agentID)
		rt.lastOutcome = OutcomeError
		s.mu.Unlock()
		s.emitChanged(agentID)
		return
	}

	reply := strings.TrimSpace(e.Text)
	if isNoNudge(reply) {
		s.mu.Lock()
		rt := s.runtimeLocked(agentID)
		rt.lastOutcome = OutcomeQuiet
		s.mu.Unlock()
		s.emitChanged(agentID)
		return
	}

	n := Nudge{
		ID:      session.NewID("ndg"),
		Agent:   agentID,
		Session: e.Session,
		Title:   nudgeTitle(reply),
		Body:    reply,
		Signals: slices.Clone(signals),
		Time:    now.UTC(),
		Status:  NudgeUnread,
	}

	s.mu.Lock()
	s.nudges = append(s.nudges, n)
	if len(s.nudges) > MaxNudges {
		s.nudges = s.nudges[len(s.nudges)-MaxNudges:]
	}
	_ = s.saveNudgesLocked()
	rt := s.runtimeLocked(agentID)
	rt.lastOutcome = OutcomeNudged
	rt.lastSignals = slices.Clone(signals)
	s.mu.Unlock()

	s.emitChanged(agentID)

	if ns, ok := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey); ok {
		ns.Send(context.Background(), notify.Notification{
			Kind:    notify.KindRoutine,
			Title:   n.Title,
			Body:    textutil.FitRunes(n.Body, 300),
			Agent:   agentID,
			Session: e.Session,
		})
	}
}

// Tick runs one cycle of the background heartbeat loop: waking due snoozed
// nudges and triggering automatic pulses for any enabled agents whose
// NextPulse has arrived.
func (s *Service) Tick(ctx context.Context) {
	s.WakeSnoozed()

	now := s.clock()
	all := s.agents.List()
	sort.Slice(all, func(i, j int) bool { return all[i].ID() < all[j].ID() })

	var due []string
	s.mu.Lock()
	idx := 0
	for _, a := range all {
		if !s.eligible(a) {
			continue
		}
		rt := s.ensureNextPulseLocked(a.ID(), idx, now)
		if rt.nextPulse != nil && !now.Before(*rt.nextPulse) {
			due = append(due, a.ID())
		}
		idx++
	}
	s.mu.Unlock()

	for _, a := range all {
		if ctx.Err() != nil {
			return
		}
		s.CheckBrief(ctx, a)
	}
	for _, id := range due {
		if ctx.Err() != nil {
			return
		}
		_, _ = s.pulse(ctx, id, false)
	}
}

func (s *Service) runLoop(ctx context.Context) {
	every := s.tickDur
	if every <= 0 {
		every = defaultTickEvery
	}
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			s.Tick(ctx)
		}
	}
}

func (s *Service) emitChanged(agentID string) {
	if s.c != nil {
		Changed.Emit(s.c, ChangeEvent{Agent: agentID})
	}
}

// ---------------------------------------------------------------- persistence

func (s *Service) configPath() string { return filepath.Join(s.dir, "heartbeat.json") }
func (s *Service) nudgesPath() string { return filepath.Join(s.dir, "nudges.json") }

func (s *Service) saveConfigLocked() error {
	if s.dir == "" {
		return nil
	}
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.configPath(), b, 0o600)
}

func (s *Service) saveNudgesLocked() error {
	if s.dir == "" {
		return nil
	}
	b, err := json.MarshalIndent(s.nudges, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.nudgesPath(), b, 0o600)
}

func (s *Service) load() {
	s.cfg = DefaultConfig()
	if s.dir == "" {
		return
	}
	if b, err := os.ReadFile(s.configPath()); err == nil {
		var loaded Config
		if json.Unmarshal(b, &loaded) == nil {
			if loaded.DefaultIntervalMin == 0 {
				loaded.DefaultIntervalMin = DefaultIntervalMin
			}
			if loaded.MaxNudgesPerDay == 0 {
				loaded.MaxNudgesPerDay = DefaultMaxNudgesPerDay
			}
			if loaded.Agents == nil {
				loaded.Agents = map[string]AgentConfig{}
			}
			if loaded.Validate() == nil {
				s.cfg = loaded
			}
		}
	}
	if b, err := os.ReadFile(s.nudgesPath()); err == nil {
		var ns []Nudge
		if json.Unmarshal(b, &ns) == nil {
			if len(ns) > MaxNudges {
				ns = ns[len(ns)-MaxNudges:]
			}
			s.nudges = ns
		}
	}
}

// ---------------------------------------------------------------- helpers

func isNoNudge(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	cleaned := strings.TrimSpace(strings.Trim(trimmed, ".`\"' \t\r\n"))
	if strings.EqualFold(cleaned, Sentinel) {
		return true
	}
	return strings.Contains(strings.ToUpper(trimmed), Sentinel)
}

func nudgeTitle(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>-* "))
		if line != "" {
			return textutil.FitRunes(strings.Join(strings.Fields(line), " "), 80)
		}
	}
	return "主动提醒"
}

func clipOneLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return textutil.FitRunes(s, maxRunes)
}

func countUncheckedItems(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "- [ ]") || strings.HasPrefix(t, "* [ ]") {
			n++
		}
	}
	return n
}

func hasBlockedMarker(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "blocked:") ||
		strings.Contains(lower, "[blocked]") ||
		strings.Contains(lower, "status: blocked") ||
		strings.Contains(body, "已阻塞") ||
		strings.Contains(body, "阻塞：") ||
		strings.Contains(body, "阻塞:")
}

func formatAge(d time.Duration) string {
	if d >= 24*time.Hour {
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dm", max(1, int(d/time.Minute)))
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// ---------------------------------------------------------------- plugin

// PluginConfig configures @crewbase/heartbeat.
type PluginConfig struct {
	Dir string `json:"dir"`
}

// Plugin provides the contextual proactive heartbeat engine.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/heartbeat",
	Inject:      []string{agent.ServiceKey},
	Optional:    []string{notify.ServiceKey, memory.WorkingKey, approval.InboxKey, goals.ServiceKey},
	Description: "Contextual proactive heartbeat engine: zero-cost signal gating, read-only pulses, and anti-spam nudges.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[PluginConfig](c)
		if err != nil {
			return err
		}
		s := &Service{
			c:        c,
			agents:   kernel.Use[*agent.Registry](c, agent.ServiceKey),
			dir:      cfg.Dir,
			runtime:  map[string]*agentRuntime{},
			inFlight: map[string]inFlightPulse{},
			now:      time.Now,
			tickDur:  defaultTickEvery,
		}
		s.load()
		agentloop.TurnEnded.Listen(c, s.onTurnEnd)
		agentloop.TurnEnded.Listen(c, s.followup)
		agent.Deleted.Listen(c, func(id string) {
			s.mu.Lock()
			delete(s.runtime, id)
			s.mu.Unlock()
		})
		c.GoLoop("heartbeat", kernel.Supervised(s.runLoop))
		return c.Provide(ServiceKey, s)
	},
})
