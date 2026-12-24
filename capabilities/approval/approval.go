// Package approval defines the `approval` capability: one-shot approval
// requests with a closed outcome set. Only OutcomeAllowedOnce lets a call
// proceed. No responder, a responder error or an invalid answer all mean
// OutcomeUnavailable (fail closed). See docs/06-security-model.md §4.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "approval"

type Outcome string

const (
	OutcomeAllowedOnce Outcome = "allowed-once"
	OutcomeRejected    Outcome = "rejected"
	OutcomeCancelled   Outcome = "cancelled"
	OutcomeUnavailable Outcome = "unavailable"
)

// Valid reports whether o is in the closed set.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomeAllowedOnce, OutcomeRejected, OutcomeCancelled, OutcomeUnavailable:
		return true
	}
	return false
}

// Request references an already-recorded tool call by id; it does not copy
// the arguments (the card attaches to the streamed call).
type Request struct {
	SSH string `json:"ssh,omitempty"` // SSH destination and project for this operation
	// OriginInput identifies the queue entry for in-process IM routing.
	OriginInput string `json:"-"`
	// DesktopOnly keeps the review summary out of chat and webhook fan-out.
	DesktopOnly bool   `json:"desktopOnly,omitempty"`
	CallID      string `json:"callId"`
	Session     string `json:"session"`
	Agent       string `json:"agent"`
	Tool        string `json:"tool"`
	Category    string `json:"category"`
	Summary     string `json:"summary"` // human-readable "what it wants to do"
	Reason      string `json:"reason"`  // matched rule
	// Preview is longer optional context shown on demand (e.g. the output
	// a workflow gate is about to pass on); Summary stays one line.
	Preview string    `json:"preview,omitempty"`
	Asked   time.Time `json:"asked"`
	// Rememberable is false for categories that may never be remembered
	// (external payment); ConfirmRemember asks for a second confirmation.
	Rememberable    bool `json:"rememberable"`
	ConfirmRemember bool `json:"confirmRemember"`
	// Elicit is set when the request is a question for the person rather
	// than a yes or no on the call: an MCP server asking for input mid-call
	// (MCP elicitation). CallID is then its own id, and Parent the tool
	// call it belongs to.
	Elicit *Elicitation `json:"elicit,omitempty"`
	Parent string       `json:"parent,omitempty"`
}

// QuestionOption is one selectable choice in an agent's ask_user question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// Question is one structured question presented by the agent via ask_user.
type Question struct {
	ID          string           `json:"id"`
	Header      string           `json:"header,omitempty"`
	Question    string           `json:"question"`
	MultiSelect bool             `json:"multiSelect,omitempty"`
	Options     []QuestionOption `json:"options"`
}

// PlanProposal is a structured implementation plan presented by the agent via
// plan_propose before making edits.
type PlanProposal struct {
	Title   string   `json:"title"`
	Summary string   `json:"summary,omitempty"`
	Files   []string `json:"files,omitempty"`
	Steps   []string `json:"steps"`
	Risks   []string `json:"risks,omitempty"`
}

// Elicitation is what an MCP server or built-in tool asks the person:
// a form (Schema: a flat JSON Schema of strings, numbers, booleans and
// enums), a link to open (URL), a secret to store in the vault (mode
// "secret", whose submitted value is returned in-memory to the caller and
// never written to session logs or emitted events), structured
// multiple-choice questions from the agent (mode "question"), or an
// interactive implementation plan review card (mode "plan").
type Elicitation struct {
	WorkRevision string          `json:"workRevision,omitempty"`
	Server       string          `json:"server"` // the MCP server, "vault", or "agent"
	Mode         string          `json:"mode"`   // form | url | secret | question | plan
	Message      string          `json:"message"`
	Schema       json.RawMessage `json:"schema,omitempty"`
	URL          string          `json:"url,omitempty"`
	SecretName   string          `json:"secretName,omitempty"` // suggested vault secret name (mode "secret")
	EnvHint      string          `json:"envHint,omitempty"`    // optional env var hint (mode "secret")
	Exists       bool            `json:"exists,omitempty"`     // true if vault already has this secret
	Masked       string          `json:"masked,omitempty"`     // masked preview if Exists
	Questions    []Question      `json:"questions,omitempty"`  // structured questions (mode "question")
	Plan         *PlanProposal   `json:"plan,omitempty"`       // structured plan review (mode "plan")
}

