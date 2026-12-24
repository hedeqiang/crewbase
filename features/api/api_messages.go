package api

import (
	"context"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/attachments"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// quote keeps a reply's quote short (an excerpt, one line).
func quote(q *session.Quote) *session.Quote {
	if q == nil || q.Seq <= 0 {
		return nil
	}
	t := strings.Join(strings.Fields(q.Text), " ")
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200]) + "…"
	}
	who := strings.TrimSpace(q.Who)
	if r := []rune(who); len(r) > 40 {
		who = string(r[:40])
	}
	return &session.Quote{Seq: q.Seq, Who: who, Text: t}
}

type sendBody struct {
	Remote             string   `json:"remote,omitempty"`
	AcceptanceCriteria []string `json:"acceptanceCriteria,omitempty"`
	Deliverables       []string `json:"deliverables,omitempty"`
	Text               string   `json:"text"`
	Model              string   `json:"model,omitempty"`      // provider/model[@effort]
	LocalAgent         string   `json:"localAgent,omitempty"` // codex | antigravity | claude-code
	Session            string   `json:"session,omitempty"`
	From               string   `json:"from,omitempty"`
	Front              bool     `json:"front,omitempty"`
	// Queue: wait for the running turn to end instead of joining it.
	Queue bool `json:"queue,omitempty"`
	// Reply: the message this one answers (回复), quoted.
	Reply *session.Quote `json:"reply,omitempty"`
	// Attachments returned by POST /api/agents/{id}/uploads.
	Attachments []struct {
		Path string `json:"path"`
		Name string `json:"name"`
	} `json:"attachments,omitempty"`
	// Use: skills, tool families and prompt templates picked with / (what
	// they stand for is filled in when the turn starts).
	Use []session.Invoke `json:"use,omitempty"`
}

// resendBody: POST /api/agents/{id}/resend. Seq is a user message to the
// agent; Text unset regenerates (that message and the ones after it are
// sent again as they were), Text set edits it (only it is sent, edited).
type resendBody struct {
	Recheck    bool    `json:"recheck,omitempty"` // Seq names the latest turn/end when true
	Remote     string  `json:"remote,omitempty"`
	Session    string  `json:"session"`
	Seq        int64   `json:"seq"`
	Text       *string `json:"text,omitempty"`
	Model      string  `json:"model,omitempty"`      // provider/model[@effort]
	LocalAgent string  `json:"localAgent,omitempty"` // codex | antigravity | claude-code
}

// validateSend checks a message body before it is queued.
func (h *handlers) validateSend(r *gateway.Request) error {
	var b sendBody
	if err := r.Decode(&b); err != nil {
		return err
	}
	if strings.TrimSpace(b.Text) == "" && len(b.Attachments) == 0 && len(b.Use) == 0 {
		return gateway.BadRequest("text is required")
	}
	if err := agentloop.ValidateChecks(b.AcceptanceCriteria, b.Deliverables); err != nil {
		return gateway.BadRequest("%v", err)
	}
	if _, err := session.CleanUse(b.Use); err != nil {
		return gateway.BadRequest("%v", err)
	}
	if len(b.Attachments) > attachments.MaxPerInput {
		return gateway.BadRequest("at most %d attachments per message", attachments.MaxPerInput)
	}
	if b.Model != "" {
		if _, err := llm.ParseRef(b.Model); err != nil {
			return gateway.BadRequest("%v", err)
		}
	}
	if b.LocalAgent != "" && b.Model != "" {
		return gateway.BadRequest("choose either a local agent or a model")
	}
	if !agent.ValidLocalAgent(b.LocalAgent) {
		return gateway.BadRequest("unknown local agent %q", b.LocalAgent)
	}
	return nil
}

// Bind only one-to-one messages. The sender name in the body is cosmetic.
func (h *handlers) personalAudience(a *agent.Agent, r *gateway.Request, sid string) string {
	if sid == "" {
		sid = a.Spec().Session
	}
	meta, err := h.sessions.Meta(sid)
	if err != nil || meta.Kind != "agent" || len(meta.Agents) != 1 || meta.Agents[0] != a.ID() || len(meta.SourceTeams) > 0 {
		return ""
	}
	owner := "owner"
	if acc, ok := kernel.Lookup[Access](h.c, "access"); ok {
		if id := acc.ChatOwner(r.DeviceID); id != "" {
			owner = id
		}
	} else if r.DeviceID != "" {
		return ""
	}
	return a.PersonalAudience("desktop", owner)
}

// reachable reports whether the caller may act in the conversation a body
// names. The gateway guard only covers the agent in the path.
func (h *handlers) reachable(r *gateway.Request, sid string) bool {
	acc, ok := kernel.Lookup[interface {
		SessionAccess(deviceID, id string, act bool) bool
	}](h.c, "access")
	return !ok || acc.SessionAccess(r.DeviceID, sid, true)
}

