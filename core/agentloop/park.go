package agentloop

// Approvals that don't hold the agent up. A turn waiting for a person's
// approval is parked when something else arrives for the agent (another
// conversation, an IM thread, a routine, a background result): the call
// ends with tools.ParkedResult, the agent says it is waiting and moves on,
// and the request stays open on the desktop and in IM. When the person
// decides, a short turn in the original conversation tells the agent: an
// approved call runs once without asking again (tools grants it), a
// declined one is re-planned. A message from the person in the same
// conversation still answers the approval (replyInsteadOfApproval).
//
// Parked calls are recorded in <root>/parked.json so a restart, which
// loses the open request, tells the agent to ask again if still needed.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

var sprintf = fmt.Sprintf

// Notes that start the turn after a parked approval is decided.
const (
	ApprovedNote = "[Approved] The user approved the action you were waiting on: %s. " +
		"Run exactly the same call again now (it goes through without asking) and continue the task."
	DeclinedNote = "[Not approved] The user declined the action you were waiting on: %s.%s " +
		"Do not retry it; re-plan without it or ask the user."
	ExpiredNote = "[Approval not given] The approval you were waiting on was not answered (%s). " +
		"Ask again only if it is still needed."
	LostNote = "[Crewbase restarted] The approval you were waiting on (%s) was lost in the restart. " +
		"If the action is still needed, run the call again to ask once more; otherwise carry on."
)

// ApprovalTag prefixes the tag of the turn that reports a parked decision.
const ApprovalTag = "approval:"

type parkedCall struct {
	Remote      string `json:"remote,omitempty"`
	OriginInput string `json:"originInput,omitempty"`
	Agent       string `json:"agent"`
	Session     string `json:"session"`
	CallID      string `json:"callId"`
	Tool        string `json:"tool"`
}

const (
	decidedTTL = 5 * time.Minute
	maxDecided = 512
)

type parkBook struct {
	mu   sync.Mutex
	path string
	m    map[string]parkedCall // call id →
	// decided: calls whose decision came before they were recorded (the
	// decision runs on its own goroutine); add skips them. Bounded by TTL/cap.
	decided map[string]time.Time
}

func (b *parkBook) load() []parkedCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := os.ReadFile(b.path)
	if err != nil {
		return nil
	}
	var xs []parkedCall
	_ = json.Unmarshal(raw, &xs)
	return xs
}

func (b *parkBook) saveLocked() {
	xs := make([]parkedCall, 0, len(b.m))
	for _, p := range b.m {
		xs = append(xs, p)
	}
	if len(xs) == 0 {
		_ = os.Remove(b.path)
		return
	}
	raw, err := json.MarshalIndent(xs, "", "  ")
	if err != nil {
		return
	}
	_ = atomicfile.WriteFile(b.path, raw, 0o600)
}

func (b *parkBook) pruneDecidedLocked(now time.Time) {
	if len(b.decided) == 0 {
		return
	}
	for k, ts := range b.decided {
		if now.Sub(ts) > decidedTTL {
			delete(b.decided, k)
		}
	}
	for len(b.decided) > maxDecided {
		var oldestKey string
		var oldestAt time.Time
		for k, ts := range b.decided {
			if oldestKey == "" || ts.Before(oldestAt) {
				oldestKey, oldestAt = k, ts
			}
		}
		delete(b.decided, oldestKey)
	}
}

func (b *parkBook) add(p parkedCall) {
	b.mu.Lock()
	now := time.Now()
	b.pruneDecidedLocked(now)
	if _, ok := b.decided[p.CallID]; ok {
		delete(b.decided, p.CallID)
		b.mu.Unlock()
		return
	}
	if b.m == nil {
		b.m = map[string]parkedCall{}
	}
	b.m[p.CallID] = p
	b.saveLocked()
	b.mu.Unlock()
}

func (b *parkBook) remove(callID string) {
	b.mu.Lock()
	now := time.Now()
	b.pruneDecidedLocked(now)
	if _, ok := b.m[callID]; ok {
		delete(b.m, callID)
		b.saveLocked()
	} else {
		if b.decided == nil {
			b.decided = map[string]time.Time{}
		}
		b.decided[callID] = now
		b.pruneDecidedLocked(now)
	}
	b.mu.Unlock()
}