// Decision is a responder's answer.
type Decision struct {
	Outcome  Outcome `json:"outcome"`
	Message  string  `json:"message,omitempty"`  // rejection reason passed to the agent
	Remember bool    `json:"remember,omitempty"` // "always allow" for this agent+category
	// Confirmed is the second confirmation required when the request has
	// ConfirmRemember (e.g. external publishing). Without it Remember is
	// dropped by the service.
	Confirmed bool   `json:"confirmed,omitempty"`
	By        string `json:"by,omitempty"` // responder / person
	// Values are what the person filled in, for an elicitation form.
	Values map[string]any `json:"values,omitempty"`
}

// Responder answers approval requests. ok=false means "not mine".
type Responder interface {
	Name() string
	Respond(ctx context.Context, req Request) (Decision, bool)
}

// Policy values recorded as approval/policy session events.
const (
	PolicyAsk   = "ask"
	PolicyNever = "never"
)

type PolicyData struct {
	Policy string `json:"policy"`
}

// DesktopEvent reports whether an approval event is for the local desktop only.
func DesktopEvent(e session.Event) bool {
	if e.Type != session.TypeApprovalAsked && e.Type != session.TypeApprovalDecided {
		return false
	}
	var flag struct {
		DesktopOnly bool `json:"desktopOnly"`
	}
	return e.Decode(&flag) != nil || flag.DesktopOnly
}

type DecidedData struct {
	DesktopOnly   bool   `json:"desktopOnly,omitempty"`
	Session       string `json:"session,omitempty"`
	Agent         string `json:"agent,omitempty"`
	Tool          string `json:"tool,omitempty"`
	Category      string `json:"category,omitempty"`
	GrantedByCall string `json:"grantedByCall,omitempty"`
	CallID        string `json:"callId"`
	Decision
}

// Asked/Decided are emitted (scoped to the agent) for UI and notifications.
var (
	Asked   = kernel.NewEmit[Request]("approval/asked")
	Decided = kernel.NewEmit[DecidedData]("approval/decided")
)

// Service is the `approval` service.
type Service struct {
	host       *kernel.Host
	timeout    time.Duration
	mu         sync.Mutex
	responders []Responder
	active     map[string]bool
}

func NewService(h *kernel.Host, timeout time.Duration) *Service {
	return &Service{host: h, timeout: timeout}
}

