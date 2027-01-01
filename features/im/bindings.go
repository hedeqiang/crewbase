package im

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

type threadKey struct{ chat, owner, message string }

type binding struct {
	owner    string
	receipts []receipt // guarded by Gateway.mu
	id       string
	agent    string
	session  string
	chat     string
	anchor   string
	listen   string // listened-in message id: its thread is bound only once the agent replies
	// dm: the one conversation of a user with an agent in a direct chat.
	// Each reply goes under the message it answers, not the first DM.
	dm      bool
	private bool // one-to-one chat, even when replying to a specific message in DM
	// keys: the thread keys routed here, oldest first (guarded by Gateway.mu)
	keys []threadKey
	// inflight: inputs queued from here whose turn has not ended, by when
	// they were queued (guarded by Gateway.mu, not saved)
	inflight map[string]time.Time
}

// maxInflight is how long a queued input keeps its conversation from being
// evicted when its turn's end is never seen (an input absorbed by another).
const maxInflight = 6 * time.Hour

// threadFor is the thread a reply to message msg goes into.
func (b *binding) threadFor(msg string) string {
	if b.dm && msg != "" {
		return msg
	}
	return b.anchor
}

type savedBinding struct {
	Owner    string    `json:"owner,omitempty"`
	Receipts []receipt `json:"receipts,omitempty"`
	ID       string    `json:"id"`
	Agent    string    `json:"agent"`
	Session  string    `json:"session"`
	Chat     string    `json:"chat"`
	Anchor   string    `json:"anchor,omitempty"`
	Msgs     []string  `json:"msgs"`
	Listen   string    `json:"listen,omitempty"`
	DM       bool      `json:"dm,omitempty"`
	Private  bool      `json:"private,omitempty"`
}

func (g *Gateway) statePath() string {
	if g.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(g.cfg.StateDir, "im-"+safeFile(g.name)+"-threads.json")
}

func safeFile(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

func (g *Gateway) loadBindings() {
	p := g.statePath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var list []savedBinding
	if json.Unmarshal(b, &list) != nil {
		return
	}
	for _, x := range list {
		bd := &binding{owner: x.Owner, id: x.ID, agent: x.Agent, session: x.Session, chat: x.Chat, anchor: x.Anchor, listen: x.Listen, dm: x.DM, private: x.Private || x.DM}
		g.restoreReceipts(bd, x.Receipts)
		g.byID[bd.id] = bd
		g.order = append(g.order, bd.id)
		for _, m := range x.Msgs {
			k := threadKey{x.Chat, x.Owner, m}
			g.bindings[k] = bd
			bd.keys = append(bd.keys, k)
			if strings.HasPrefix(m, "dm:") {
				bd.dm = true // saved before the flag existed
				bd.private = true
			}
		}
		if !bd.private && bd.session != "" {
			if st, ok := kernel.Lookup[*session.Store](g.c, session.ServiceKey); ok {
				if meta, err := st.Meta(bd.session); err == nil && meta.IMChatType == "private" {
					bd.private = true
				}
			}
		}
		bd.trimKeysLocked(g.bindings)
	}
}

// saveSoon writes the bindings at most every two seconds. Caller holds g.mu.
func (g *Gateway) saveSoon() {
	if g.statePath() == "" || g.savePending {
		return
	}
	g.savePending = true
	// Dispose waits for this writer. A timer outside the plugin lifetime
	// could overwrite the next gateway's newer snapshot after a reload.
	g.c.Go(func(ctx context.Context) {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return // final flush runs after all handlers exit
		case <-timer.C:
			g.flushBindings()
		}
	})
}

func (g *Gateway) flushBindings() {
	g.mu.Lock()
	g.savePending = false
	g.mu.Unlock()
	if err := g.saveBindings(); err != nil {
		g.log.Warn("saving IM bindings", "err", err)
	}
}

func (g *Gateway) saveBindings() error {
	p := g.statePath()
	if p == "" {
		return nil
	}
	// Serialize snapshots as well as writes: a delayed timer must not
	// overwrite a newer receipt with an earlier snapshot.
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	g.mu.Lock()
	list := make([]savedBinding, 0, len(g.order))
	for _, id := range g.order {
		b := g.byID[id]
		if b == nil {
			continue
		}
		msgs := make([]string, 0, len(b.keys))
		for _, k := range b.keys {
			if g.bindings[k] == b {
				msgs = append(msgs, k.message)
			}
		}
		list = append(list, savedBinding{Owner: b.owner, ID: b.id, Agent: b.agent, Session: b.session, Chat: b.chat, Anchor: b.anchor, Msgs: msgs, Listen: b.listen, DM: b.dm, Private: b.private, Receipts: slices.Clone(b.receipts)})
	}
	g.mu.Unlock()
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(p, data, 0600)
}

