package im

import (
	"errors"
	"slices"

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
	if msg == "" {
		_, err := a.EnqueueWithReceipt(in, ack)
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