// AddResponder registers a responder for ctx's lifetime.
func (s *Service) AddResponder(c *kernel.Context, r Responder) {
	s.mu.Lock()
	s.responders = append(s.responders, r)
	s.mu.Unlock()
	c.Defer(func() {
		s.mu.Lock()
		for i, x := range s.responders {
			if x == r {
				s.responders = append(s.responders[:i:i], s.responders[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	})
}

// Policy returns the session's current approval policy.
func Policy(ss *session.Session) string {
	if e, ok := ss.Last(session.TypeApprovalPolicy); ok {
		var p PolicyData
		if e.Decode(&p) == nil && p.Policy != "" {
			return p.Policy
		}
	}
	return PolicyAsk
}

var errAudit = errors.New("approval: audit write failed")

// Ask dispatches req and blocks until a decision. The `never` policy is
// enforced here, before dispatch, so no responder can bypass it. Both the
// question and the answer are written to the session log; if either write
// fails the result is unavailable.
func (s *Service) Ask(ctx context.Context, ss *session.Session, req Request) Decision {
	return s.decide(ctx, ss, req, false)
}

// Authorize handles permission checks, never questions requiring a person's
// input. The effective mode comes from the caller, not a serialized request.
// Automatic decisions use the same audit and cancellation checks as Ask, but
// never create an inbox entry, a session grant or a remembered choice.
func (s *Service) Authorize(ctx context.Context, ss *session.Session, req Request, mode string) Decision {
	full := mode == "host"
	// A nested permission check may run long after the caller obtained
	// its mode. SDK hosts without an agent registry supply their own mode.
	if full {
		if reg, ok := kernel.Lookup[interface{ HasFullAccess(string) bool }](s.host.Root(), "agents"); ok {
			full = reg.HasFullAccess(req.Agent)
		}
	}
	return s.decide(ctx, ss, req, full)
}

const ByFullAccess = "full-access"

// FullAccessPolicy is implemented by the rules engine for direct, non-tool
// requests.
type FullAccessPolicy interface {
	FullAccessPolicy(agent, category string) (blocked, manual bool)
}

func (s *Service) decide(ctx context.Context, ss *session.Session, req Request, full bool) Decision {
	if ss == nil || req.CallID == "" {
		return Decision{Outcome: OutcomeUnavailable, Message: "missing session or call ID"}
	}
	// Responders route by call ID. Two simultaneous requests with that
	// ID must never race to receive the same person's answer.
	s.mu.Lock()
	if s.active[req.CallID] {
		s.mu.Unlock()
		return Decision{Outcome: OutcomeUnavailable, Message: "approval already pending"}
	}
	if s.active == nil {
		s.active = map[string]bool{}
	}
	s.active[req.CallID] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.active, req.CallID); s.mu.Unlock() }()
	req.Session = ss.ID()
	if req.Asked.IsZero() {
		req.Asked = time.Now().UTC()
	}
	if d, blocked := blockedDecision(ctx, ss); blocked {
		// Full access is an explicit host-level override. Cancellation and
		// deleted sessions still stop, while the session's approval policy does
		// not add another gate.
		if !full || d.Message != "approval policy is never" {
			return s.record(ss, req, d, "")
		}
	}
	if full {
		blocked, manual := false, false
		if rules, ok := kernel.Lookup[FullAccessPolicy](s.host.Root(), "rules"); ok {
			deny, require := rules.FullAccessPolicy(req.Agent, req.Category)
			blocked = blocked || deny
			manual = require
		}
		if blocked {
			return s.record(ss, req, Decision{Outcome: OutcomeRejected, By: "policy", Message: "action blocked by policy"}, "")
		}
		if !manual {
			return s.record(ss, req, Decision{Outcome: OutcomeAllowedOnce, By: ByFullAccess}, "")
		}
	}
	// Responders that take answers from elsewhere (the inbox) are ready
	// before the question is announced: a client that answers the moment it
	// sees approval/asked must not find nothing pending.
	prepared := s.prepare(req)
	if _, err := ss.Append(session.TypeApprovalAsked, req.Agent, req); err != nil {
		for _, p := range prepared {
			p.unprepare(req.CallID)
		}
		return Decision{Outcome: OutcomeUnavailable, Message: errAudit.Error()}
	}
	Asked.Emit(kernel.For(s.host, req.Agent), req)

	d := s.dispatch(ctx, req)
	for _, p := range prepared {
		p.unprepare(req.CallID)
	}
	if changed, blocked := blockedDecision(ctx, ss); blocked {
		d = changed
	}
	if !d.Outcome.Valid() {
		d = Decision{Outcome: OutcomeUnavailable, Message: "invalid responder answer"}
	}
	if d.Outcome != OutcomeAllowedOnce {
		d.Remember = false
	}
	if !req.Rememberable || (req.ConfirmRemember && !d.Confirmed) || req.Elicit != nil {
		d.Remember = false
	}
	if req.Elicit == nil || d.Outcome != OutcomeAllowedOnce {
		d.Values = nil
	}
	return s.record(ss, req, d, "")
}

func blockedDecision(ctx context.Context, ss *session.Session) (Decision, bool) {
	switch {
	case ctx.Err() != nil:
		return Decision{Outcome: OutcomeCancelled, By: "system", Message: "tool call cancelled"}, true
	case ss.Meta().Deleted:
		return Decision{Outcome: OutcomeCancelled, By: "system", Message: "session deleted"}, true
	case Policy(ss) == PolicyNever:
		return Decision{Outcome: OutcomeRejected, By: "policy", Message: "approval policy is never"}, true
	}
	return Decision{}, false
}

// RecordGrant records consumption of an already matched, single-use parked grant.
func (s *Service) RecordGrant(ctx context.Context, ss *session.Session, req Request, original string) Decision {
	if d, blocked := blockedDecision(ctx, ss); blocked {
		return s.record(ss, req, d, original)
	}
	return s.record(ss, req, Decision{Outcome: OutcomeAllowedOnce, By: "earlier approval"}, original)
}

func (s *Service) record(ss *session.Session, req Request, d Decision, original string) Decision {
	dd := DecidedData{DesktopOnly: req.DesktopOnly, CallID: req.CallID, Decision: d, Agent: req.Agent, Session: ss.ID(), Tool: req.Tool, Category: req.Category, GrantedByCall: original}
	if req.Elicit != nil && req.Elicit.Mode == "secret" {
		// Never write submitted secret values into session logs or broadcast events.
		dd.Values = nil
	}
	if _, err := ss.Append(session.TypeApprovalDecided, req.Agent, dd); err != nil {
		return Decision{Outcome: OutcomeUnavailable, Message: errAudit.Error()}
	}
	Decided.Emit(kernel.For(s.host, req.Agent), dd)
	return d
}

// preparer is a responder that registers a request before it is announced
// (see Ask); Respond then picks up what prepare set up, and unprepare
// drops it when the request is never dispatched.
type preparer interface {
	prepare(req Request)
	unprepare(callID string)
}

func (s *Service) prepare(req Request) []preparer {
	s.mu.Lock()
	rs := append([]Responder(nil), s.responders...)
	s.mu.Unlock()
	var out []preparer
	for _, r := range rs {
		if p, ok := r.(preparer); ok {
			p.prepare(req)
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) dispatch(ctx context.Context, req Request) Decision {
	s.mu.Lock()
	rs := append([]Responder(nil), s.responders...)
	s.mu.Unlock()
	if len(rs) == 0 {
		return Decision{Outcome: OutcomeUnavailable, Message: "no approver available"}
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if s.timeout > 0 {
		var c2 context.CancelFunc
		cctx, c2 = context.WithTimeout(cctx, s.timeout)
		defer c2()
	}
	type res struct {
		d  Decision
		ok bool
	}
	ch := make(chan res, len(rs))
	for _, r := range rs {
		go func(r Responder) {
			defer func() {
				if rec := recover(); rec != nil {
					ch <- res{}
				}
			}()
			d, ok := r.Respond(cctx, req)
			if ok && d.By == "" {
				d.By = r.Name()
			}
			ch <- res{d, ok}
		}(r)
	}
	for range rs {
		select {
		case x := <-ch:
			if cctx.Err() != nil {
				return Decision{Outcome: OutcomeUnavailable, Message: "approval timed out"}
			}
			if x.ok {
				return x.d // first responder to answer claims it
			}
		case <-cctx.Done():
			if ctx.Err() != nil {
				return Decision{Outcome: OutcomeCancelled, Message: "tool call cancelled"}
			}
			return Decision{Outcome: OutcomeUnavailable, Message: "approval timed out"}
		}
	}
	return Decision{Outcome: OutcomeUnavailable, Message: "no approver answered"}
}

// Inbox is the desktop responder: requests wait here until a person decides
// through the UI/API. It is also the source for the "needs you" list.
type Inbox struct {
	mu      sync.Mutex
	pending map[string]*pendingItem
	changed func()
}

type pendingItem struct {
	req     Request
	ch      chan Decision
	decided bool
}

func NewInbox(onChange func()) *Inbox {
	return &Inbox{pending: map[string]*pendingItem{}, changed: onChange}
}

func (b *Inbox) Name() string { return "desktop" }

func (b *Inbox) notify() {
	if b.changed != nil {
		b.changed()
	}
}

func (b *Inbox) prepare(req Request) {
	b.mu.Lock()
	if _, ok := b.pending[req.CallID]; !ok {
		b.pending[req.CallID] = &pendingItem{req: req, ch: make(chan Decision, 1)}
	}
	b.mu.Unlock()
	b.notify()
}

func (b *Inbox) unprepare(callID string) {
	b.mu.Lock()
	_, ok := b.pending[callID]
	delete(b.pending, callID)
	b.mu.Unlock()
	if ok {
		b.notify()
	}
}

func (b *Inbox) Respond(ctx context.Context, req Request) (Decision, bool) {
	// Ask normally prepared the item already (a decision may even be
	// waiting in it); a direct caller gets a fresh one.
	b.mu.Lock()
	it, ok := b.pending[req.CallID]
	if ctx.Err() != nil || (ok && !it.req.Asked.Equal(req.Asked)) {
		b.mu.Unlock()
		return Decision{}, false
	}
	if !ok {
		it = &pendingItem{req: req, ch: make(chan Decision, 1)}
		b.pending[req.CallID] = it
	}
	b.mu.Unlock()
	if !ok {
		b.notify()
	}
	defer func() {
		b.mu.Lock()
		if b.pending[req.CallID] == it {
			delete(b.pending, req.CallID)
		}
		b.mu.Unlock()
		b.notify()
	}()
	select {
	case d := <-it.ch:
		return d, true
	case <-ctx.Done():
		return Decision{}, false
	}
}

// Pending lists waiting requests, oldest first.
func (b *Inbox) Pending() []Request {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Request, 0, len(b.pending))
	for _, it := range b.pending {
		if !it.decided {
			out = append(out, it.req)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Asked.Before(out[j-1].Asked); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Decide answers a pending request. Returns false if it is not pending.
func (b *Inbox) Decide(callID string, d Decision) bool {
	return b.decide(callID, time.Time{}, d)
}

// DecidePending binds the answer to the request checked by the API.
func (b *Inbox) DecidePending(req Request, d Decision) bool {
	return b.decide(req.CallID, req.Asked, d)
}

func (b *Inbox) decide(id string, asked time.Time, d Decision) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	it := b.pending[id]
	if it == nil || it.decided || (!asked.IsZero() && !it.req.Asked.Equal(asked)) {
		return false
	}
	it.decided = true
	it.ch <- d
	return true
}

// InboxKey is the service key of the desktop inbox.
const InboxKey = "approval.inbox"

// Changed is emitted when the inbox's pending set changes (no delta).
var Changed = kernel.NewEmit[struct{}]("approval/changed")

// Plugin provides the approval service. Config: {"timeoutSeconds": N}
// (0 = wait indefinitely; the paused call does not block other agents).
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/approval",
	Description: "Approval service: closed outcome set, fail-closed.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			TimeoutSeconds int `json:"timeoutSeconds"`
		}](c)
		if err != nil {
			return err
		}
		return c.Provide(ServiceKey, NewService(c.Host(), time.Duration(cfg.TimeoutSeconds)*time.Second))
	},
})

// DesktopPlugin registers the desktop inbox responder.
var DesktopPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/approval-desktop",
	Inject:      []string{ServiceKey},
	Description: "Desktop approval cards (inbox responder).",
	Apply: func(c *kernel.Context) error {
		h := c.Host()
		in := NewInbox(func() { Changed.Emit(h, struct{}{}) })
		kernel.Use[*Service](c, ServiceKey).AddResponder(c, in)
		return c.Provide(InboxKey, in)
	},
})
