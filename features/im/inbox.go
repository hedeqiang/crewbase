package im

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// Receipts live with their thread bindings. A nonempty Input links a
// reservation to the durable queue in case of a crash during acceptance.
type receipt struct {
	Message string `json:"message"`
	Input   string `json:"input,omitempty"`
}

const maxReceiptsPerBinding = 256

// claimMessage suppresses concurrent deliveries before downloading any
// media. Only successfully queued messages survive releaseMessage.
func (g *Gateway) claimMessage(in Inbound) bool {
	if in.MessageID == "" {
		return true
	}
	key := bkey(in.Chat, in.MessageID)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inflight[key] || g.received[key] != nil {
		return false
	}
	g.inflight[key] = true
	return true
}

func (g *Gateway) releaseMessage(in Inbound) {
	g.mu.Lock()
	delete(g.inflight, bkey(in.Chat, in.MessageID))
	g.mu.Unlock()
}

func (g *Gateway) restoreReceipts(b *binding, rs []receipt) {
	for _, r := range rs {
		if r.Input != "" {
			// If the input was logged but we died before clearing the reservation,
			// session recovery already owns it. Otherwise a redelivery may retry.
			st, ok := kernel.Lookup[*session.Store](g.c, session.ServiceKey)
			if ok {
				if ss, err := st.Get(b.session); err == nil {
					found := false
					for ev := range ss.All() {
						var in agent.Input
						if ev.Type == session.TypeInputQueued && ev.Decode(&in) == nil && in.ID == r.Input {
							found = true
							break
						}
					}
					if !found {
						continue
					}
					r.Input = ""
				}
			}
		}
		b.receipts = append(b.receipts, r)
		g.received[bkey(b.chat, r.Message)] = b
	}
}

// The reservation and thread mapping must reach disk before the session
// input, or a crash can turn a redelivery into a second model invocation.
func (g *Gateway) enqueue(a *agent.Agent, b *binding, msg string, in agent.Input, ack func()) error {
	if err := g.c.Context().Err(); err != nil {
		return err
	}
	reg := kernel.Use[*agent.Registry](g.c, agent.ServiceKey)
	in.Scope = reg.ConversationScope(a.ID(), b.session)
	if in.Scope == "" {
		return errors.New("IM conversation unavailable")
	}
	// marked before queueing: a quick turn may end before Enqueue returns
	g.mu.Lock()
	g.markInflightLocked(b, in.ID)
	g.mu.Unlock()
	if msg == "" {
		_, err := a.EnqueueWithReceipt(in, ack)
		if err != nil {
			g.settle(b.id, in.ID)
		}
		return err
	}
	key := bkey(b.chat, msg)
	g.mu.Lock()
	if g.byID[b.id] != b {
		g.mu.Unlock()
		return errors.New("IM binding expired")
	}
	b.receipts = append(b.receipts, receipt{Message: msg, Input: in.ID})
	g.received[key] = b
	g.mu.Unlock()
	err := g.saveBindings()
	if err == nil {
		err = g.c.Context().Err()
	}
	if err == nil {
		_, err = a.EnqueueWithReceipt(in, ack)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, r := range b.receipts {
		if r.Input != in.ID {
			continue
		}
		if err != nil {
			delete(g.received, key)
			b.receipts = slices.Delete(b.receipts, i, i+1)
			delete(b.inflight, in.ID)
		} else {
			b.receipts[i].Input = ""
		}
		break
	}
	g.trimReceipts(b)
	g.saveSoon()
	return err
}

// Caller holds g.mu.
func (g *Gateway) trimReceipts(b *binding) {
	for len(b.receipts) > maxReceiptsPerBinding && b.receipts[0].Input == "" {
		delete(g.received, bkey(b.chat, b.receipts[0].Message))
		b.receipts = b.receipts[1:]
	}
}

// AllowsInput is the last check before a tool, including after approval.
func (g *Gateway) AllowsInput(in agent.Input) bool {
	return g.authorizedBinding(in) != nil
}

// AuthorizeInput rechecks the platform identity and original route after a
// queue delay or restart. A running turn is cancelled on gateway disposal.
func (g *Gateway) AuthorizeInput(in agent.Input) (context.Context, bool) {
	if g.authorizedBinding(in) == nil {
		return nil, false
	}
	if g.cfg.RelayReplies {
		g.noteChatInput(in.ID) // restored inputs lost the in-memory chat marker
	}
	return g.c.Context(), true
}

func (g *Gateway) parseTag(tag string) (bindingID, msgID string, ok bool) {
	rest, ok := strings.CutPrefix(tag, "im:"+g.name+":")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, ":")
}

func (g *Gateway) authorizedBinding(in agent.Input) *binding {
	id, msg, valid := g.parseTag(in.Tag)
	if !valid || g.c.Context().Err() != nil || in.Scope == "" {
		return nil
	}
	g.mu.Lock()
	b := g.byID[id]
	g.mu.Unlock()
	if b == nil || b.agent != in.Agent || b.session != in.Session || !g.allowsChat(b.chat) ||
		!g.member(b.chat, in.SenderID) || b.owner != g.owner(Inbound{User: User{ID: in.SenderID}}) {
		return nil
	}
	reg, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok || reg.ConversationScope(in.Agent, in.Session) != in.Scope {
		return nil
	}
	a, ok := reg.Get(in.Agent)
	if !ok {
		return nil
	}
	if g.cfg.BriefOnly {
		if !a.Spec().Primary || !g.primaryGroup(b.chat, in.SenderID) || in.Personal != "" || in.Mode != agent.ModeReadOnly || len(in.Attachments) > 0 || b.listen != "" || (g.cfg.Team != "" && agent.TeamOf(g.cfg.Team) != a.Spec().TeamID()) {
			return nil
		}
	} else if a.Spec().Primary {
		if g.linkedAssistant(b.chat, in.SenderID) != a || in.Personal != g.dmKey(a, b.chat, in.SenderID) {
			return nil
		}
	} else if !g.allowsGroup(b.chat) || !g.reachable(a) || !g.cfg.ChatAgents[b.chat].Allows(a.ID()) {
		return nil
	}
	if b.listen != "" && b.listen == msg {
		if g.cfg.Listen == nil || g.cfg.Channel != b.chat || in.Mode != agent.ModeReadOnly {
			return nil
		}
		if listener, found := g.findAgent(g.cfg.Listen.Agent); !found || listener != a {
			return nil
		}
	}
	return b
}

// A parked review may outlive its turn. Use the original queue entry,
// even if a different user has since spoken in the same thread.
func (g *Gateway) reviewInOriginalRoom(ss *session.Session, agentID, origin string) bool {
	b, _ := g.originReview(ss, agentID, origin)
	return b != nil
}

func (g *Gateway) originReview(ss *session.Session, agentID, origin string) (*binding, string) {
	if origin == "" || g.cfg.Channel == "" || g.cfg.NotifyTarget == "private" || g.cfg.NotifyTarget == "off" {
		return nil, ""
	}
	for ev := range ss.Backward() {
		if ev.Agent != agentID || ev.Type != session.TypeInputQueued {
			continue
		}
		var in agent.Input
		if ev.Decode(&in) == nil && in.ID == origin {
			b := g.authorizedBinding(in)
			if b != nil && b.agent == agentID && b.session == ss.ID() && b.chat == g.cfg.Channel {
				_, msgID, _ := g.parseTag(in.Tag)
				return b, msgID
			}
			return nil, ""
		}
	}
	return nil, ""
}
