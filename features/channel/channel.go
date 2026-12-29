// Package channel is channel-local: shared channels where several agents
// and humans share context and file references, with exactly one task owner
// at a time and explicit handovers (A-3, A-4, A-5). Channel state (owner,
// lifecycle) is folded from session events.
package channel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "channel"

// Session event types.
const (
	TypeOwner    = "channel/owner"
	TypeHandover = "channel/handover"
	TypeState    = "channel/state"
	TypeMembers  = "channel/members"
	TypeSettings = "channel/settings"
)

// Settings are per-channel options (folded from channel/settings events).
type Settings struct {
	// HandoverConfirm requires a person to approve each handover
	// (roadmap open question #1; default: automatic).
	HandoverConfirm bool `json:"handoverConfirm"`
	// Template identifies the starter prompts and icon. It never affects routing.
	Template string `json:"template,omitempty"`
}

// ChannelSettings returns the current settings.
func ChannelSettings(ss *session.Session) Settings {
	var st Settings
	if e, ok := ss.Last(TypeSettings); ok {
		_ = e.Decode(&st)
	}
	return st
}

// SetSettings records new settings.
func (s *Service) SetSettings(id string, st Settings) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	_, err = ss.Append(TypeSettings, "", st)
	return err
}

// Lifecycle states.
const (
	StateActive   = "active"
	StatePaused   = "paused"
	StateArchived = "archived"
	// StateDeleted hides the channel everywhere; its log is kept (the
	// session log is append-only and remains auditable).
	StateDeleted = "deleted"
)

// OwnerData is recorded whenever the owner changes.
type OwnerData struct {
	Owner  string `json:"owner"`
	Prev   string `json:"prev,omitempty"`
	By     string `json:"by,omitempty"`     // human or agent who caused it
	Reason string `json:"reason,omitempty"` // created | assigned | handover | reassigned
}

