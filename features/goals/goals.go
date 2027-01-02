// Package goals implements persistent session goals (requirement R-4,
// docs/06 §9). A session may carry one goal; while it is active and a
// person has authorised it, the agent keeps working in rounds: when a turn
// would stop, a continuation prompt is injected (as a logged agent/inject
// event) and the turn continues, until the agent calls goal_complete or
// goal_blocked, a round/cost/token/time budget is reached, progress stalls,
// an approval is rejected or the turn fails.
//
// The goal is a projection of goal/set, goal/status, goal/checkpoint and
// goal/cleared session events. Authorisation is deliberately NOT part of
// the projection: it lives only in memory, so after a daemon restart or a
// fork the goal is restored but not authorised, and a person must
// re-authorise it.
package goals

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the key of the goals service (*Service).
const ServiceKey = "goals"

// Session event types.
const (
	TypeSet            = "goal/set"
	TypeStatus         = "goal/status"
	TypeCleared        = "goal/cleared"
	TypeGoalCheckpoint = "goal/checkpoint"
)

// Statuses.
const (
	StatusActive   = "active"
	StatusPaused   = "paused"
	StatusBlocked  = "blocked"
	StatusComplete = "complete"
)

// Blocked reason codes.
const (
	CodeNeedsInput       = "needs_input"
	CodeApprovalRejected = "approval_rejected"
	CodeError            = "error"
	CodeMaxRounds        = "max_rounds"
	CodeNoProgress       = "no_progress"
	CodeBudgetUSD        = "budget_usd"
	CodeBudgetTokens     = "budget_tokens"
	CodeBudgetTime       = "budget_time"
)

// Codes lists every blocked reason code.
var Codes = []string{
	CodeNeedsInput,
	CodeApprovalRejected,
	CodeError,
	CodeMaxRounds,
	CodeNoProgress,
	CodeBudgetUSD,
	CodeBudgetTokens,
	CodeBudgetTime,
}

var agentBlockedCodes = []string{
	CodeNeedsInput,
	CodeApprovalRejected,
	CodeError,
	CodeNoProgress,
}

// Budget caps an autonomous goal's spend, tokens, and elapsed wall-clock time.
// Zero values mean unlimited.
type Budget struct {
	MaxUSD     float64 `json:"maxUsd,omitempty"`
	MaxTokens  int     `json:"maxTokens,omitempty"`
	MaxMinutes int     `json:"maxMinutes,omitempty"`
}

// Checkpoint records a milestone logged by the agent via goal_checkpoint.
type Checkpoint struct {
	Round             int       `json:"round"`
	Summary           string    `json:"summary"`
	CompletedCriteria []string  `json:"completedCriteria,omitempty"`
	Verified          bool      `json:"verified,omitempty"`
	Tokens            int       `json:"tokens,omitempty"`
	USD               float64   `json:"usd,omitempty"`
	At                time.Time `json:"at"`
}

// Goal is the current goal of a session.
type Goal struct {
	Session   string   `json:"session"`
	Agent     string   `json:"agent"`
	Objective string   `json:"objective"`
	MaxRounds int      `json:"maxRounds"`
	Budget    Budget   `json:"budget,omitzero"`
	Criteria  []string `json:"criteria,omitempty"`
	Verify    string   `json:"verify,omitempty"`
	Status    string   `json:"status"`
	Rounds    int      `json:"rounds"`
	// BlockedReason is a code (see Codes); BlockedDetail is free text.
	BlockedReason     string       `json:"blockedReason,omitempty"`
	BlockedDetail     string       `json:"blockedDetail,omitempty"`
	Summary           string       `json:"summary,omitempty"` // from goal_complete
	Evidence          []string     `json:"evidence,omitempty"`
	Verified          bool         `json:"verified,omitempty"`
	CompletedCriteria []string     `json:"completedCriteria,omitempty"`
	Checkpoints       []Checkpoint `json:"checkpoints,omitempty"`
	SpentTokens       int          `json:"spentTokens,omitempty"`
	SpentUSD          float64      `json:"spentUsd,omitempty"`
	ElapsedSec        int          `json:"elapsedSec,omitempty"`
	SetSeq            int64        `json:"setSeq,omitempty"`
	// Authorized is live state only (never replayed from the log).
	Authorized bool      `json:"authorized"`
	SetAt      time.Time `json:"setAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// SetData is the payload of goal/set.
type SetData struct {
	Objective string   `json:"objective"`
	MaxRounds int      `json:"maxRounds"`
	Agent     string   `json:"agent"`
	Budget    Budget   `json:"budget,omitzero"`
	Criteria  []string `json:"criteria,omitempty"`
	Verify    string   `json:"verify,omitempty"`
	By        string   `json:"by,omitempty"`
}

// StatusData is the payload of goal/status. Authorized is recorded for the
// audit trail only; Project ignores it.
type StatusData struct {
	Evidence          []string `json:"evidence,omitempty"`
	Status            string   `json:"status"`
	Rounds            int      `json:"rounds"`
	Code              string   `json:"code,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	Summary           string   `json:"summary,omitempty"`
	Verified          bool     `json:"verified,omitempty"`
	CompletedCriteria []string `json:"completedCriteria,omitempty"`
	Authorized        *bool    `json:"authorized,omitempty"`
	By                string   `json:"by,omitempty"`
}

// CheckpointData is the payload of goal/checkpoint.
type CheckpointData struct {
	Round             int      `json:"round"`
	Summary           string   `json:"summary"`
	CompletedCriteria []string `json:"completedCriteria,omitempty"`
	Verified          bool     `json:"verified,omitempty"`
	Tokens            int      `json:"tokens,omitempty"`
	USD               float64  `json:"usd,omitempty"`
	By                string   `json:"by,omitempty"`
}

func cleanStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	var out []string
	for _, item := range in {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

func mergeCriteria(existing, added, defined []string) []string {
	if len(added) == 0 {
		return existing
	}
	canonical := make(map[string]string, len(defined))
	for _, c := range defined {
		canonical[strings.ToLower(strings.TrimSpace(c))] = c
	}
	seen := make(map[string]bool, len(existing)+len(added))
	out := make([]string, 0, len(existing)+len(added))
	for _, c := range existing {
		s := strings.TrimSpace(c)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	for _, c := range added {
		s := strings.TrimSpace(c)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		if canon, ok := canonical[key]; ok {
			s = canon
		}
		out = append(out, s)
	}
	return out
}

func remainingCriteria(g *Goal) []string {
	if len(g.Criteria) == 0 {
		return nil
	}
	done := make(map[string]bool, len(g.CompletedCriteria))
	for _, c := range g.CompletedCriteria {
		done[strings.ToLower(strings.TrimSpace(c))] = true
	}
	var rem []string
	for _, c := range g.Criteria {
		if !done[strings.ToLower(strings.TrimSpace(c))] {
			rem = append(rem, c)
		}
	}
	return rem
}

// Project derives the goal from session events (nil when none is set).
// The result is never authorised.
func Project(events []session.Event) *Goal {
	var g *Goal
	for _, e := range events {
		switch e.Type {
		case TypeSet:
			var d SetData
			if e.Decode(&d) != nil {
				continue
			}
			g = &Goal{
				Session:   e.Session,
				Agent:     d.Agent,
				Objective: d.Objective,
				MaxRounds: d.MaxRounds,
				Budget:    d.Budget,
				Criteria:  cleanStrings(d.Criteria),
				Verify:    strings.TrimSpace(d.Verify),
				Status:    StatusActive,
				SetSeq:    e.Seq,
				SetAt:     e.Time,
				UpdatedAt: e.Time,
			}
		case TypeGoalCheckpoint:
			var d CheckpointData
			if g == nil || e.Decode(&d) != nil {
				continue
			}
			completed := cleanStrings(d.CompletedCriteria)
			g.Checkpoints = append(g.Checkpoints, Checkpoint{
				Round:             d.Round,
				Summary:           d.Summary,
				CompletedCriteria: completed,
				Verified:          d.Verified,
				Tokens:            d.Tokens,
				USD:               d.USD,
				At:                e.Time,
			})
			g.CompletedCriteria = mergeCriteria(g.CompletedCriteria, completed, g.Criteria)
			if d.Verified {
				g.Verified = true
			}
			g.UpdatedAt = e.Time
		case TypeStatus:
			var d StatusData
			if g == nil || e.Decode(&d) != nil {
				continue
			}
			if d.Status != "" {
				g.Status = d.Status
			}
			g.Rounds = d.Rounds
			g.BlockedReason, g.BlockedDetail = "", ""
			if g.Status == StatusBlocked {
				g.BlockedReason, g.BlockedDetail = d.Code, d.Reason
			}
			if d.Summary != "" {
				g.Summary = d.Summary
				g.Evidence = d.Evidence
			}
			if d.Verified {
				g.Verified = true
			}
			if len(d.CompletedCriteria) > 0 {
				g.CompletedCriteria = mergeCriteria(g.CompletedCriteria, d.CompletedCriteria, g.Criteria)
			}
			g.UpdatedAt = e.Time
		case TypeCleared:
			g = nil
		}
	}
	return g
}

// Config of the plugin.
type Config struct {
	DefaultMaxRounds int `json:"defaultMaxRounds"` // default 10
	MaxRoundsLimit   int `json:"maxRoundsLimit"`   // default 100
}

// Errors returned by the service.
var (
	ErrNoGoal   = errors.New("goals: session has no goal")
	ErrComplete = errors.New("goals: goal is complete")
	ErrInvalid  = errors.New("goals: invalid goal")
)

// Service is the `goals` service.
type Service struct {
	c        *kernel.Context
	agents   *agent.Registry
	cfg      Config
	notifyCh chan notify.Notification

	mu       sync.Mutex
	now      func() time.Time  // clock override for tests; nil uses time.Now
	auth     map[string]bool   // session → authorised (memory only)
	turns    map[string]string // agent → session of its running turn
	lastText map[string]string // session → assistant text at the last round
	calls    map[string]string // approval call id → session
	// opMu serialises read-modify-append per session.
	opMu    sync.Mutex
	pending map[string]completion // session → request from goal_complete, under opMu
}

// SetNow overrides the clock used for elapsed-time and time-budget checks
// (intended for tests). Passing nil restores time.Now.
func (s *Service) SetNow(fn func() time.Time) {
	s.mu.Lock()
	s.now = fn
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

func (s *Service) usage() *usage.Service {
	if s.c == nil {
		return nil
	}
	u, _ := kernel.Lookup[*usage.Service](s.c, usage.ServiceKey)
	return u
}

func (s *Service) llms() *llm.Registry {
	if s.c == nil {
		return nil
	}
	r, _ := kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey)
	return r
}

func (s *Service) notifier() *notify.Service {
	if s.c == nil {
		return nil
	}
	n, _ := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey)
	return n
}

func (s *Service) gateway() *gateway.Gateway {
	if s.c == nil {
		return nil
	}
	g, _ := kernel.Lookup[*gateway.Gateway](s.c, gateway.ServiceKey)
	return g
}

func (s *Service) emitChanged(sid, agentID, status string) {
	if gw := s.gateway(); gw != nil && gw.Hub() != nil {
		gw.Hub().Publish("goals.changed", map[string]any{
			"session": sid,
			"agent":   agentID,
			"status":  status,
		})
	}
}

const (
	goalNotifyWorkers     = 2
	goalNotifyQueueSize   = 64
	goalNotifySendTimeout = 15 * time.Second
)

func (s *Service) enqueueNotify(x notify.Notification) {
	if s.notifier() == nil {
		return
	}
	if s.c == nil || s.c.Disposed() || s.notifyCh == nil {
		return
	}
	select {
	case s.notifyCh <- x:
	default:
		s.c.Log().Warn("goals: notification queue full; dropping", "kind", x.Kind, "agent", x.Agent, "session", x.Session)
	}
}

func (s *Service) notifyComplete(sid string, g *Goal, summary string) {
	body := strings.TrimSpace(summary)
	if body == "" {
		body = g.Objective
	}
	s.enqueueNotify(notify.Notification{
		Kind:    notify.KindTaskDone,
		Title:   "Goal complete",
		Body:    body,
		Agent:   g.Agent,
		Session: sid,
	})
}

func (s *Service) notifyBlocked(sid string, g *Goal, code, detail string) {
	body := detail
	if code != "" && detail != "" {
		body = fmt.Sprintf("[%s] %s", code, detail)
	} else if body == "" {
		body = code
	}
	s.enqueueNotify(notify.Notification{
		Kind:    notify.KindNeedsYou,
		Title:   "Goal blocked",
		Body:    body,
		Agent:   g.Agent,
		Session: sid,
		Urgent:  true,
	})
}

func (s *Service) afterBlocked(sid string, g *Goal, code, detail string) {
	s.emitChanged(sid, g.Agent, StatusBlocked)
	s.notifyBlocked(sid, g, code, detail)
}

func (s *Service) session(id string) (*session.Session, error) {
	return s.agents.Sessions().Get(id)
}

func (s *Service) metricsFromEvents(events []session.Event, g *Goal) (tokens int, usd float64, elapsedSec int) {
	if g == nil {
		return 0, 0, 0
	}
	u := s.usage()
	llms := s.llms()
	var prices map[string]*llm.Pricing
	tokens, usd = s.spend(events, g.Agent, g.Session, g.SetSeq, map[string]bool{}, func(model llm.ModelRef, used llm.Usage) float64 {
		if u != nil {
			cost, _ := u.Cost(model, used)
			return cost
		}
		if llms != nil {
			key := model.String()
			if prices == nil {
				prices = map[string]*llm.Pricing{}
			}
			p, ok := prices[key]
			if !ok {
				p = llms.PriceOf(model)
				prices[key] = p
			}
			if p != nil {
				return p.Cost(used)
			}
		}
		return 0
	})
	if !g.SetAt.IsZero() {
		if d := s.clock().Sub(g.SetAt); d > 0 {
			elapsedSec = int(d.Seconds())
		}
	}
	return tokens, usd, elapsedSec
}

func formatUSD(v float64) string {
	if v > 0 && v < 0.1 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func (s *Service) checkBudget(g *Goal) (code, detail string, exceeded bool) {
	if g == nil {
		return "", "", false
	}
	if g.Budget.MaxUSD > 0 && g.SpentUSD >= g.Budget.MaxUSD {
		return CodeBudgetUSD, fmt.Sprintf("reached the cost budget (%s / %s)", formatUSD(g.SpentUSD), formatUSD(g.Budget.MaxUSD)), true
	}
	if g.Budget.MaxTokens > 0 && g.SpentTokens >= g.Budget.MaxTokens {
		return CodeBudgetTokens, fmt.Sprintf("reached the token budget (%d / %d tokens)", g.SpentTokens, g.Budget.MaxTokens), true
	}
	if g.Budget.MaxMinutes > 0 && g.ElapsedSec >= g.Budget.MaxMinutes*60 {
		return CodeBudgetTime, fmt.Sprintf("reached the time budget (%d / %d minutes)", g.ElapsedSec/60, g.Budget.MaxMinutes), true
	}
	return "", "", false
}

// Get returns the session's goal (nil, nil when none).
func (s *Service) Get(sessionID string) (*Goal, error) {
	ss, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	return s.get(ss), nil
}

// Most conversations never set a goal. Check only new events on the
// budget, prompt and tool planning paths, without projecting the whole log.
func hasGoal(ss *session.Session) bool {
	return session.Fold(ss, "goals/present", func(set *bool, e session.Event) {
		switch e.Type {
		case TypeSet:
			*set = true
		case TypeCleared:
			*set = false
		}
	}, func(set *bool) bool { return *set })
}

func (s *Service) get(ss *session.Session) *Goal {
	if !hasGoal(ss) {
		return nil
	}
	events := ss.View() // read-only
	g := Project(events)
	if g == nil {
		return nil
	}
	g.Session = ss.ID()
	s.mu.Lock()
	g.Authorized = s.auth[ss.ID()]
	s.mu.Unlock()
	g.SpentTokens, g.SpentUSD, g.ElapsedSec = s.metricsFromEvents(events, g)
	return g
}

func statusRank(st string) int {
	switch st {
	case StatusActive, StatusBlocked:
		return 0
	case StatusPaused:
		return 1
	case StatusComplete:
		return 2
	default:
		return 3
	}
}

// List returns every non-cleared goal across all sessions, sorted with active
// and blocked goals first, then paused, then complete, and by UpdatedAt DESC
// within each group.
func (s *Service) List() []Goal {
	metas := s.agents.Sessions().List()
	out := make([]Goal, 0)
	for _, m := range metas {
		ss, err := s.agents.Sessions().Get(m.ID)
		if err != nil {
			continue
		}
		if g := s.get(ss); g != nil {
			out = append(out, *g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := statusRank(out[i].Status), statusRank(out[j].Status)
		if ri != rj {
			return ri < rj
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Session < out[j].Session
	})
	return out
}

func (s *Service) setAuth(sid string, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v {
		s.auth[sid] = true
	} else {
		delete(s.auth, sid)
	}
	delete(s.lastText, sid)
}

func bptr(b bool) *bool { return &b }

func (s *Service) status(ss *session.Session, g *Goal, d StatusData) error {
	if d.Rounds == 0 {
		d.Rounds = g.Rounds
	}
	_, err := ss.Append(TypeStatus, g.Agent, d)
	return err
}

// SetOptions configure a new goal.
type SetOptions struct {
	Objective string
	MaxRounds int
	Agent     string // default: the session's first agent
	Budget    Budget
	Criteria  []string
	Verify    string
	Authorize bool
	// NoKickoff skips queueing the synthetic "goal" prompt on Set+Authorize
	// (used when the caller sends the user's own chat message right after).
	NoKickoff bool
	By        string
}

// Set replaces the session's goal.
func (s *Service) Set(sessionID string, o SetOptions) (*Goal, error) {
	ss, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	o.Objective = strings.TrimSpace(o.Objective)
	if o.Objective == "" {
		return nil, fmt.Errorf("%w: objective is required", ErrInvalid)
	}
	if o.MaxRounds == 0 {
		o.MaxRounds = s.cfg.DefaultMaxRounds
	}
	if o.MaxRounds < 1 || o.MaxRounds > s.cfg.MaxRoundsLimit {
		return nil, fmt.Errorf("%w: maxRounds must be between 1 and %d", ErrInvalid, s.cfg.MaxRoundsLimit)
	}
	if o.Budget.MaxUSD < 0 || o.Budget.MaxTokens < 0 || o.Budget.MaxMinutes < 0 {
		return nil, fmt.Errorf("%w: budget limits must not be negative", ErrInvalid)
	}
	o.Criteria = cleanStrings(o.Criteria)
	var checks []string
	for _, c := range o.Criteria {
		if structuredCriterion(c) {
			checks = append(checks, c)
		}
	}
	if err := agentloop.ValidateChecks(checks, nil); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	o.Verify = strings.TrimSpace(o.Verify)
	members := ss.Meta().Agents
	if o.Agent == "" && len(members) > 0 {
		o.Agent = members[0]
	}
	if o.Agent == "" || !slices.Contains(members, o.Agent) {
		return nil, fmt.Errorf("%w: agent must be a member of the session", ErrInvalid)
	}
	s.opMu.Lock()
	if _, err := ss.Append(TypeSet, o.Agent, SetData{
		Objective: o.Objective,
		MaxRounds: o.MaxRounds,
		Agent:     o.Agent,
		Budget:    o.Budget,
		Criteria:  o.Criteria,
		Verify:    o.Verify,
		By:        o.By,
	}); err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	s.setAuth(ss.ID(), false)
	s.opMu.Unlock()
	if o.Authorize {
		return s.authorize(sessionID, o.By, !o.NoKickoff)
	}
	g := s.get(ss)
	s.emitChanged(ss.ID(), g.Agent, g.Status)
	return g, nil
}

// Clear removes the goal.
func (s *Service) Clear(sessionID, by string) error {
	ss, err := s.session(sessionID)
	if err != nil {
		return err
	}
	s.opMu.Lock()
	g := s.get(ss)
	if g == nil {
		s.opMu.Unlock()
		return ErrNoGoal
	}
	agentID := g.Agent
	s.setAuth(ss.ID(), false)
	_, err = ss.Append(TypeCleared, agentID, map[string]string{"by": by})
	s.opMu.Unlock()
	if err == nil {
		s.emitChanged(ss.ID(), agentID, "cleared")
	}
	return err
}

// Authorize lets the goal continue automatically (a person's decision; it
// is required again after every restart or fork). An active goal starts
// working right away.
func (s *Service) Authorize(sessionID, by string) (*Goal, error) {
	return s.authorize(sessionID, by, true)
}

func (s *Service) authorize(sessionID, by string, kickoff bool) (*Goal, error) {
	return s.transition(sessionID, by, func(g *Goal) (StatusData, error) {
		if g.Status == StatusComplete {
			return StatusData{}, ErrComplete
		}
		d := StatusData{Status: g.Status, Code: g.BlockedReason, Reason: g.BlockedDetail}
		return d, nil
	}, true, kickoff)
}

// Resume reactivates a paused or blocked goal and authorises it.
func (s *Service) Resume(sessionID, by string) (*Goal, error) {
	return s.transition(sessionID, by, func(g *Goal) (StatusData, error) {
		if g.Status == StatusComplete {
			return StatusData{}, ErrComplete
		}
		return StatusData{Status: StatusActive}, nil
	}, true, true)
}

// Pause stops automatic continuation (the running step finishes).
func (s *Service) Pause(sessionID, by string) (*Goal, error) {
	return s.transition(sessionID, by, func(g *Goal) (StatusData, error) {
		if g.Status == StatusComplete {
			return StatusData{}, ErrComplete
		}
		return StatusData{Status: StatusPaused}, nil
	}, false, false)
}

func (s *Service) transition(sessionID, by string, fn func(*Goal) (StatusData, error), authorize, kickoff bool) (*Goal, error) {
	ss, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	s.opMu.Lock()
	g := s.get(ss)
	if g == nil {
		s.opMu.Unlock()
		return nil, ErrNoGoal
	}
	d, err := fn(g)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	d.By = by
	if authorize {
		d.Authorized = bptr(true)
	}
	if err := s.status(ss, g, d); err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	if authorize {
		s.setAuth(ss.ID(), true)
	}
	s.opMu.Unlock()
	g = s.get(ss)
	s.emitChanged(ss.ID(), g.Agent, g.Status)
	if authorize && kickoff && g.Status == StatusActive {
		s.kickoff(ss, g)
	}
	return g, nil
}

func (s *Service) prompt(g *Goal, round int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Continue working toward the goal: %s\n", g.Objective)
	parts := []string{fmt.Sprintf("Round %d/%d", round, g.MaxRounds)}
	if g.Budget.MaxUSD > 0 {
		rem := g.Budget.MaxUSD - g.SpentUSD
		if rem < 0 {
			rem = 0
		}
		parts = append(parts, fmt.Sprintf("remaining budget %s of %s", formatUSD(rem), formatUSD(g.Budget.MaxUSD)))
	}
	if g.Budget.MaxTokens > 0 {
		rem := g.Budget.MaxTokens - g.SpentTokens
		if rem < 0 {
			rem = 0
		}
		parts = append(parts, fmt.Sprintf("%d/%d tokens remaining", rem, g.Budget.MaxTokens))
	}
	if g.Budget.MaxMinutes > 0 {
		remSec := g.Budget.MaxMinutes*60 - g.ElapsedSec
		if remSec < 0 {
			remSec = 0
		}
		parts = append(parts, fmt.Sprintf("%dm remaining of %dm", (remSec+59)/60, g.Budget.MaxMinutes))
	}
	fmt.Fprintf(&b, "(%s.)\n", strings.Join(parts, "; "))
	if rem := remainingCriteria(g); len(rem) > 0 {
		b.WriteString("Remaining acceptance criteria:\n")
		for _, c := range rem {
			fmt.Fprintf(&b, "- [ ] %s\n", c)
		}
	}
	if g.Verify != "" {
		fmt.Fprintf(&b, "Self-verification before calling goal_complete: %s\n", g.Verify)
	}
	fmt.Fprintf(&b, "Use goal_checkpoint to log milestones and completed criteria. Derive the checks from the objective. Verify each actual result before calling goal_complete with a summary of the evidence. If you are blocked, call goal_blocked with a reason and a code (%s, %s, %s or %s).",
		CodeNeedsInput, CodeApprovalRejected, CodeError, CodeNoProgress)
	return b.String()
}

func (s *Service) kickoffPrompt(g *Goal) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Work toward the goal: %s\n", g.Objective)
	if len(g.Criteria) > 0 {
		b.WriteString("Acceptance criteria:\n")
		for _, c := range g.Criteria {
			fmt.Fprintf(&b, "- [ ] %s\n", c)
		}
	}
	if g.Verify != "" {
		fmt.Fprintf(&b, "Self-verification before calling goal_complete: %s\n", g.Verify)
	}
	b.WriteString("Use goal_checkpoint to log milestones and completed criteria. Derive the checks from the objective. Verify each actual result before calling goal_complete with a summary of the evidence. If you are blocked, call goal_blocked with a reason and a code.")
	return b.String()
}

// kickoff queues a first input for the goal's agent unless it is already
// working on (or has queued work for) this session.
func (s *Service) kickoff(ss *session.Session, g *Goal) {
	a, ok := s.agents.Get(g.Agent)
	if !ok {
		return
	}
	s.mu.Lock()
	busy := s.turns[a.ID()] == ss.ID()
	s.mu.Unlock()
	if busy {
		return
	}
	for _, in := range a.Queue() {
		if in.Session == ss.ID() {
			return
		}
	}
	_, _ = a.Enqueue(agent.Input{Session: ss.ID(), Text: s.kickoffPrompt(g), From: "goal", Tag: "goal:" + ss.ID()})
}

func (s *Service) blockLocked(ss *session.Session, g *Goal, code, reason string) {
	_ = s.status(ss, g, StatusData{Status: StatusBlocked, Code: code, Reason: reason, By: "system"})
}

// guardBudget enforces USD, token, and time caps before each LLM step in an
// active authorized goal so a single multi-step turn cannot blow past budgets.
func (s *Service) guardBudget(a *agent.Agent, ss *session.Session) error {
	if a == nil || ss == nil {
		return nil
	}
	s.opMu.Lock()
	ss, g := s.budgetOwner(ss, a.ID())
	if g != nil && g.Status == StatusBlocked && (g.BlockedReason == CodeBudgetTime || g.BlockedReason == CodeBudgetUSD || g.BlockedReason == CodeBudgetTokens) && g.Agent != a.ID() {
		s.opMu.Unlock()
		return fmt.Errorf("parent goal budget exceeded (%s)", g.BlockedReason)
	}
	if g == nil || g.Status != StatusActive || !g.Authorized {
		s.opMu.Unlock()
		return nil
	}
	code, detail, exceeded := s.checkBudget(g)
	if !exceeded {
		s.opMu.Unlock()
		return nil
	}
	s.blockLocked(ss, g, code, detail)
	s.opMu.Unlock()
	s.afterBlocked(ss.ID(), g, code, detail)
	return fmt.Errorf("goal budget exceeded (%s): %s", code, detail)
}

// reminderNote returns a concise per-step reminder when an active authorized
// goal is attached to the session, so even the very first user-initiated turn
// knows it is pursuing a persistent autonomous goal without mutating req.System.
func (s *Service) reminderNote(a *agent.Agent, ss *session.Session) string {
	if a == nil || ss == nil {
		return ""
	}
	s.opMu.Lock()
	g := s.get(ss)
	s.opMu.Unlock()
	if g == nil || g.Status != StatusActive || !g.Authorized || g.Agent != a.ID() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Active autonomous goal]\nObjective: %s\nRounds used: %d/%d", g.Objective, g.Rounds, g.MaxRounds)
	if rem := remainingCriteria(g); len(rem) > 0 {
		b.WriteString("\nRemaining acceptance criteria:")
		for _, c := range rem {
			fmt.Fprintf(&b, "\n- [ ] %s", c)
		}
	}
	if g.Verify != "" {
		fmt.Fprintf(&b, "\nSelf-verification before calling goal_complete: %s", g.Verify)
	}
	fmt.Fprintf(&b, "\nUse goal_checkpoint to record milestones, goal_complete with evidence after checking the actual outcome, or goal_blocked (%s, %s, %s, or %s) if you need human input.",
		CodeNeedsInput, CodeApprovalRejected, CodeError, CodeNoProgress)
	return b.String()
}

// onStopping decides whether the turn continues for another round.
func (s *Service) onStopping(a *agent.Agent) bool {
	s.mu.Lock()
	sid := s.turns[a.ID()]
	s.mu.Unlock()
	if sid == "" {
		return false
	}
	ss, err := s.session(sid)
	if err != nil {
		return false
	}
	s.opMu.Lock()
	g := s.get(ss)
	if g == nil || g.Status != StatusActive || !g.Authorized || g.Agent != a.ID() {
		s.opMu.Unlock()
		return false
	}
	if code, detail, exceeded := s.checkBudget(g); exceeded {
		s.blockLocked(ss, g, code, detail)
		s.opMu.Unlock()
		s.afterBlocked(sid, g, code, detail)
		return false
	}
	if g.Rounds >= g.MaxRounds {
		reason := fmt.Sprintf("reached the round limit (%d)", g.MaxRounds)
		s.blockLocked(ss, g, CodeMaxRounds, reason)
		s.opMu.Unlock()
		s.afterBlocked(sid, g, CodeMaxRounds, reason)
		return false
	}
	text := lastAgentAssistantText(ss, a.ID())
	s.mu.Lock()
	prev, seen := s.lastText[sid]
	s.lastText[sid] = text
	s.mu.Unlock()
	if seen && prev == text {
		reason := "the last round produced the same reply as the one before"
		s.blockLocked(ss, g, CodeNoProgress, reason)
		s.opMu.Unlock()
		s.afterBlocked(sid, g, CodeNoProgress, reason)
		return false
	}
	round := g.Rounds + 1
	if err := s.status(ss, g, StatusData{Status: StatusActive, Rounds: round}); err != nil {
		s.opMu.Unlock()
		return false
	}
	if err := a.Inject(ss, s.prompt(g, round), "goal"); err != nil {
		reason := "could not record the continuation: " + err.Error()
		s.blockLocked(ss, g, CodeError, reason)
		s.opMu.Unlock()
		s.afterBlocked(sid, g, CodeError, reason)
		return false
	}
	agentID := g.Agent
	s.opMu.Unlock()
	s.emitChanged(sid, agentID, StatusActive)
	return true
}

func (s *Service) onTurnEnd(e agentloop.TurnEndEvent) {
	s.mu.Lock()
	if s.turns[e.Agent] == e.Session {
		delete(s.turns, e.Agent)
	}
	s.mu.Unlock()
	ss, err := s.session(e.Session)
	if err != nil {
		return
	}
	s.opMu.Lock()
	g := s.get(ss)
	p := s.pending[e.Session]
	if p.status.By == e.Agent {
		delete(s.pending, e.Session)
	}
	if g == nil || g.Agent != e.Agent || g.Status != StatusActive {
		s.opMu.Unlock()
		return
	}
	var (
		blockedCode   string
		blockedDetail string
		changedStatus string
	)
	switch {
	case p.setSeq != 0 && p.setSeq == g.SetSeq && p.status.By == e.Agent && e.Status == "completed":
		if err := s.commitCompletion(ss, g, p, e); err != nil {
			blockedCode, blockedDetail = CodeError, err.Error()
			s.blockLocked(ss, g, blockedCode, blockedDetail)
			break
		}
		s.opMu.Unlock()
		s.emitChanged(ss.ID(), g.Agent, StatusComplete)
		s.notifyComplete(ss.ID(), g, p.status.Summary)
		return
	case e.Unsuccessful() && (e.StopReason != agentloop.StopMaxSteps || !g.Authorized):
		blockedCode, blockedDetail = CodeError, e.Error
		s.blockLocked(ss, g, blockedCode, blockedDetail)
	case e.Status == "cancelled":
		if s.status(ss, g, StatusData{Status: StatusPaused, By: "stop"}) == nil {
			changedStatus = StatusPaused
		}
	case (e.StopReason == agentloop.StopMaxSteps || (e.Status == "completed" && e.StopReason != "stop_turn" && e.Steps > 0)) && g.Authorized:
		// The loop's step cap ended the turn while the goal is still open:
		// continue in a new turn, counting it as a single round.
		if code, detail, exceeded := s.checkBudget(g); exceeded {
			blockedCode, blockedDetail = code, detail
			s.blockLocked(ss, g, blockedCode, blockedDetail)
			break
		}
		if g.Rounds >= g.MaxRounds {
			blockedCode, blockedDetail = CodeMaxRounds, fmt.Sprintf("reached the round limit (%d)", g.MaxRounds)
			s.blockLocked(ss, g, blockedCode, blockedDetail)
			break
		}
		if e.StopReason != agentloop.StopMaxSteps {
			text := lastAgentAssistantText(ss, g.Agent)
			s.mu.Lock()
			prev, seen := s.lastText[ss.ID()]
			s.lastText[ss.ID()] = text
			s.mu.Unlock()
			if seen && prev == text {
				blockedCode, blockedDetail = CodeNoProgress, "the last round produced the same reply as the one before"
				s.blockLocked(ss, g, blockedCode, blockedDetail)
				break
			}
		}
		round := g.Rounds + 1
		if s.status(ss, g, StatusData{Status: StatusActive, Rounds: round}) == nil {
			changedStatus = StatusActive
			if a, ok := s.agents.Get(g.Agent); ok {
				_, _ = a.Enqueue(agent.Input{Session: ss.ID(), Text: s.prompt(g, round), From: "goal", Tag: "goal:" + ss.ID()})
			}
		}
	}
	s.opMu.Unlock()
	if blockedCode != "" {
		s.afterBlocked(ss.ID(), g, blockedCode, blockedDetail)
	} else if changedStatus != "" {
		s.emitChanged(ss.ID(), g.Agent, changedStatus)
	}
}

func lastAgentAssistantText(ss *session.Session, agentID string) string {
	for e := range ss.Backward() {
		if e.Type == session.TypeAssistantMessage && e.Agent == agentID {
			var m session.AssistantMessage
			if e.Decode(&m) == nil {
				return strings.TrimSpace(m.Message.Text())
			}
			return ""
		}
	}
	return ""
}

func (s *Service) onDecided(d approval.DecidedData) {
	s.mu.Lock()
	sid := s.calls[d.CallID]
	delete(s.calls, d.CallID)
	s.mu.Unlock()
	if sid == "" || d.Outcome != approval.OutcomeRejected {
		return
	}
	ss, err := s.session(sid)
	if err != nil {
		return
	}
	s.opMu.Lock()
	g := s.get(ss)
	if g == nil || g.Status != StatusActive {
		s.opMu.Unlock()
		return
	}
	reason := "an approval was rejected"
	if d.Message != "" {
		reason += ": " + d.Message
	}
	s.blockLocked(ss, g, CodeApprovalRejected, reason)
	s.opMu.Unlock()
	s.afterBlocked(sid, g, CodeApprovalRejected, reason)
}

func (s *Service) tools() []*tools.Tool {
	kinds := []string{"agent", "channel"}
	return []*tools.Tool{
		{
			Name:        "goal_checkpoint",
			Description: "Record a progress milestone for this conversation's goal without stopping the turn. Use this to log completed criteria and verification status.",
			Params: tools.Schema(map[string]any{
				"summary": tools.Prop("string", "What milestone or progress was achieved"),
				"completed_criteria": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Acceptance criteria completed so far",
				},
				"verified": tools.Prop("boolean", "Whether self-verification passed at this checkpoint"),
			}, "summary"),
			Category:     tools.CategoryNone,
			SessionKinds: kinds,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Summary           string   `json:"summary"`
					CompletedCriteria []string `json:"completed_criteria"`
					Verified          bool     `json:"verified"`
				}
				_ = call.Decode(&a)
				a.Summary = strings.TrimSpace(a.Summary)
				if a.Summary == "" {
					return tools.Errorf("summary is required"), nil
				}
				ss := call.Session
				if ss == nil {
					return tools.Errorf("no session"), nil
				}
				s.opMu.Lock()
				g := s.get(ss)
				if g == nil {
					s.opMu.Unlock()
					return tools.Errorf("this conversation has no goal"), nil
				}
				if g.Status != StatusActive || !g.Authorized || call.Agent != g.Agent {
					s.opMu.Unlock()
					return tools.Errorf("goal is not active and authorized for this agent"), nil
				}
				cp := CheckpointData{
					Round:   g.Rounds,
					Summary: a.Summary,
					// A self-reported milestone cannot certify a host check.
					CompletedCriteria: slices.DeleteFunc(cleanStrings(a.CompletedCriteria), func(c string) bool { return structuredCriterion(strings.ToLower(c)) }),
					Verified:          a.Verified,
					Tokens:            g.SpentTokens,
					USD:               g.SpentUSD,
					By:                call.Agent,
				}
				if _, err := ss.Append(TypeGoalCheckpoint, g.Agent, cp); err != nil {
					s.opMu.Unlock()
					return tools.Errorf("could not record checkpoint: %v", err), nil
				}
				// Logging a milestone is concrete progress: reset stall detection.
				s.mu.Lock()
				delete(s.lastText, ss.ID())
				s.mu.Unlock()
				agentID, status := g.Agent, g.Status
				s.opMu.Unlock()
				s.emitChanged(ss.ID(), agentID, status)
				return tools.Result{Content: "Checkpoint recorded.", StopTurn: false}, nil
			},
		},
		{
			Name:        "goal_complete",
			Description: "Submit the goal for completion. Include all remaining criteria in completed_criteria and verified=true after any required self-check. Structured checks need independent evidence.",
			Params: tools.Schema(map[string]any{
				"summary":  tools.Prop("string", "What was achieved"),
				"verified": tools.Prop("boolean", "Whether self-verification passed before completing"),
				"completed_criteria": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Any remaining acceptance criteria completed",
				},
			}, "summary"),
			Category:     tools.CategoryNone,
			SessionKinds: kinds,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Summary           string   `json:"summary"`
					Verified          bool     `json:"verified"`
					CompletedCriteria []string `json:"completed_criteria"`
				}
				_ = call.Decode(&a)
				return s.fromTool(call, StatusData{
					Status:            StatusComplete,
					Summary:           a.Summary,
					Verified:          a.Verified,
					CompletedCriteria: cleanStrings(a.CompletedCriteria),
					By:                call.Agent,
				}, "")
			},
		},
		{
			Name:        "goal_blocked",
			Description: "Report that this conversation's goal cannot progress without a person. Automatic continuation stops until someone resumes it.",
			Params: tools.Schema(map[string]any{
				"reason": tools.Prop("string", "What is blocking progress and what is needed"),
				"code":   map[string]any{"type": "string", "enum": agentBlockedCodes, "description": "Reason code"},
			}, "reason"),
			Category:     tools.CategoryNone,
			SessionKinds: kinds,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Reason string `json:"reason"`
					Code   string `json:"code"`
				}
				_ = call.Decode(&a)
				if a.Code == "" {
					a.Code = CodeNeedsInput
				}
				if !slices.Contains(agentBlockedCodes, a.Code) {
					return tools.Errorf("unknown code %q", a.Code), nil
				}
				return s.fromTool(call, StatusData{Status: StatusBlocked, Code: a.Code, Reason: a.Reason, By: call.Agent}, "Goal marked blocked; a person has been asked to help.")
			},
		},
	}
}

