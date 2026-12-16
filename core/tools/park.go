package tools

// Parking: a turn waiting for an approval can stop waiting so the agent
// handles other work (another conversation, an IM thread, a background
// result). The approval request itself is not touched — it stays open on
// every responder (desktop card, IM) until a person decides — only the
// tool call ends, with ParkedResult. The decision is emitted as
// ParkedDecided; if it allows the call, a one-time grant lets the same call
// (agent, session, tool, identical arguments) run once without asking again
// within GrantTTL, so the agent can pick the work up where it stopped.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// ParkedResult is what the model sees for a call parked while waiting.
const ParkedResult = "Waiting for the user's approval (they have not answered yet). Do not wait, retry or work around it: " +
	"tell the user in one short line that this is waiting for their approval, then end your turn. " +
	"When they decide you will get a message and can continue from here."

// GrantTTL bounds how long an approval given to a parked call stays usable.
const GrantTTL = time.Hour

// ParkedDecision is a person's answer to an approval whose call was parked.
type ParkedDecision struct {
	Remote      string
	OriginInput string
	Agent       string
	Session     string
	CallID      string
	Tool        string
	Summary     string
	Decision    approval.Decision
}

// ParkedDecided is emitted (scoped to the agent) when a parked call's
// approval is decided.
var ParkedDecided = kernel.NewEmit[ParkedDecision]("tools/parked-decided")

type parking struct {
	mu      sync.Mutex
	waiting map[string]map[chan struct{}]string // agent → park signal → id of the call waiting for approval
	sticky  map[string]bool                     // agent parked: later waits in the same turn park at once
	grants  map[grantScope]grant
	lateSeq uint64
	late    map[string]map[uint64]context.CancelFunc // agent → late-waiter cancels
}

type grantScope struct {
	agent, session string
	tool           *Tool
	review         [32]byte
	policy, mode   int64
}
type grant struct {
	expires  time.Time
	original string
}

// Bind a parked answer to the reviewed execution context, including the
// registration and the policy revision. A new call ID alone may differ.
func grantKey(call Call, tool *Tool, dec *Decision) grantScope {
	policy, _ := call.Session.Last(session.TypeApprovalPolicy)
	mode, _ := call.Session.Last(session.TypeModeChanged)
	review, _ := json.Marshal([]any{call.Remote, call.OriginInput, call.Name, []byte(call.Args), call.Mode, call.Workspace, call.Roots, call.ReadRoots, call.Offline, dec.ReviewScope, dec.Category, dec.Summary, dec.Preview, dec.Reason, dec.Rememberable, dec.ConfirmRemember})
	return grantScope{call.Agent, call.Session.ID(), tool, sha256.Sum256(review), policy.Seq, mode.Seq}
}

func (p *parking) wait(agent, callID string) chan struct{} {
	ch := make(chan struct{})
	p.mu.Lock()
	if p.sticky[agent] {
		p.mu.Unlock()
		close(ch)
		return ch
	}
	if p.waiting == nil {
		p.waiting = map[string]map[chan struct{}]string{}
	}
	if p.waiting[agent] == nil {
		p.waiting[agent] = map[chan struct{}]string{}
	}
	p.waiting[agent][ch] = callID
	p.mu.Unlock()
	return ch
}

func (p *parking) done(agent string, ch chan struct{}) {
	p.mu.Lock()
	if p.waiting[agent] == nil {
		p.mu.Unlock()
		return
	}
	delete(p.waiting[agent], ch)
	if len(p.waiting[agent]) == 0 {
		delete(p.waiting, agent)
	}
	p.mu.Unlock()
}

// Park stops agent's calls that are waiting for an approval from waiting
// (their requests stay open). It reports whether any call was waiting.
func (r *Registry) Park(agent string) bool {
	p := &r.park
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for ch := range p.waiting[agent] {
		close(ch)
		n++
	}
	delete(p.waiting, agent)
	if n > 0 {
		if p.sticky == nil {
			p.sticky = map[string]bool{}
		}
		p.sticky[agent] = true
	}
	return n > 0
}

// Unpark ends the parking Park started (the turn is over): the next turn
// waits for its approvals again.
func (r *Registry) Unpark(agent string) {
	r.park.mu.Lock()
	delete(r.park.sticky, agent)
	r.park.mu.Unlock()
}

// Waiting reports whether agent has a call waiting for an approval.
func (r *Registry) Waiting(agent string) bool {
	r.park.mu.Lock()
	defer r.park.mu.Unlock()
	return len(r.park.waiting[agent]) > 0
}