// Handover is the payload of channel/handover (and its Waterfall).
type Handover struct {
	Channel string   `json:"channel"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Note    string   `json:"note"`
	Files   []string `json:"files,omitempty"` // references, never copies
	// Thread is the topic the handover was made in: it passes that topic's
	// work on and leaves the channel's owner as it is (0: the channel's task).
	Thread int64 `json:"thread,omitempty"`
}

// View is a channel snapshot.
type View struct {
	session.Meta
	Owner    string   `json:"owner"`
	State    string   `json:"state"`
	Members  []string `json:"members"`
	Settings Settings `json:"settings"`
}

var (
	// HandoverCheck may verify artifacts / receiver state and rewrite the
	// note; returning an error rejects the handover.
	HandoverCheck = kernel.NewWaterfall[Handover, Handover]("channel/handover")
	// OwnerChanged notifies UI and notifications.
	OwnerChanged = kernel.NewEmit[OwnerEvent]("channel/owner-changed")
)

// OwnerEvent reports an owner change.
type OwnerEvent struct {
	Channel string `json:"channel"`
	OwnerData
}

// Service is the `channel` service.
type Service struct {
	c        *kernel.Context
	sessions *session.Store
	agents   *agent.Registry
	mu       sync.Mutex // serializes owner changes (CAS on the log)
}

// Create makes a channel. The first member is the initial owner.
func (s *Service) Create(name string, members []string, folder, by string) (View, error) {
	name = strings.TrimSpace(strings.TrimPrefix(name, "#"))
	if name == "" {
		return View{}, errors.New("channel name is required")
	}
	if len(members) == 0 {
		return View{}, errors.New("a channel needs at least one agent")
	}
	team := ""
	for i, m := range members {
		a, ok := s.agents.Get(m)
		if !ok {
			return View{}, fmt.Errorf("unknown agent %q", m)
		} else if a.IsChat() || a.Spec().Primary {
			return View{}, fmt.Errorf("%q is a chat, not an agent; chats cannot join channels", m)
		}
		// a channel lives in one team: its members' team
		if t := a.Spec().TeamID(); i == 0 {
			team = t
		} else if t != team {
			return View{}, fmt.Errorf("%s 在另一个团队；一个频道里的 Agent 必须属于同一个团队", a.Spec().Name)
		}
	}
	if team == agent.DefaultTeam {
		team = ""
	}
	ss, err := s.sessions.Create(session.Meta{Kind: "channel", Title: name, Agents: members, Folder: folder, Team: team})
	if err != nil {
		return View{}, err
	}
	if _, err := ss.Append(TypeState, "", map[string]string{"state": StateActive}); err != nil {
		return View{}, err
	}
	if err := s.setOwner(ss, members[0], by, "created"); err != nil {
		return View{}, err
	}
	return s.view(ss), nil
}

func (s *Service) channel(id string) (*session.Session, error) {
	ss, err := s.sessions.Get(id)
	if err != nil || ss.Meta().Kind != "channel" || State(ss) == StateDeleted {
		return nil, fmt.Errorf("channel %s not found", id)
	}
	return ss, nil
}

// Restore unhides the original log without enqueuing a resume message.
func (s *Service) Restore(id, state, by string) (View, error) {
	ss, err := s.sessions.Get(id)
	if err != nil || ss.Meta().Kind != "channel" || !ss.Meta().Deleted || State(ss) != StateDeleted {
		return View{}, fmt.Errorf("archived channel %s unavailable", id)
	}
	m := ss.Meta()
	team := agent.TeamOf(m.Team)
	for _, member := range m.Agents {
		a, ok := s.agents.Get(member)
		if !ok || a.IsChat() || a.Spec().Primary || a.Spec().TeamID() != team {
			return View{}, fmt.Errorf("channel member %q is no longer available in its team", member)
		}
	}
	if state != StateArchived && state != StateActive {
		state = StatePaused
	}
	if err := s.setState(ss, state, by); err != nil {
		return View{}, err
	}
	if err := ss.UpdateMeta(func(m *session.Meta) { m.Deleted = false }); err != nil {
		return View{}, errors.Join(err, s.setState(ss, StateDeleted, by))
	}
	return s.view(ss), nil
}

// Delete stops the channel's work and hides it. Messages are not erased:
// the session log stays on disk for audit.
func (s *Service) Delete(id, by string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	_ = s.Stop(id, by)
	if err := s.setState(ss, StateDeleted, by); err != nil {
		return err
	}
	return ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true })
}

// markDeleted gives channels deleted before Meta.Deleted existed the flag,
// so they stop showing up in lists.
func (s *Service) markDeleted() {
	for _, m := range s.sessions.List() {
		if m.Kind != "channel" || m.Deleted {
			continue
		}
		if ss, err := s.sessions.Get(m.ID); err == nil && State(ss) == StateDeleted {
			_ = ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true })
		}
	}
}

// Rename changes the title and/or folder.
func (s *Service) Rename(id string, title, folder *string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	return ss.UpdateMeta(func(m *session.Meta) {
		if title != nil {
			if t := strings.TrimSpace(strings.TrimPrefix(*title, "#")); t != "" {
				m.Title = t
			}
		}
		if folder != nil {
			m.Folder = strings.TrimSpace(*folder)
		}
	})
}

// Owner returns the current owner of a channel session.
func Owner(ss *session.Session) string {
	if e, ok := ss.Last(TypeOwner); ok {
		var d OwnerData
		if e.Decode(&d) == nil {
			return d.Owner
		}
	}
	return ""
}

// State returns the lifecycle state.
func State(ss *session.Session) string {
	if e, ok := ss.Last(TypeState); ok {
		var d map[string]string
		if e.Decode(&d) == nil {
			return d["state"]
		}
	}
	return StateActive
}

func (s *Service) view(ss *session.Session) View {
	m := ss.Meta()
	return View{Meta: m, Owner: Owner(ss), State: State(ss), Members: m.Agents, Settings: ChannelSettings(ss)}
}

// Get returns a channel view.
func (s *Service) Get(id string) (View, error) {
	ss, err := s.channel(id)
	if err != nil {
		return View{}, err
	}
	return s.view(ss), nil
}

// List returns all channels.
func (s *Service) List() []View {
	var out []View
	for _, m := range s.sessions.List() {
		if m.Kind != "channel" {
			continue
		}
		if ss, err := s.sessions.Get(m.ID); err == nil && State(ss) != StateDeleted {
			out = append(out, s.view(ss))
		}
	}
	return out
}

func (s *Service) setOwner(ss *session.Session, owner, by, reason string) error {
	prev := Owner(ss)
	if prev == owner && reason != "created" {
		return nil
	}
	d := OwnerData{Owner: owner, Prev: prev, By: by, Reason: reason}
	if _, err := ss.Append(TypeOwner, "", d); err != nil {
		return err
	}
	OwnerChanged.Emit(s.c, OwnerEvent{Channel: ss.ID(), OwnerData: d})
	return nil
}

// PostResult tells the caller who got the message and their queue position.
type PostResult struct {
	Agent    string `json:"agent"`
	Input    string `json:"input"`
	Position int    `json:"position"` // 0 = being worked on next
	// Agents are all the members the message went to (several @mentions).
	Agents []string `json:"agents,omitempty"`
	// Failed is set on partial dispatch; never retry the whole group.
	Failed []string `json:"failed,omitempty"`
	// Seq is the message's seq when it was recorded as it was posted.
	Seq int64 `json:"seq,omitempty"`
	// Thread is the topic (its root's seq) the message went to; a message
	// that opens a topic is its own root.
	Thread int64 `json:"thread,omitempty"`
}

// Post sends a human message. "@agent" gives this one task to that member
// and the owner stays; otherwise the current owner receives it. Changing
// the owner is Reassign (the channel panel) or a handover.
func (s *Service) Post(id, text, from string) (PostResult, error) {
	return s.PostReply(id, text, from, nil)
}

// PostReply is Post answering an earlier message (回复), quoted, with the
// skills / tool families / prompt templates picked with / (use).
func (s *Service) PostReply(id, text, from string, reply *session.Quote, use ...session.Invoke) (PostResult, error) {
	return s.post(id, text, from, "", reply, use, nil)
}

// PostTopic starts a topic when thread is zero, or posts under the given
// message. Mentions select recipients independently of the destination.
func (s *Service) PostTopic(id, text, from string, reply *session.Quote, thread int64, use ...session.Invoke) (PostResult, error) {
	return s.postFrom(id, text, from, "", reply, use, nil, false, thread, thread == 0)
}

// PostCapped is Post for messages from outside (a webhook event): the
// turns it starts run no wider than mode (sandbox, read-only).
func (s *Service) PostCapped(id, text, from, mode string) (PostResult, error) {
	return s.post(id, text, from, mode, nil, nil, nil)
}

func (s *Service) post(id, text, from, mode string, reply *session.Quote, use []session.Invoke, expected []string) (PostResult, error) {
	return s.postFrom(id, text, from, mode, reply, use, expected, false, 0, false)
}

// postFrom posts a message. thread > 0 posts it in the topic of that
// message. Only an explicit openTopic starts a new thread.
func (s *Service) postFrom(id, text, from, mode string, reply *session.Quote, use []session.Invoke, expected []string, ownerConfirmed bool, thread int64, openTopic bool) (PostResult, error) {
	ss, err := s.channel(id)
	if err != nil {
		return PostResult{}, err
	}
	switch State(ss) {
	case StateArchived:
		return PostResult{}, errors.New("channel is archived")
	}
	if thread > 0 {
		if thread, err = topicRoot(ss, thread); err != nil {
			return PostResult{}, err
		}
	}
	targets, err := s.mentioned(ss, text)
	if err != nil {
		return PostResult{}, err
	}
	// A direct reply addresses the author, unless an explicit @ overrides
	// it. Only the recorded event can identify a current channel member.
	if len(targets) == 0 && reply != nil && reply.Seq > 0 {
		members := ss.Meta().Agents
		for e := range ss.Backward() {
			if e.Seq > reply.Seq {
				continue
			}
			if e.Seq == reply.Seq && e.Type == session.TypeAssistantMessage && slices.Contains(members, e.Agent) {
				targets = []string{e.Agent}
			}
			break
		}
	}
	if len(targets) == 0 {
		if thread > 0 {
			targets = s.topicRecipients(ss, thread)
		} else {
			targets = []string{Owner(ss)}
		}
	}
	if expected != nil && !slices.Equal(expected, targets) {
		return PostResult{}, errors.New("channel recipients changed; check the recipients and send again")
	}
	// a channel message is recorded as it is posted, so everyone in the
	// channel sees it at once, even while its agent is busy
	return s.postLogged(ss, id, text, from, mode, targets, reply, use, ownerConfirmed, thread, openTopic && thread == 0)
}

// queuePosition is where input stands in a's queue (0 = worked on next).
func queuePosition(a *agent.Agent, input string) int {
	pos := 0
	for i, q := range a.Queue() {
		if q.ID == input {
			pos = i
		}
	}
	if st, _ := a.Status(); st == agent.StatusRunning {
		pos++
	}
	return pos
}

// postLogged records a message as it is posted and gives it to each of
// targets as its own task: one message for several mentioned members
// (addressed to all of them), or a message in a topic, whose seq the
// topic's turns refer to.
func (s *Service) postLogged(ss *session.Session, id, text, from, mode string, targets []string, reply *session.Quote, use []session.Invoke, ownerConfirmed bool, thread int64, topic bool) (PostResult, error) {
	// recorded once, now: what the picks stand for is filled in first (for
	// the first member named; each sees the same message)
	if len(use) > 0 || strings.HasPrefix(text, "/") {
		r, err := agentloop.ResolveUse.Run(kernel.For(s.c, targets[0]), context.Background(), &agentloop.UseRequest{Agent: targets[0], Text: text, Use: use},
			func(_ context.Context, r *agentloop.UseRequest) (*agentloop.UseRequest, error) { return r, nil })
		if err != nil {
			return PostResult{}, err
		}
		if r != nil {
			text, use = r.Text, r.Use
		}
	}
	inputs := make(map[string]string, len(targets))
	hostOnly := 0
	for _, target := range targets {
		a, ok := s.agents.Get(target)
		if !ok {
			return PostResult{}, fmt.Errorf("channel member %q is not available", target)
		}
		if a.Spec().LocalAgent != "" && !ownerConfirmed {
			hostOnly++
		}
		inputs[target] = session.NewID("in")
	}
	// nothing to record when no one named can take it
	if hostOnly == len(targets) {
		return PostResult{}, errors.New("local CLI agents belong to the host owner only")
	}
	if State(ss) == StatePaused {
		_ = s.setState(ss, StateActive, from)
	}
	msg := session.UserMessage{Text: text, From: from, To: targets[0], Also: targets[1:], Reply: reply, Use: use, Inputs: inputs, Thread: thread, Topic: topic}
	ev, err := ss.Append(session.TypeUserMessage, "", msg)
	if err != nil {
		return PostResult{}, err
	}
	if topic {
		thread = ev.Seq
	}
	res := PostResult{Seq: ev.Seq, Thread: thread}
	var failures []error
	for _, target := range targets {
		a, ok := s.agents.Get(target)
		var err error
		if !ok {
			err = errors.New("member unavailable")
		} else if a.Spec().LocalAgent != "" && !ownerConfirmed {
			err = errors.New("local CLI agents belong to the host owner only")
		} else {
			_, err = a.Enqueue(agent.Input{ID: inputs[target], Session: id, Text: text, From: from, Logged: true, Reply: reply, Use: use, Mode: mode, OwnerConfirmed: ownerConfirmed, Thread: thread})
		}
		if err != nil {
			// The posted message already references this input. Close its
			// receipt even if it could not enter the agent's queue.
			_, _ = ss.Append(session.TypeNotice, target, map[string]string{"rejectedInput": inputs[target], "text": err.Error()})
			res.Failed = append(res.Failed, target)
			failures = append(failures, fmt.Errorf("%s: %w", target, err))
			continue
		}
		if len(res.Agents) == 0 {
			res.Agent, res.Input = target, inputs[target]
			res.Position = queuePosition(a, inputs[target])
		}
		res.Agents = append(res.Agents, target)
	}
	return res, errors.Join(failures...)
}

// HandOver moves ownership from the current owner to `to`, recording the
// note and file references, and queues the receiver to continue.
func (s *Service) HandOver(ctx context.Context, h Handover) (Handover, error) {
	// Only a tool call has a trusted originating turn.
	h.Thread = 0
	return s.handOver(ctx, h, "", false)
}

func (s *Service) handOver(ctx context.Context, h Handover, mode string, ownerConfirmed bool) (Handover, error) {
	ss, err := s.channel(h.Channel)
	if err != nil {
		return h, err
	}
	if State(ss) == StateArchived {
		return h, errors.New("channel is archived")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// in a topic, whoever works in it passes it on; the channel's task is the owner's
	from, thread := h.From, h.Thread
	owns := func() bool {
		if thread > 0 {
			return turnThread(ss, from) == thread
		}
		return Owner(ss) == from
	}
	if !owns() {
		return h, fmt.Errorf("only the current owner (%s) can hand over", Owner(ss))
	}
	if !slices.Contains(ss.Meta().Agents, h.To) {
		// Resolve the entire display name, then validate the canonical ID.
		id := s.memberHandles(ss)[strings.ToLower(strings.TrimSpace(h.To))]
		if id == "" {
			return h, fmt.Errorf("%s is not a unique member of this channel", h.To)
		}
		h.To = id
	}
	if h.To == h.From {
		return h, errors.New("cannot hand over to yourself")
	}
	h, err = HandoverCheck.Run(kernel.For(s.c, h.From), ctx, h, func(_ context.Context, x Handover) (Handover, error) { return x, nil })
	if err != nil {
		return h, err
	}
	if h.From != from || h.Thread != thread || !owns() || h.To == h.From || h.Channel != ss.ID() || !slices.Contains(ss.Meta().Agents, h.To) {
		return h, errors.New("invalid handover after check")
	}
	confirm := ChannelSettings(ss).HandoverConfirm
	reason := "this channel requires confirming handovers"
	if !confirm && repeatedHandover(ss, h) {
		// Internal coordination should not wake the person for a loop. Stop the
		// repeated exchange and let the current agent re-plan instead.
		return h, errors.New("repeated handover loop; agents must re-plan instead of handing the same task back")
	}
	if confirm {
		svc, ok := kernel.Lookup[*approval.Service](s.c, approval.ServiceKey)
		if !ok {
			return h, errors.New("handover needs confirmation but no approver is available")
		}
		// Do not hold the service lock while a person decides.
		s.mu.Unlock()
		d := svc.Authorize(ctx, ss, approval.Request{
			CallID: fmt.Sprintf("handover/%s/%d", ss.ID(), ss.LastSeq()), Session: ss.ID(), Agent: h.From,
			Tool: "handover", Category: "handover", Reason: reason,
			Summary: fmt.Sprintf("@%s → @%s · %s", h.From, h.To, h.Note),
		}, mode)
		if d.Outcome != approval.OutcomeAllowedOnce {
			msg := string(d.Outcome)
			if d.Message != "" {
				msg += ": " + d.Message
			}
			s.mu.Lock()
			return h, fmt.Errorf("handover not confirmed (%s)", msg)
		}
		s.mu.Lock()
		if !owns() {
			return h, fmt.Errorf("ownership changed while waiting for confirmation (now %s)", Owner(ss))
		}
		if State(ss) != StateActive {
			return h, errors.New("channel is no longer active")
		}
		if !slices.Contains(ss.Meta().Agents, h.To) {
			return h, fmt.Errorf("%s is no longer a member of this channel", h.To)
		}
	}
	receiverOwnerConfirmed := ownerConfirmed
	if recv, ok := s.agents.Get(h.To); ok && recv.Spec().LocalAgent != "" && !receiverOwnerConfirmed {
		// This request came from the current channel owner through the internal
		// handover tool. It is already inside the host-owned channel flow, so a
		// second person-confirmation gate would prevent local agents from
		// collaborating. Direct API and chat entry points still require the host
		// owner in their own authorization paths.
		receiverOwnerConfirmed = true
	}
	if h.Thread == 0 {
		if _, err := ss.Append(TypeHandover, h.From, h); err != nil {
			return h, err
		}
		if err := s.setOwner(ss, h.To, h.From, "handover"); err != nil {
			return h, err
		}
	}
	recv, ok := s.agents.Get(h.To)
	if !ok {
		return h, fmt.Errorf("agent %s not found", h.To)
	}
	fromName := h.From
	if a, ok := s.agents.Get(h.From); ok {
		fromName = a.Spec().Name
	}
	text := fmt.Sprintf(handoverPrefix+"%s handed this task to you. You are now the task owner.\n%s", fromName, h.Note)
	if h.Thread > 0 {
		text = fmt.Sprintf(handoverPrefix+"%s handed this topic's task to you. You now carry it on in this topic (the channel's owner stays as it is).\n%s", fromName, h.Note)
	}
	if len(h.Files) > 0 {
		text += "\nFiles: " + strings.Join(h.Files, ", ")
	}
	// Keep the originating turn's permission ceiling across the chain. The
	// agent loop also applies the receiver's own (possibly stricter) mode.
	// A handover made in a topic continues in it.
	in := agent.Input{Session: h.Channel, Text: text, From: fromName, Mode: mode, OwnerConfirmed: receiverOwnerConfirmed, Thread: h.Thread}
	if h.Thread == 0 {
		_, err = recv.Enqueue(in)
		return h, err
	}
	// Publish the transfer after the queue write and before the receiver
	// can claim it. A busy receiver need not start a turn to take over.
	var receiptErr error
	_, err = recv.EnqueueWithReceipt(in, func() {
		_, receiptErr = ss.Append(TypeHandover, h.From, h)
	})
	return h, errors.Join(err, receiptErr)
}

// Reassign lets a human change the owner (e.g. from the right panel).
func (s *Service) Reassign(id, to, by, note string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	prev := Owner(ss)
	// the previous owner's work here stops; what it does elsewhere does not
	if p, ok := s.agents.Get(prev); ok {
		p.StopIn(id)
	}
	if err := s.setOwner(ss, to, by, "reassigned"); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	a, ok := s.agents.Get(to)
	if !ok {
		return fmt.Errorf("agent %s not found", to)
	}
	text := "[reassigned] " + by + " assigned this task to you. Continue from the current state."
	if note != "" {
		text += "\n" + note
	}
	_, err = a.Enqueue(agent.Input{Session: id, Text: text, From: by})
	return err
}

// Stop halts the channel's work and pauses it: the owner's turn, any
// member working on a task given with @ here, and their queued inputs
// for this channel.
func (s *Service) Stop(id, by string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	ids := append([]string{Owner(ss)}, ss.Meta().Agents...)
	seen := map[string]bool{}
	for _, aid := range ids {
		if seen[aid] {
			continue
		}
		seen[aid] = true
		a, ok := s.agents.Get(aid)
		if !ok {
			continue
		}
		// a turn working in this channel (the owner's, or a member's @-task),
		// not what the same agent is doing in another conversation
		a.StopIn(id)
		for _, q := range a.Queue() {
			if q.Session == id {
				a.Cancel(q.ID)
			}
		}
	}
	return s.setState(ss, StatePaused, by)
}

// Resume reactivates a paused channel and nudges the owner to continue.
func (s *Service) Resume(id, by string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	if State(ss) != StatePaused {
		return nil
	}
	if err := s.setState(ss, StateActive, by); err != nil {
		return err
	}
	if a, ok := s.agents.Get(Owner(ss)); ok {
		_, err = a.Enqueue(agent.Input{Session: id, Text: "[resumed] Continue the task from where you stopped.", From: by})
	}
	return err
}

// Archive closes the channel to new messages.
func (s *Service) Archive(id, by string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	_ = s.Stop(id, by)
	return s.setState(ss, StateArchived, by)
}

// AddMember adds an agent to the channel.
func (s *Service) AddMember(id, agentID string) error {
	ss, err := s.channel(id)
	if err != nil {
		return err
	}
	if a, ok := s.agents.Get(agentID); !ok {
		return fmt.Errorf("unknown agent %q", agentID)
	} else if a.IsChat() || a.Spec().Primary {
		return fmt.Errorf("%q is a chat, not an agent; chats cannot join channels", agentID)
	} else if a.Spec().TeamID() != agent.TeamOf(ss.Meta().Team) {
		return fmt.Errorf("%s 在另一个团队，先把它移到这个频道所在的团队", a.Spec().Name)
	}
	return ss.UpdateMeta(func(m *session.Meta) {
		for _, x := range m.Agents {
			if x == agentID {
				return
			}
		}
		m.Agents = append(m.Agents, agentID)
	})
}

func (s *Service) setState(ss *session.Session, st, by string) error {
	_, err := ss.Append(TypeState, "", map[string]string{"state": st, "by": by})
	return err
}

// handoverTool lets the owner hand the task over.
func (s *Service) handoverTool() *tools.Tool {
	return &tools.Tool{
		Name: "handover",
		Description: "Hand the current channel task to another member agent when your part is done. " +
			"Only the current task owner can do this; in a topic, whoever works in it hands over that topic's task (the channel's owner stays). Include a concise note (what is done, what is next) and file paths of artifacts.",
		Params: tools.Schema(map[string]any{
			"to":    tools.Prop("string", "agent id or name of the receiving member"),
			"note":  tools.Prop("string", "handover note: what was done and what the receiver should do next"),
			"files": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "artifact file paths (references)"},
		}, "to", "note"),
		Category:     tools.CategoryNone,
		SessionKinds: []string{"channel"},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			if call.Session == nil || call.Session.Meta().Kind != "channel" {
				return tools.Errorf("handover is only available inside a channel"), nil
			}
			var args struct {
				To    string   `json:"to"`
				Note  string   `json:"note"`
				Files []string `json:"files"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("bad arguments: %v", err), nil
			}
			h, err := s.handOver(ctx, Handover{Channel: call.Session.ID(), Thread: call.Thread, From: call.Agent, To: args.To, Note: args.Note, Files: args.Files}, call.Mode, call.OwnerConfirmed)
			if err != nil {
				return tools.Errorf("handover failed: %v", err), nil
			}
			return tools.Result{Content: "Handed over to " + h.To + ".", Data: h, StopTurn: true}, nil
		},
	}
}

// Plugin is channel-local.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/channel-local",
	Inject:      []string{session.ServiceKey, agent.ServiceKey, tools.ServiceKey},
	Description: "Shared channels with a single task owner and explicit handover.",
	Apply: func(c *kernel.Context) error {
		s := &Service{c: c, sessions: kernel.Use[*session.Store](c, session.ServiceKey), agents: kernel.Use[*agent.Registry](c, agent.ServiceKey)}
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		reg.Register(c, s.handoverTool())
		reg.Register(c, s.waitTool())
		agentloop.TurnEnded.Listen(c, s.wakeWaiting)
		agentloop.Request.Use(c, s.channelContext)
		s.markDeleted()
		return c.Provide(ServiceKey, s)
	},
})