func (s *Service) fromTool(call tools.Call, d StatusData, ok string) (tools.Result, error) {
	ss := call.Session
	if ss == nil {
		return tools.Errorf("no session"), nil
	}
	s.opMu.Lock()
	g := s.get(ss)
	if g == nil {
		s.opMu.Unlock()
		return tools.Errorf("this conversation has no goal"), nil
	}
	if g.Status != StatusActive || !g.Authorized || g.Agent != call.Agent {
		s.opMu.Unlock()
		return tools.Errorf("goal is not active and authorized for this agent"), nil
	}
	if d.Status == StatusComplete {
		result := s.requestCompletion(ss, g, d)
		s.opMu.Unlock()
		return result, nil
	}
	if err := s.status(ss, g, d); err != nil {
		s.opMu.Unlock()
		return tools.Errorf("could not record: %v", err), nil
	}
	s.opMu.Unlock()
	s.afterBlocked(ss.ID(), g, d.Code, d.Reason)
	return tools.Result{Content: ok, StopTurn: true}, nil
}

// Plugin provides the goals service, the continuation listener, budget guards,
// and the goal_checkpoint / goal_complete / goal_blocked tools.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/goals",
	Inject:      []string{agent.ServiceKey, tools.ServiceKey},
	Optional:    []string{usage.ServiceKey, llm.ServiceKey, notify.ServiceKey, gateway.ServiceKey},
	Description: "Persistent session goals: round/cost/token/time budgets, checkpoints, verification criteria, blocked reason codes, re-authorisation after restart/fork.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.MaxRoundsLimit <= 0 {
			cfg.MaxRoundsLimit = 100
		}
		if cfg.DefaultMaxRounds <= 0 {
			cfg.DefaultMaxRounds = 10
		}
		if cfg.DefaultMaxRounds > cfg.MaxRoundsLimit {
			cfg.DefaultMaxRounds = cfg.MaxRoundsLimit
		}
		s := &Service{
			c:        c,
			agents:   kernel.Use[*agent.Registry](c, agent.ServiceKey),
			cfg:      cfg,
			notifyCh: make(chan notify.Notification, goalNotifyQueueSize),
			auth:     map[string]bool{},
			turns:    map[string]string{},
			lastText: map[string]string{},
			calls:    map[string]string{},
			pending:  map[string]completion{},
		}
		for range goalNotifyWorkers {
			c.Go(func(ctx context.Context) {
				for {
					select {
					case <-ctx.Done():
						return
					case x := <-s.notifyCh:
						if n := s.notifier(); n != nil {
							sctx, cancel := context.WithTimeout(ctx, goalNotifySendTimeout)
							n.Send(sctx, x)
							cancel()
						}
					}
				}
			})
		}
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		for _, t := range s.tools() {
			t.Relevant = hasGoal
			reg.Register(c, t)
		}
		agentloop.Request.Use(c, func(ctx context.Context, x agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
			if err := s.guardBudget(x.Agent, x.Session); err != nil {
				return nil, err
			}
			req, err := next(ctx, x)
			if err != nil || req == nil || x.Agent == nil || x.Session == nil {
				return req, err
			}
			if note := s.reminderNote(x.Agent, x.Session); note != "" {
				req.Reminders = append(req.Reminders, note)
			}
			return req, nil
		})
		agentloop.TurnStarted.Listen(c, func(e agentloop.TurnStartEvent) {
			s.mu.Lock()
			s.turns[e.Agent.ID()] = e.Session.ID()
			s.mu.Unlock()
		})
		agentloop.TurnEnded.Listen(c, s.onTurnEnd)
		agentloop.ReviewRejected.Listen(c, func(x agentloop.ReviewRequest) {
			s.opMu.Lock()
			defer s.opMu.Unlock()
			if s.pending[x.Session.ID()].status.By == x.Agent.ID() {
				delete(s.pending, x.Session.ID())
			}
		})
		agentloop.BeforeReview.Listen(c, func(_ context.Context, x agentloop.ReviewRequest) (agentloop.ReviewScope, bool) {
			if s.guardBudget(x.Agent, x.Session) != nil {
				return agentloop.ReviewScope{OverBudget: true}, true
			}
			if !hasGoal(x.Session) {
				return agentloop.ReviewScope{}, false
			}
			s.opMu.Lock()
			defer s.opMu.Unlock()
			g := s.get(x.Session)
			if g == nil || g.Status != StatusActive || g.Agent != x.Agent.ID() {
				return agentloop.ReviewScope{}, false
			}
			p := s.pending[x.Session.ID()]
			if p.setSeq != g.SetSeq || p.status.By != g.Agent {
				return agentloop.ReviewScope{Interim: true}, true
			}
			return agentloop.ReviewScope{Objective: g.Objective, Summary: p.status.Summary}, true
		})
		agentloop.CompletionChecks.Listen(c, func(_ context.Context, ev agentloop.CompletionCheckRequest) ([]string, bool) {
			if ev.Capture {
				if hasGoal(ev.Session) {
					g := Project(ev.Session.View())
					if g != nil && g.Agent == ev.Agent && g.Status == StatusActive {
						return g.Criteria, len(g.Criteria) > 0
					}
				}
				return nil, false
			}
			checks := s.completionChecks(ev.Agent, ev.Session.ID())
			return checks, len(checks) > 0
		})
		agentloop.TurnStopping.Listen(c, func(_ context.Context, a *agent.Agent) (bool, error) {
			return s.onStopping(a), nil
		})
		approval.Asked.Listen(c, func(r approval.Request) {
			s.mu.Lock()
			s.calls[r.CallID] = r.Session
			s.mu.Unlock()
		})
		approval.Decided.Listen(c, s.onDecided)
		return c.Provide(ServiceKey, s)
	},
})
