package agent

// An agent's input queue: enqueue, cancel, pause and resume, claim the
// next input, join or steer the running turn, reorder, and stop.

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

// ---------------------------------------------------------------- queue

// CheckRequirements bounds the additional model input and receipt size.
func CheckRequirements(criteria, deliverables []string) error {
	for _, group := range [][]string{criteria, deliverables} {
		if len(group) > 16 {
			return errors.New("at most 16 checks or deliverables")
		}
		for _, item := range group {
			if len(item) == 0 || len(item) > 1024 {
				return errors.New("each check must be between 1 and 1024 bytes")
			}
		}
	}
	return nil
}

// Enqueue records and queues an input. Front=true jumps the queue.
func (a *Agent) Enqueue(in Input) (Input, error) {
	return a.EnqueueWithReceipt(in, nil)
}

// EnqueueWithReceipt runs receipt after the durable append, before the
// driver can claim the input. This lets a gateway install a reply card even
// when a local model finishes immediately. No agent lock is held.
func (a *Agent) EnqueueWithReceipt(in Input, receipt func()) (Input, error) {
	if err := CheckRequirements(in.AcceptanceCriteria, in.Deliverables); err != nil {
		return in, err
	}
	in.RecheckAllowed = slices.Clone(in.RecheckAllowed)
	in.AcceptanceCriteria = slices.Clone(in.AcceptanceCriteria)
	in.Deliverables = slices.Clone(in.Deliverables)
	if in.ID == "" {
		in.ID = session.NewID("in")
	}
	// WhileIdle prevents claims, but an enqueue can already be between
	// its durable append and the queue. Don't retire its session mid-write.
	if !a.sessionMu.TryRLock() {
		return in, ErrConversationBusy
	}
	defer a.sessionMu.RUnlock()
	if in.Session == "" {
		in.Session = a.Spec().Session
	}
	if in.Scope != "" && in.Scope != a.reg.ConversationScope(a.ID(), in.Session) {
		return in, errors.New("scheduled conversation changed")
	}
	in.Queued = time.Now().UTC()
	in.Agent = a.id
	ss, err := a.reg.sessions.Get(in.Session)
	if err != nil {
		return in, err
	}
	if ss.Meta().Deleted {
		return in, errors.New("conversation was deleted")
	}
	if _, err := ss.Append(session.TypeInputQueued, a.id, in); err != nil {
		return in, err
	}
	if receipt != nil {
		receipt()
	}
	a.mu.Lock()
	if in.Front {
		a.queue = append([]Input{in}, a.queue...)
	} else {
		a.queue = append(a.queue, in)
	}
	a.mu.Unlock()
	a.signal()
	QueueChanged.Emit(a.ctx, a.id)
	return in, nil
}

// Cancel removes a queued input.
func (a *Agent) Cancel(inputID string) bool {
	a.mu.Lock()
	var found *Input
	for i, x := range a.queue {
		if x.ID == inputID {
			cp := x
			found = &cp
			copy(a.queue[i:], a.queue[i+1:])
			a.queue[len(a.queue)-1] = Input{}
			a.queue = a.queue[:len(a.queue)-1]
			break
		}
	}
	a.mu.Unlock()
	if found == nil {
		return false
	}
	ss, err := a.reg.sessions.Get(found.Session)
	if err == nil {
		_, err = ss.Append(session.TypeInputCancelled, a.id, map[string]string{"id": inputID})
	}
	if err != nil {
		a.logAppendErr("input/cancelled", err)
		a.requeue([]Input{*found})
		return false
	}
	InputCancelled.Emit(a.ctx, *found)
	QueueChanged.Emit(a.ctx, a.id)
	return true
}

// Pause stops claiming new inputs (the current turn continues).
func (a *Agent) Pause() {
	a.pauseMu.Lock()
	a.mu.Lock()
	a.paused = true
	a.mu.Unlock()
	if ss, err := a.Session(); err == nil {
		if _, err := ss.Append(session.TypeQueuePaused, a.id, nil); err != nil {
			a.logAppendErr("queue/paused", err)
		}
	}
	a.pauseMu.Unlock()
	QueueChanged.Emit(a.ctx, a.id)
}

// Resume resumes claiming inputs.
func (a *Agent) Resume() {
	a.pauseMu.Lock()
	a.mu.Lock()
	a.paused = false
	a.mu.Unlock()
	if ss, err := a.Session(); err == nil {
		if _, err := ss.Append(session.TypeQueueResumed, a.id, nil); err != nil {
			a.logAppendErr("queue/resumed", err)
		}
	}
	a.pauseMu.Unlock()
	a.signal()
	QueueChanged.Emit(a.ctx, a.id)
}

func (a *Agent) logAppendErr(typ string, err error) {
	if a.reg != nil && a.reg.c != nil {
		a.reg.c.Log().Warn("agent queue: session append failed", "agent", a.id, "type", typ, "err", err)
	}
}

// Paused reports whether the queue is paused.
func (a *Agent) Paused() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paused
}