// sendMessage queues a message for an agent.
func (h *handlers) sendMessage(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b sendBody
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	in := agent.Input{AcceptanceCriteria: b.AcceptanceCriteria, Deliverables: b.Deliverables, Text: b.Text, From: b.From, Session: b.Session, Front: b.Front, Queue: b.Queue, Reply: quote(b.Reply), LocalAgent: b.LocalAgent, OwnerConfirmed: h.isHostOwner(r)}
	if (in.LocalAgent != "" || (a.Spec().LocalAgent != "" && b.Model == "")) && !in.OwnerConfirmed {
		return nil, &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "local CLI agents belong to the host owner only"}
	}
	sid := b.Session
	if sid == "" {
		sid = a.Spec().Session
	}
	if b.Remote == "" && h.ssh.Active(sid) {
		return nil, gateway.Conflict("this conversation is connected to SSH; reconnect or switch to local")
	}
	if b.Remote != "" {
		if _, _, ok := h.ssh.Target(a.ID(), sid, b.Remote); !ok || !r.LocalOwner() {
			return nil, gateway.Conflict("SSH workspace disconnected; reconnect or switch to local")
		}
		in.Remote = b.Remote
	}
	in.Personal = h.personalAudience(a, r, b.Session)
	in.Use, _ = session.CleanUse(b.Use)
	// a team member's messages carry their name, whatever the client says
	if who, ok := kernel.Lookup[Approver](h.c, "members"); ok && r.DeviceID != "" {
		in.From = who.SenderName(r.DeviceID)
	}
	for _, x := range b.Attachments {
		at, err := attachments.Resolve(a.Workspace(), x.Path, x.Name)
		if err != nil {
			return nil, gateway.BadRequest("%v", err)
		}
		in.Attachments = append(in.Attachments, at)
	}
	if b.Model != "" {
		ref, _ := llm.ParseRef(b.Model)
		in.Model = &ref
	}
	if in.Session != "" {
		ss, err := h.sessions.Get(in.Session)
		if err != nil || ss.Meta().Deleted || !contains(ss.Meta().Agents, a.ID()) || !h.reachable(r, in.Session) {
			return nil, gateway.NotFound()
		}
	}
	in, err = a.Enqueue(in)
	if err != nil {
		return nil, err
	}
	return in, nil
}

// validateResend checks a resend body.
func (h *handlers) validateResend(r *gateway.Request) error {
	var b resendBody
	if err := r.Decode(&b); err != nil {
		return err
	}
	if b.Session == "" || b.Seq <= 0 {
		return gateway.BadRequest("session and seq are required")
	}
	if b.Text != nil && strings.TrimSpace(*b.Text) == "" {
		return gateway.BadRequest("text is required")
	}
	if b.Model != "" {
		if _, err := llm.ParseRef(b.Model); err != nil {
			return gateway.BadRequest("%v", err)
		}
	}
	if b.LocalAgent != "" && b.Model != "" {
		return gateway.BadRequest("choose either a local agent or a model")
	}
	if !agent.ValidLocalAgent(b.LocalAgent) {
		return gateway.BadRequest("unknown local agent %q", b.LocalAgent)
	}
	return nil
}

// resend regenerates or edits and resends: history from a message on is
// taken back for the agent's model (history/rewind; the log keeps it) and
// the message is sent again, as it was or edited. One-to-one
// conversations only, while the agent is idle.
func (h *handlers) resend(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b resendBody
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	ss, err := h.sessions.Get(b.Session)
	if err != nil || ss.Meta().Deleted || !contains(ss.Meta().Agents, a.ID()) || !h.reachable(r, b.Session) {
		return nil, gateway.NotFound()
	}
	if ss.Meta().Kind != "agent" {
		return nil, gateway.BadRequest("regenerate and edit work in one-to-one conversations only")
	}
	owner := h.isHostOwner(r)
	if (b.LocalAgent != "" || (a.Spec().LocalAgent != "" && b.Model == "")) && !owner {
		return nil, &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "local CLI agents belong to the host owner only"}
	}
	if b.Remote == "" && h.ssh.Active(b.Session) {
		return nil, gateway.Conflict("this conversation is connected to SSH")
	}
	// The agent stays idle from the check to the rewind: a message that
	// arrives in between waits in the queue and runs after it. Otherwise it
	// could be answered first and then taken back by the rewind, hidden from
	// the model though the person saw the answer.
	var res any
	if !a.WhileIdle(func() { res, err = h.rewindAndResend(a, r, ss, b, owner) }) {
		if a.Paused() {
			// waiting does not help here: say what does
			return nil, gateway.Conflict("the agent is paused; resume it first")
		}
		return nil, gateway.Conflict("the agent is busy; wait until it is idle")
	}
	return res, err
}

