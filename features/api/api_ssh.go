package api

import (
	"context"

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
		Session string `json:"session"`
		sshwork.Target
		sshwork.Request
	}
	if err = r.Decode(&b); err != nil {
		return nil, err
	}
	ss, err := h.sessions.Get(b.Session)
	if err != nil || a.IsChat() || ss.Meta().Kind != "agent" || !contains(ss.Meta().Agents, a.ID()) {
		return nil, gateway.NotFound()
	}
	if (b.Action == "connect" || b.Action == "disconnect") && !a.Idle() {
		return nil, gateway.Conflict("wait for the agent to finish before switching workspaces")
	}
	var result any
	switch b.Action {
	case "current":
		return h.ssh.Current(a.ID(), b.Session), nil
	case "connect":
		result, err = h.ssh.Connect(ctx, a.ID(), b.Session, b.Target)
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