// Queue returns a snapshot of waiting inputs.
func (a *Agent) Queue() []Input {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Input(nil), a.queue...)
}

// Claim pops the next input unless paused. The claim is recorded.
func (a *Agent) Claim() (Input, bool) {
	a.mu.Lock()
	if a.paused || a.held || len(a.queue) == 0 {
		a.mu.Unlock()
		return Input{}, false
	}
	in := a.queue[0]
	a.queue[0] = Input{}
	a.queue = a.queue[1:]
	a.curInput, a.curSession, a.stopCur = in.ID, in.Session, nil
	a.mu.Unlock()
	if !a.recordClaim(in, "") {
		a.SetCurrent("", nil)
		a.requeue([]Input{in})
		return Input{}, false
	}
	QueueChanged.Emit(a.ctx, a.id)
	return in, true
}

// Joinable reports whether next can join the turn working on cur: both
// are plain messages (from people, or results of background work: jobs,
// delegations, follow-ups — nobody waits for the turn end of those), for
// the same conversation, run mode and model. Several results arriving
// together become one turn, and one update.
func Joinable(cur, next Input) bool {
	if cur.LocalAgent != "" || next.LocalAgent != "" || cur.OwnerConfirmed != next.OwnerConfirmed || cur.InternalDelegation != next.InternalDelegation {
		return false
	}
	if len(cur.AcceptanceCriteria)+len(next.AcceptanceCriteria)+len(cur.Deliverables)+len(next.Deliverables) > 0 || cur.Personal != next.Personal || next.Scope != "" || cur.Scope != "" || next.Queue || !plain(cur) || !plain(next) || cur.Remote != next.Remote || cur.Session != next.Session || cur.Thread != next.Thread || cur.Mode != next.Mode {
		return false
	}
	if next.Model != nil && (cur.Model == nil || *cur.Model != *next.Model) {
		return false
	}
	return true
}

// Absorb claims the inputs at the head of the queue that can join the
// turn working on cur (Joinable), in order: several messages sent in a row
// become one turn and one reply, and a message sent mid-turn is seen at
// the next step instead of waiting for the turn to end. Nothing is taken
// while the queue is paused. The claims are recorded.
func (a *Agent) Absorb(cur Input) []Input {
	a.mu.Lock()
	if a.paused {
		a.mu.Unlock()
		return nil
	}
	n := 0
	for n < len(a.queue) && Joinable(cur, a.queue[n]) {
		n++
	}
	if n == 0 {
		a.mu.Unlock()
		return nil
	}
	got := append([]Input(nil), a.queue[:n]...)
	clear(a.queue[:n])
	a.queue = a.queue[n:]
	a.mu.Unlock()
	for i, in := range got {
		if !a.recordClaim(in, cur.ID) {
			a.requeue(got[i:])
			got = got[:i]
			break
		}
	}
	QueueChanged.Emit(a.ctx, a.id)
	return got
}

func (a *Agent) recordClaim(in Input, joined string) bool {
	ss, err := a.reg.sessions.Get(in.Session)
	if err == nil {
		data := map[string]string{"id": in.ID}
		if joined != "" {
			data["joined"] = joined
		}
		_, err = ss.Append(session.TypeInputClaimed, a.id, data)
	}
	if err != nil {
		a.logAppendErr(session.TypeInputClaimed, err)
		return false
	}
	return true
}

// Leave uncommitted inputs in the queue without spinning on a failed disk.
// Resume or the next enqueue wakes the driver.
func (a *Agent) requeue(inputs []Input) {
	a.mu.Lock()
	a.queue = append(slices.Clone(inputs), a.queue...)
	a.mu.Unlock()
	QueueChanged.Emit(a.ctx, a.id)
}

// ReturnJoined restores the unrecorded tail of an Absorb batch. The
// claimed event will also restore these messages after a crash.
func (a *Agent) ReturnJoined(inputs []Input) { a.requeue(inputs) }

// Queue order spans sessions. Store only ids and join flags beside the
// agent spec. Session logs remain authoritative for presence and scope.
type position struct {
	ID    string
	Queue bool
}

func (a *Agent) restoreOrder(pending []Input) []Input {
	var order []position
	b, err := os.ReadFile(a.reg.specPath(a.id) + ".queue")
	if err == nil && json.Unmarshal(b, &order) != nil {
		order = nil
	}
	ranks := make(map[string]int, len(order))
	for i, x := range order {
		ranks[x.ID] = i
	}
	rank := func(in Input) int {
		if in.Resumed {
			return -2
		}
		if r, ok := ranks[in.ID]; ok {
			return r
		}
		if in.Front {
			return -1
		}
		return len(order)
	}
	for i, in := range pending {
		if r, ok := ranks[in.ID]; ok {
			pending[i].Queue = order[r].Queue
		}
	}
	slices.SortStableFunc(pending, func(x, y Input) int {
		rx, ry := rank(x), rank(y)
		if rx != ry {
			return rx - ry
		}
		if rx == -1 {
			return y.Queued.Compare(x.Queued)
		}
		return x.Queued.Compare(y.Queued)
	})
	return pending
}

