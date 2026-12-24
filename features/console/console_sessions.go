package console

import (
	"context"
	"sort"
	"strconv"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// sessionAccess is the `access` service (teams) as the console sees it.
type sessionAccess interface {
	Session(deviceID, id string) bool
}

// visibleTo is what the caller may see (teams; everything without them).
func (h *handlers) visibleTo(r *gateway.Request) func(string) bool {
	if acc, ok := kernel.Lookup[sessionAccess](h.c, "access"); ok {
		return func(id string) bool { return acc.Session(r.DeviceID, id) }
	}
	return func(string) bool { return true }
}

// compactor is the compaction service, or a conflict when it is off.
func (h *handlers) compactor() (*compaction.Service, error) {
	cs, ok := kernel.Lookup[*compaction.Service](h.c, agentloop.CompactionKey)
	if !ok {
		return nil, gateway.Conflict("compaction is not enabled")
	}
	return cs, nil
}

// search finds sessions by their text.
func (h *handlers) search(ctx context.Context, r *gateway.Request) (any, error) {
	q := r.HTTP.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	var ids []string
	for _, m := range h.sessions.List() {
		if !m.Deleted {
			ids = append(ids, m.ID)
		}
	}
	hits, err := searchSessions(ctx, h.sessions, ids, q.Get("q"), h.visibleTo(r), limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"hits": hits}, nil
}

// sessionSummaries is the session list, newest first.
func (h *handlers) sessionSummaries(ctx context.Context, r *gateway.Request) (any, error) {
	out := []SessionSummary{}
	visible := h.visibleTo(r)
	for _, m := range h.sessions.List() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if m.Deleted || !visible(m.ID) {
			continue
		}
		if sum, ok := h.summaries.of(h.sessions, m); ok {
			out = append(out, sum)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return map[string]any{"sessions": out}, nil
}

// markSessionRead records the last event seen in a session.
func (h *handlers) markSessionRead(_ context.Context, r *gateway.Request) (any, error) {
	ss, err := h.sessions.Get(r.Params["id"])
	if err != nil {
		return nil, gateway.NotFound()
	}
	var b struct {
		Seq int64 `json:"seq"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	if b.Seq <= 0 {
		b.Seq = ss.LastSeq()
	}
	return map[string]int64{"read": markRead(ss, b.Seq)}, nil
}

// agentContext is the context breakdown of an agent's conversation.
func (h *handlers) agentContext(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	cs, err := h.compactor()
	if err != nil {
		return nil, err
	}
	sid := r.HTTP.URL.Query().Get("session")
	if sid != "" {
		if m, err := h.sessions.Meta(sid); err != nil || m.Deleted || !h.visibleTo(r)(sid) {
			return nil, gateway.NotFound()
		}
	}
	return cs.Usage(a.ID(), sid)
}

// contextItem is one block of the context map: its content, redacted and capped.
func (h *handlers) contextItem(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	cs, err := h.compactor()
	if err != nil {
		return nil, err
	}
	q := r.HTTP.URL.Query()
	if q.Get("id") == "" {
		return nil, gateway.BadRequest("id is required")
	}
	it, err := cs.Item(a.ID(), q.Get("session"), q.Get("id"))
	if err != nil {
		return nil, &gateway.Error{Status: 404, Code: "not_found", Message: err.Error()}
	}
	return it, nil
}

// compactNow compacts an agent's conversation now.
func (h *handlers) compactNow(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	cs, err := h.compactor()
	if err != nil {
		return nil, err
	}
	var b struct {
		Session string `json:"session"`
	}
	_ = r.Decode(&b)
	res, err := cs.CompactNow(context.WithoutCancel(ctx), a.ID(), b.Session)
	if err != nil {
		return nil, gateway.Conflict("%v", err)
	}
	return res, nil
}

// newConversation starts a new conversation for an agent.
func (h *handlers) newConversation(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if cs, ok := kernel.Lookup[*compaction.Service](h.c, agentloop.CompactionKey); ok {
		ss, err := cs.NewConversation(a)
		if err != nil {
			return nil, err
		}
		return ss.Meta(), nil
	}
	sp := a.Spec()
	ss, err := h.sessions.Create(session.Meta{Kind: "agent", Title: sp.Name, Agents: []string{sp.ID}, Folder: sp.Folder})
	if err != nil {
		return nil, err
	}
	if err := a.SetSession(ss.ID()); err != nil {
		return nil, err
	}
	return ss.Meta(), nil
}
