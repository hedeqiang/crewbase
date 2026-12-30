package api

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// listSessions lists the live sessions the caller may see.
func (h *handlers) listSessions(_ context.Context, r *gateway.Request) (any, error) {
	list := h.sessions.List()
	live := list[:0:0]
	for _, m := range list {
		if !m.Deleted {
			live = append(live, m)
		}
	}
	list = live
	if acc, ok := kernel.Lookup[Access](h.c, "access"); ok {
		out := list[:0:0]
		for _, m := range list {
			if acc.Session(r.DeviceID, m.ID) {
				out = append(out, m)
			}
		}
		list = out
	}
	return map[string]any{"sessions": list}, nil
}

// validateSessionEvents checks the since query parameter.
func (h *handlers) validateSessionEvents(r *gateway.Request) error {
	if s := r.HTTP.URL.Query().Get("since"); s != "" {
		if _, err := strconv.ParseInt(s, 10, 64); err != nil {
			return gateway.BadRequest("since must be an integer")
		}
	}
	return nil
}

// sessionEvents returns a session's meta and its events after since.
func (h *handlers) sessionEvents(_ context.Context, r *gateway.Request) (any, error) {
	ss, err := h.sessions.Get(r.Params["id"])
	if err != nil || ss.Meta().Deleted {
		return nil, gateway.NotFound()
	}
	since, _ := strconv.ParseInt(r.HTTP.URL.Query().Get("since"), 10, 64)
	evs := ss.Since(since)
	if r.Device != "desktop" || r.DeviceID != "" {
		evs = slices.DeleteFunc(evs, approval.DesktopEvent)
	}
	if evs == nil {
		evs = []session.Event{}
	}
	return map[string]any{"meta": ss.Meta(), "events": evs}, nil
}

func (h *handlers) clearSession(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		Session string `json:"session"`
	}
	if err := r.Decode(&b); err != nil || b.Session == "" {
		return nil, gateway.BadRequest("session is required")
	}
	if a.Spec().Session != b.Session || !h.reachable(r, b.Session) {
		return nil, gateway.NotFound()
	}
	ss, err := a.ClearConversation(b.Session)
	switch {
	case errors.Is(err, agent.ErrConversationBusy):
		return nil, &gateway.Error{Status: 409, Code: "conversation_busy", Message: err.Error()}
	case errors.Is(err, agent.ErrConversationChanged):
		return nil, gateway.Conflict("%v", err)
	case err != nil:
		return nil, err
	}
	h.ssh.CloseMatching(a.ID(), b.Session)
	return ss.Meta(), nil
}

// forkSession copies a session up to a seq into a new one.
func (h *handlers) forkSession(_ context.Context, r *gateway.Request) (any, error) {
	srcID := r.Params["id"]
	if acc, ok := kernel.Lookup[Access](h.c, "access"); ok && !acc.Session(r.DeviceID, srcID) {
		return nil, gateway.NotFound()
	}
	var b struct {
		Seq   int64  `json:"seq"`
		Title string `json:"title"`
	}
	if len(r.Body) > 0 {
		if err := r.Decode(&b); err != nil {
			return nil, gateway.BadRequest("%v", err)
		}
	}
	src, err := h.sessions.Get(srcID)
	if err != nil {
		return nil, gateway.NotFound()
	}
	title := strings.TrimSpace(b.Title)
	if r := []rune(title); len(r) > 80 {
		title = string(r[:80]) + "…"
	}
	forked, err := h.sessions.Fork(src, b.Seq, session.Meta{Title: title, Topic: title})
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	return map[string]any{"meta": forked.Meta()}, nil
}

// deleteSession retires a branch or a dedicated external conversation.
// The IM gateway starts a fresh session when a binding points at a deleted
// log. Keep the binding for routing and duplicate message detection.
func (h *handlers) deleteSession(_ context.Context, r *gateway.Request) (any, error) {
	id := r.Params["id"]
	if acc, ok := kernel.Lookup[Access](h.c, "access"); ok && !acc.Session(r.DeviceID, id) {
		return nil, gateway.NotFound()
	}
	ss, err := h.sessions.Get(id)
	if err != nil {
		return nil, gateway.NotFound()
	}
	m := ss.Meta()
	if m.Kind == "im" && !m.IsBranch() {
		if r.Device != "desktop" {
			return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "external conversations can only be deleted on desktop"}
		}
		if !m.Deleted {
			if err := ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true }); err != nil {
				return nil, err
			}
			h.sessions.ReparentBranches(id, "")
		}
	} else if err := h.sessions.DeleteFork(id); err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	h.ssh.CloseMatching("", id)
	// Nobody can read or stop a deleted conversation: end the work in it,
	// or the agent goes on acting there and keeps its other chats waiting.
	for _, a := range h.agents.List() {
		for _, in := range a.Queue() {
			if in.Session == id {
				a.Cancel(in.ID)
			}
		}
		a.StopIn(id)
	}
	return map[string]any{"ok": true}, nil
}