// startParking wires parking up; called once the agents are loaded.
func (l *loop) startParking() {
	l.parked.path = filepath.Join(l.agents.Root(), "parked.json")
	for _, p := range l.parked.load() { // left over from before a restart
		if a, ok := l.agents.Get(p.Agent); ok {
			l.continueApproval(a, p, sprintf(LostNote, p.Tool))
		}
	}
	l.parked.mu.Lock()
	l.parked.m = map[string]parkedCall{}
	l.parked.saveLocked()
	l.parked.mu.Unlock()

	tools.ParkedDecided.Listen(l.c, func(pd tools.ParkedDecision) {
		l.parked.remove(pd.CallID)
		a, ok := l.agents.Get(pd.Agent)
		if !ok {
			return
		}
		what := pd.Summary
		if what == "" {
			what = pd.Tool
		}
		var text string
		switch pd.Decision.Outcome {
		case approval.OutcomeAllowedOnce:
			text = sprintf(ApprovedNote, what)
		case approval.OutcomeRejected:
			why := ""
			if pd.Decision.Message != "" {
				why = " Their note: " + pd.Decision.Message
			}
			text = sprintf(DeclinedNote, what, why)
		default:
			reason := string(pd.Decision.Outcome)
			if pd.Decision.Message != "" {
				reason = pd.Decision.Message
			}
			text = sprintf(ExpiredNote, reason)
		}
		l.continueApproval(a, parkedCall{Remote: pd.Remote, Agent: pd.Agent, Session: pd.Session, CallID: pd.CallID, OriginInput: pd.OriginInput}, text)
	})
}

// Recover identity from the durable queue, never from an approval summary.
// Keep the IM tag so the driver rechecks the gateway before continuing.
func (l *loop) continueApproval(a *agent.Agent, p parkedCall, text string) {
	ss, err := l.agents.Sessions().Get(p.Session)
	if err != nil || ss.Meta().Deleted {
		return
	}
	in := agent.Input{Remote: p.Remote, Session: p.Session, Tag: ApprovalTag + p.CallID, Text: text}
	// a call made in a channel topic is answered in it
	in.Thread = callThread(ss, a.ID(), p.CallID)
	if p.OriginInput != "" || ss.Meta().Kind == "im" {
		for ev := range ss.Backward() {
			if ev.Agent != a.ID() || ev.Type != session.TypeInputQueued {
				continue
			}
			var src agent.Input
			if ev.Decode(&src) != nil || src.ID != p.OriginInput || src.ID == "" {
				continue
			}
			if src.Session == p.Session && src.Agent == a.ID() && strings.HasPrefix(src.Tag, "im:") && src.Scope != "" && src.SenderID != "" {
				in.Tag, in.Mode, in.SenderID, in.Scope, in.OriginInput = src.Tag, src.Mode, src.SenderID, src.Scope, src.ID
			}
			break
		}
		if in.OriginInput == "" {
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"text": "审批无法关联到原即时通讯请求，已停止"})
			return
		}
	}
	if _, err := a.Enqueue(in); err != nil {
		_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"text": "审批后无法恢复原任务，已停止"})
	}
}

// parkedNow records a call that stopped waiting for its approval.
func (l *loop) parkedNow(agentID, session string, exe tools.Execution) {
	l.parked.add(parkedCall{Remote: exe.Call.Remote, OriginInput: exe.Call.OriginInput, Agent: agentID, Session: session, CallID: exe.Call.ID, Tool: exe.Call.Name})
}

// replyInsteadOfApproval runs whenever an agent's queue changes. While a
// turn waits for an approval: a message from the person in the same
// conversation answers it (declined; their message is what the agent reads
// next); anything else waiting parks the call so it is not stuck behind it.
func (l *loop) replyInsteadOfApproval(agentID string) {
	a, ok := l.agents.Get(agentID)
	if !ok || a.Paused() {
		return
	}
	v, ok := l.cur.Load(agentID)
	if !ok {
		return
	}
	cur := v.(agent.Input)
	q := a.Queue()
	if len(q) == 0 {
		return
	}
	// Choosing "Queue" in the same session explicitly asks to wait for the
	// current turn rather than parking its active approval.
	if q[0].Session == cur.Session && q[0].Queue {
		return
	}
	if q[0].Tag == "" && agent.Joinable(cur, q[0]) {
		// only the calls this turn is waiting on now: a parked request from
		// an earlier turn stays open until the person answers it
		waiting := l.toolsReg.WaitingCalls(agentID)
		if len(waiting) == 0 {
			return
		}
		in, ok := kernel.Lookup[*approval.Inbox](l.c, approval.InboxKey)
		if !ok {
			return
		}
		for _, r := range in.Pending() {
			if r.Agent == agentID && r.Session == cur.Session && slices.Contains(waiting, r.CallID) {
				in.Decide(r.CallID, approval.Decision{Outcome: approval.OutcomeRejected, Message: RejectForReply, By: "reply"})
			}
		}
		return
	}
	l.toolsReg.Park(agentID)
}

// callThread is the channel topic of the turn that made call callID: the
// thread of agentID's turn/start before the call (0: none).
func callThread(ss *session.Session, agentID, callID string) int64 {
	found := false
	for e := range ss.Backward() {
		if e.Agent != agentID {
			continue
		}
		switch {
		case !found && e.Type == session.TypeToolCall:
			var c session.ToolCallData
			found = e.Decode(&c) == nil && c.Call.ID == callID
		case found && e.Type == session.TypeTurnStart:
			var t TurnStart
			if e.Decode(&t) == nil {
				return t.Thread
			}
			return 0
		}
	}
	return 0
}
