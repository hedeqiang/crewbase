package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/sshwork"
)

func (h *handlers) sshWorkspace(ctx context.Context, r *gateway.Request) (any, error) {
	if !r.LocalOwner() {
		return nil, gateway.NotFound()
	}
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		Session  string         `json:"session"`
		Terminal string         `json:"terminal"`
		Tab      string         `json:"tab"`
		Draft    *sshwork.Draft `json:"draft"`
		sshwork.Target
		Credentials sshwork.Credentials `json:"credentials"`
		sshwork.Request
	}
	if err = r.Decode(&b); err != nil {
		return nil, err
	}
	ss, err := h.sessions.Get(b.Session)
	if err != nil || ss.Meta().Deleted || a.IsChat() || ss.Meta().Kind != "agent" || !contains(ss.Meta().Agents, a.ID()) {
		return nil, gateway.NotFound()
	}
	if (b.Action == "connect" || b.Action == "root" || b.Action == "disconnect") && !a.Idle() {
		return nil, gateway.Conflict("wait for the agent to finish before switching workspaces")
	}
	var result any
	switch b.Action {
	case "terminals", "stop-terminal":
		pool, _, err := h.ssh.Terminals(a.ID(), b.Session, b.ID, "")
		if err != nil {
			return nil, gateway.Conflict("%v", err)
		}
		if b.Action == "stop-terminal" {
			if !sshwork.ValidTerminal(b.Terminal) {
				return nil, gateway.BadRequest("invalid terminal")
			}
			if err := h.ssh.StopTerminal(ctx, a.ID(), b.Session, b.ID, b.Terminal); err != nil {
				return nil, gateway.Conflict("%v", err)
			}
		}
		return pool.Live(), nil
	case "get-draft", "set-draft":
		result, err = h.ssh.EditorDraft(a.ID(), b.Session, b.ID, b.Tab, b.Action == "set-draft", b.Draft)
	case "forget":
		result, err = true, h.ssh.Forget(b.Target)
	case "current":
		return h.ssh.Current(a.ID(), b.Session), nil
	case "connect":
		result, err = h.ssh.Connect(ctx, a.ID(), b.Session, b.Target, b.Credentials)
		var host *sshwork.UnverifiedHost
		if errors.As(err, &host) {
			return host, nil
		}
	case "root":
		result, err = h.ssh.ChangeRoot(ctx, a.ID(), b.Session, b.ID, b.Dir)
	case "disconnect":
		h.ssh.Disconnect(a.ID(), b.Session, b.ID)
		return true, nil
	case "list", "read", "write", "exec":
		result, err = h.ssh.Do(ctx, a.ID(), b.Session, b.ID, b.Request, false)
	default:
		return nil, gateway.BadRequest("unknown SSH operation")
	}
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	return result, nil
}

// Keep this endpoint distinct from /ws/terminal. Missing or invalid SSH
// parameters must never open a local terminal.
type sshSocket struct {
	g *gateway.Gateway
	h *handlers
}

func (s *sshSocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, sid, key := q.Get("agent"), q.Get("session"), q.Get("terminal")
	auth, err := s.g.AuthorizeMount(r, "/api/agents/{id}/ssh", http.MethodPost, map[string]string{"id": id})
	if err != nil {
		gateway.WriteMountError(w, err)
		return
	}
	if !auth.LocalOwner() || !sshwork.ValidTerminal(key) {
		http.NotFound(w, r)
		return
	}
	ss, err := s.h.sessions.Get(sid)
	if err != nil || ss.Meta().Deleted || ss.Meta().Kind != "agent" || !contains(ss.Meta().Agents, id) {
		http.NotFound(w, r)
		return
	}
	pool, cwd, err := s.h.ssh.Terminals(id, sid, q.Get("remote"), q.Get("path"))
	if err != nil {
		http.Error(w, "SSH workspace unavailable", http.StatusConflict)
		return
	}
	pool.ServeSocket(w, r, auth, key, cwd, key == "agent")
}