// Steer moves a message to the head and allows joining the current turn.
func (a *Agent) Steer(id string) bool { return a.reorder(id, 0, true) }

// Move shifts a waiting message by places, clamped to either end.
func (a *Agent) Move(id string, by int) bool { return a.reorder(id, by, false) }

func (a *Agent) reorder(id string, by int, steer bool) bool {
	a.mu.Lock()
	idx := slices.IndexFunc(a.queue, func(in Input) bool { return in.ID == id })
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	q := slices.Clone(a.queue)
	in := q[idx]
	to := idx + min(max(by, -idx), len(q)-1-idx)
	if steer {
		to = 0
		in.Queue = false
	}
	q = slices.Insert(slices.Delete(q, idx, idx+1), to, in)
	order := make([]position, len(q))
	for i, x := range q {
		order[i] = position{x.ID, x.Queue}
	}
	b, _ := json.Marshal(order)
	var err error
	if a.reg != nil {
		err = atomicfile.WriteFile(a.reg.specPath(a.id)+".queue", b, 0600)
	}
	if err == nil {
		a.queue = q
	}
	a.mu.Unlock()
	if err != nil {
		a.logAppendErr("queue/order", err)
		return false
	}
	QueueChanged.Emit(a.ctx, a.id)
	if steer {
		a.signal()
	}
	return true
}

// Wake returns a channel signalled when inputs arrive or the queue resumes.
func (a *Agent) Wake() <-chan struct{} { return a.wake }

func (a *Agent) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// SetStopper installs the cancel func of the running turn.
func (a *Agent) SetStopper(stop func()) { a.SetCurrent("", stop) }

// SetCurrent records the input being worked on and its cancel func. A
// stop requested for the input between Claim and SetCurrent fires now.
func (a *Agent) SetCurrent(inputID string, stop func()) {
	a.mu.Lock()
	a.stopCur, a.curInput = stop, inputID
	if inputID == "" {
		a.curSession = ""
	}
	fire := stop != nil && inputID != "" && a.stopReq == inputID
	if fire || inputID == "" {
		a.stopReq = ""
	}
	a.mu.Unlock()
	if fire {
		stop()
	}
}

// Idle takes one snapshot of queued and claimed work. Claim sets curInput
// before removing the input becomes observable, and the driver clears it
// only after the turn-end listeners return.
func (a *Agent) Idle() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.queue) == 0 && a.curInput == "" &&
		(a.status == StatusIdle || a.status == StatusFailed || a.status == StatusPaused)
}

// WhileIdle runs fn if the agent has no work (nothing running, waiting or
// queued, and the queue not paused) and keeps it that way until fn returns:
// an input queued meanwhile is claimed only afterwards. It reports whether
// fn ran. For changes to the history that must not land in the middle of a
// turn (a rewind): checking for idle first and changing afterwards leaves a
// gap in which a message can arrive, be answered and then be taken back.
func (a *Agent) WhileIdle(fn func()) bool {
	a.mu.Lock()
	if a.held || a.paused || len(a.queue) > 0 || a.curInput != "" || a.status == StatusRunning || a.status == StatusWaiting {
		a.mu.Unlock()
		return false
	}
	a.held = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.held = false
		a.mu.Unlock()
		a.signal()
	}()
	fn()
	return true
}

// CurrentInput returns the id of the input being worked on ("" = idle).
func (a *Agent) CurrentInput() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.curInput
}

// StopInput cancels the turn working on inputID, or removes it from the
// queue if it has not started. It never touches another input's turn.
func (a *Agent) StopInput(inputID string) bool {
	a.mu.Lock()
	stop := a.stopCur
	cur := a.curInput == inputID && inputID != ""
	if cur && stop == nil {
		// Claimed but the turn has not installed its stopper yet.
		a.stopReq = inputID
		a.mu.Unlock()
		return true
	}
	a.mu.Unlock()
	if cur {
		stop()
		return true
	}
	return a.Cancel(inputID)
}

// StopIn cancels the running turn only when it works in session id (an
// agent working elsewhere is left alone). A turn claimed but not started
// yet is stopped as soon as it starts.
func (a *Agent) StopIn(id string) bool {
	a.mu.Lock()
	if a.curInput == "" || a.curSession != id {
		a.mu.Unlock()
		return false
	}
	in := a.curInput
	a.mu.Unlock()
	return a.StopInput(in)
}

// Stop cancels the running turn (the queue and workspace are kept).
// A turn claimed but not started yet is stopped as soon as SetCurrent runs.
func (a *Agent) Stop() bool {
	a.mu.Lock()
	stop := a.stopCur
	cur := a.curInput
	if stop == nil && cur != "" {
		a.stopReq = cur
		a.mu.Unlock()
		return true
	}
	a.mu.Unlock()
	if stop == nil {
		return false
	}
	stop()
	return true
}