// maxBindings bounds the conversations kept; the least recently used one
// goes first. maxBindingKeys bounds the messages that route into one (a
// direct chat gains one or two with every message).
const (
	maxBindings    = 1000
	maxBindingKeys = 256
)

func bkey(chat, msg string) string { return chat + "\x00" + msg }

func (g *Gateway) bind(b *binding, chat string, msgIDs ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.byID[b.id]; !ok {
		g.byID[b.id] = b
		g.order = append(g.order, b.id)
		if len(g.order) > maxBindings {
			g.evictLocked()
		}
	} else if i := slices.Index(g.order, b.id); i >= 0 && i < len(g.order)-1 {
		// used again: it is the most recent now, not the next to go
		g.order = append(slices.Delete(g.order, i, i+1), b.id)
	}
	for _, id := range msgIDs {
		if id == "" {
			continue
		}
		k := threadKey{chat, b.owner, id}
		if g.bindings[k] != b {
			g.bindings[k] = b
			b.keys = append(b.keys, k)
		}
	}
	b.trimKeysLocked(g.bindings)
	g.saveSoon()
}

// evictLocked forgets the least recently used conversation that owes no
// reply: dropping one with a turn in flight would lose that reply. When
// every one is busy the count may run over, up to twice the bound.
func (g *Gateway) evictLocked() {
	now := g.now()
	i := slices.IndexFunc(g.order, func(id string) bool { b := g.byID[id]; return b == nil || !b.busy(now) })
	if i < 0 {
		if len(g.order) <= 2*maxBindings {
			return
		}
		i = 0
	}
	prev := g.byID[g.order[i]]
	g.order = slices.Delete(g.order, i, i+1)
	if prev == nil {
		return
	}
	for _, r := range prev.receipts {
		delete(g.received, bkey(prev.chat, r.Message))
	}
	delete(g.byID, prev.id)
	for _, k := range prev.keys {
		if g.bindings[k] == prev {
			delete(g.bindings, k)
		}
	}
}

// busy: a message to b is queued or being answered. Caller holds Gateway.mu.
func (b *binding) busy(now time.Time) bool {
	for id, at := range b.inflight {
		if now.Sub(at) < maxInflight {
			return true
		}
		delete(b.inflight, id)
	}
	return false
}

// settle notes that input id, queued from binding bid, has had its turn.
func (g *Gateway) settle(bid, id string) {
	g.mu.Lock()
	if b := g.byID[bid]; b != nil {
		delete(b.inflight, id)
	}
	g.mu.Unlock()
}

// Caller holds g.mu.
func (g *Gateway) markInflightLocked(b *binding, id string) {
	if b.inflight == nil {
		b.inflight = map[string]time.Time{}
	}
	b.inflight[id] = g.now()
}

// trimKeysLocked forgets b's oldest message keys beyond maxBindingKeys,
// keeping the ones that name the conversation itself (its anchor and a
// direct chat's "dm:" key). Caller holds Gateway.mu.
func (b *binding) trimKeysLocked(m map[threadKey]*binding) {
	for len(b.keys) > maxBindingKeys {
		i := slices.IndexFunc(b.keys, func(k threadKey) bool {
			return k.message != b.anchor && !strings.HasPrefix(k.message, "dm:") && !strings.HasPrefix(k.message, "omt_")
		})
		if i < 0 {
			return
		}
		if k := b.keys[i]; m[k] == b {
			delete(m, k)
		}
		b.keys = slices.Delete(b.keys, i, i+1)
	}
}

func (g *Gateway) owner(in Inbound) string {
	if g.provider == "feishu" {
		return in.User.ID
	}
	return ""
}

func (g *Gateway) lookupBinding(in Inbound, msg string) *binding {
	if msg == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.bindings[threadKey{in.Chat, g.owner(in), msg}]
	if b != nil && g.byID[b.id] == nil {
		return nil
	}
	return b
}

// Bound reports whether a reply to message msg in chat reaches a
// conversation. A relayed reply is bound once the platform has answered
// with its id, a moment after it shows up in the chat.
func (g *Gateway) Bound(chat, msg string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key := range g.bindings {
		if key.chat == chat && key.message == msg {
			return true
		}
	}
	return false
}