func (h *handlers) rewindAndResend(a *agent.Agent, r *gateway.Request, ss *session.Session, b resendBody, owner bool) (any, error) {
	if b.Recheck {
		return h.recheck(a, r, ss, b)
	}
	events := ss.Events()
	if b.Seq <= session.CompactedUpto(events, a.ID()) {
		return nil, gateway.Conflict("that part of the conversation was compacted into a summary and cannot be resent")
	}
	mine := func(e session.Event) (session.UserMessage, bool) {
		var m session.UserMessage
		if e.Type != session.TypeUserMessage || e.Decode(&m) != nil || (m.To != "" && m.To != a.ID()) {
			return m, false
		}
		return m, true
	}
	// Before checks were stored on messages, their original queue events
	// held the task contract. Recover only constraints, never grants.
	var queued map[string]agent.Input
	recoverChecks := func(m *session.UserMessage) bool {
		if m.ChecksKnown || len(m.AcceptanceCriteria)+len(m.Deliverables) > 0 {
			return true
		}
		if m.InputID == "" {
			return false
		}
		if queued == nil {
			queued = make(map[string]agent.Input)
			for _, e := range events {
				if e.Type != session.TypeInputQueued || e.Agent != a.ID() {
					continue
				}
				var in agent.Input
				if e.Decode(&in) == nil && in.Session == ss.ID() && in.Agent == a.ID() {
					queued[in.ID] = in
				}
			}
		}
		in, ok := queued[m.InputID]
		if ok {
			m.AcceptanceCriteria, m.Deliverables, m.Mode = in.AcceptanceCriteria, in.Deliverables, in.Mode
		}
		return ok
	}
	var ins []agent.Input
	found := false
	for _, e := range session.Visible(events, a.ID()) {
		if e.Seq < b.Seq {
			continue
		}
		// Rewinding a chat cannot rewind deliveries. Don't discard the
		// receipt and ask a model to carry out the same operation again.
		if e.Agent == a.ID() && e.Type == session.TypeToolResult {
			var result session.ToolResultData
			if e.Decode(&result) == nil && !result.Denied && !result.Parked {
				switch result.Category {
				case tools.CategoryPublish, tools.CategoryPayment, tools.CategoryPush, tools.CategorySpend:
					return nil, gateway.Conflict("此轮已有外部操作，请先核对结果，再用新消息补充要求。")
				}
			}
		}
		if b.Text != nil && found {
			continue
		}
		m, ok := mine(e)
		if e.Seq == b.Seq {
			if !ok {
				break
			}
			found = true
		}
		if !ok {
			continue
		}
		if m.Remote != b.Remote {
			return nil, gateway.Conflict("original message belongs to a different workspace")
		}
		if b.Remote != "" {
			if _, _, ok := h.ssh.Target(a.ID(), b.Session, b.Remote); !ok || !r.LocalOwner() {
				return nil, gateway.Conflict("SSH workspace disconnected")
			}
		}
		if m.Recheck {
			return nil, gateway.Conflict("补验操作不能重新执行，请先核对结果。")
		}
		if !recoverChecks(&m) {
			return nil, gateway.Conflict("原消息缺少可恢复的验收记录，请用新消息明确要求。")
		}
		if err := agent.CheckRequirements(m.AcceptanceCriteria, m.Deliverables); err != nil {
			return nil, gateway.BadRequest("%v", err)
		}
		// Resolve picked instructions again under current access rules.
		use, err := session.CleanUse(m.Use)
		if err != nil {
			return nil, gateway.BadRequest("%v", err)
		}
		ins = append(ins, agent.Input{
			Remote: b.Remote, Text: m.Text, From: m.From, Attachments: m.Attachments, Use: use, Reply: m.Reply,
			AcceptanceCriteria: m.AcceptanceCriteria, Deliverables: m.Deliverables, Mode: m.Mode,
		})
	}
	if !found {
		return nil, gateway.BadRequest("seq is not a message to this agent that it still sees")
	}
	// Whoever resends is who the answers are for: a regenerated message is
	// bound to their personal audience like a sent or an edited one. Left
	// unbound, the second answer would lose the person's private notes.
	personal := h.personalAudience(a, r, b.Session)
	for i := range ins {
		ins[i].Personal = personal
	}
	reason := session.RewindRegenerate
	if b.Text != nil {
		reason = session.RewindEdit
		ins[0].Text = *b.Text
		if who, ok := kernel.Lookup[Approver](h.c, "members"); ok && r.DeviceID != "" {
			ins[0].From = who.SenderName(r.DeviceID)
		}
	}
	var ref *llm.ModelRef
	if b.Model != "" {
		x, _ := llm.ParseRef(b.Model)
		ref = &x
	}
	rw, err := ss.Append(session.TypeRewind, a.ID(), session.RewindData{From: b.Seq, Reason: reason})
	if err != nil {
		return nil, err
	}
	out := make([]agent.Input, 0, len(ins))
	for _, in := range ins {
		in.Session, in.Model, in.LocalAgent, in.OwnerConfirmed = ss.ID(), ref, b.LocalAgent, owner
		q, err := a.Enqueue(in)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return map[string]any{"rewind": rw.Seq, "from": b.Seq, "reason": reason, "inputs": out}, nil
}