// WaitingCalls lists the ids of agent's calls waiting for an approval now
// (not parked ones, whose requests stay open after their turn ended).
func (r *Registry) WaitingCalls(agent string) []string {
	r.park.mu.Lock()
	defer r.park.mu.Unlock()
	out := make([]string, 0, len(r.park.waiting[agent]))
	for _, id := range r.park.waiting[agent] {
		out = append(out, id)
	}
	return out
}

func (p *parking) grant(key grantScope, original string) {
	p.mu.Lock()
	if p.grants == nil {
		p.grants = map[grantScope]grant{}
	}
	now := time.Now()
	for k, exp := range p.grants {
		if now.After(exp.expires) {
			delete(p.grants, k)
		}
	}
	p.grants[key] = grant{now.Add(GrantTTL), original}
	p.mu.Unlock()
}

// take consumes a live grant for key.
func (p *parking) take(key grantScope) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.grants[key]
	delete(p.grants, key)
	if time.Now().Before(g.expires) {
		return g.original
	}
	return ""
}

func (p *parking) trackLate(agent string, cancel context.CancelFunc) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lateSeq++
	id := p.lateSeq
	if p.late == nil {
		p.late = map[string]map[uint64]context.CancelFunc{}
	}
	if p.late[agent] == nil {
		p.late[agent] = map[uint64]context.CancelFunc{}
	}
	p.late[agent][id] = cancel
	return id
}

func (p *parking) untrackLate(agent string, id uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.late[agent]; m != nil {
		delete(m, id)
		if len(m) == 0 {
			delete(p.late, agent)
		}
	}
}

// CancelParked cancels any late-waiter approval goroutines for agent (e.g. on agent deletion).
func (r *Registry) CancelParked(agent string) {
	r.park.mu.Lock()
	m := r.park.late[agent]
	delete(r.park.late, agent)
	for k := range r.park.grants {
		if k.agent == agent {
			delete(r.park.grants, k)
		}
	}
	delete(r.park.sticky, agent)
	r.park.mu.Unlock()
	for _, cancel := range m {
		cancel()
	}
}

// CancelAllParked cancels all late-waiter approval goroutines (e.g. on plugin unload).
func (r *Registry) CancelAllParked() {
	r.park.mu.Lock()
	all := r.park.late
	r.park.late = nil
	r.park.grants = nil
	r.park.sticky = nil
	r.park.mu.Unlock()
	for _, m := range all {
		for _, cancel := range m {
			cancel()
		}
	}
}

// ask runs the approval and waits for it, unless the call is parked first:
// then parked is true and the decision is handled when it comes (emitted
// as ParkedDecided; an allowed call is granted one rerun).
func (r *Registry) ask(ctx context.Context, agent, callID string, run func(context.Context) approval.Decision, onLate func(approval.Decision)) (dd approval.Decision, parked bool) {
	// The request outlives the turn if the call is parked, so it preserves
	// ctx values without the turn's deadline/cancel, while binding its
	// lifetime to r.hostCtx (plugin unload) and r.park.late (agent delete).
	actx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopHostWatch := func() bool { return false }
	if r.hostCtx != nil {
		stopHostWatch = context.AfterFunc(r.hostCtx, cancel)
	}
	cleanup := func() {
		stopHostWatch()
		cancel()
	}
	res := make(chan approval.Decision, 1)
	// waiting before the request is sent: a background result queued as
	// soon as the card shows must find the call to park (registering after
	// starting the request raced with it and left the turn stuck)
	park := r.park.wait(agent, callID)
	defer r.park.done(agent, park)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				if r.host != nil {
					r.host.Log().Error("approval responder panic", "agent", agent, "callId", callID, "panic", rec)
				}
				res <- approval.Decision{Outcome: approval.OutcomeUnavailable, Message: fmt.Sprintf("approval panicked: %v", rec)}
			}
		}()
		res <- run(actx)
	}()
	select {
	case dd = <-res:
		cleanup()
		return dd, false
	case <-ctx.Done():
		cleanup()
		return <-res, false
	case <-park:
		id := r.park.trackLate(agent, cancel)
		go func() {
			defer func() {
				r.park.untrackLate(agent, id)
				cleanup()
				if rec := recover(); rec != nil && r.host != nil {
					r.host.Log().Error("parked approval callback panic", "agent", agent, "callId", callID, "panic", rec)
				}
			}()
			d := <-res
			if actx.Err() != nil {
				return
			}
			onLate(d)
		}()
		return approval.Decision{}, true
	}
}
