package console

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
)

// changesView lists what changed in an agent's workspace.
func (h *handlers) changesView(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	v, err := h.ch.view(ctx, a.ID(), a.Workspace())
	if err != nil {
		return nil, changeAPIErr(err)
	}
	return v, nil
}

// changesDiff is one changed file's diff.
func (h *handlers) changesDiff(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	rel := r.HTTP.URL.Query().Get("path")
	if _, err := resolveIn(a.Workspace(), rel); err != nil || rel == "" {
		return nil, gateway.BadRequest("bad path")
	}
	d, err := h.ch.diff(ctx, a.ID(), a.Workspace(), rel)
	if err != nil {
		return nil, changeAPIErr(err)
	}
	return d, nil
}

// revertChange undoes the changes to one file.
func (h *handlers) revertChange(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		Path string `json:"path"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	if _, err := resolveIn(a.Workspace(), b.Path); err != nil || b.Path == "" {
		return nil, gateway.BadRequest("bad path")
	}
	if err := h.ch.undo(ctx, a.ID(), a.Workspace(), b.Path); err != nil {
		return nil, changeAPIErr(err)
	}
	return h.ch.view(ctx, a.ID(), a.Workspace())
}

// acceptChanges keeps the changes (a new baseline); git workspaces commit instead.
func (h *handlers) acceptChanges(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if inGit(a.Workspace()) {
		return nil, gateway.BadRequest("a git workspace is compared with its last commit: commit to keep the changes")
	}
	if err := h.ch.accept(a.ID(), a.Workspace()); err != nil {
		return nil, err
	}
	return h.ch.view(ctx, a.ID(), a.Workspace())
}

// listTurns lists the turns with snapshots of a session (or all).
func (h *handlers) listTurns(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	return h.snaps.summaries(a.ID(), r.HTTP.URL.Query().Get("session")), nil
}

// getTurn is what one turn changed.
func (h *handlers) getTurn(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	tc, err := h.snaps.turnChanges(a.ID(), r.Params["turn"])
	if err != nil {
		return nil, changeAPIErr(err)
	}
	return tc, nil
}

// getTurnDiff is one file's diff in one turn.
func (h *handlers) getTurnDiff(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	d, err := h.snaps.turnDiff(a.ID(), r.Params["turn"], r.HTTP.URL.Query().Get("path"))
	if err != nil {
		return nil, changeAPIErr(err)
	}
	return d, nil
}

// restoreTurn undoes a turn's file changes (and later turns', for those files).
func (h *handlers) restoreTurn(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if st, _ := a.Status(); st == agent.StatusRunning || st == agent.StatusWaiting {
		return nil, gateway.BadRequest("the agent is working: stop it first")
	}
	sn, err := h.snaps.get(a.ID(), r.Params["turn"])
	if err != nil {
		return nil, changeAPIErr(err)
	}
	if sn.Workspace != a.Workspace() {
		return nil, gateway.BadRequest("the agent works in another folder now")
	}
	// the workspace as it is now is kept too (not listed), in case
	_ = h.snaps.take(a.ID(), sn.Session, "before-restore-"+time.Now().UTC().Format("20060102T150405"), sn.Workspace)
	tc, _ := h.snaps.turnChanges(a.ID(), sn.Turn)
	n, err := h.snaps.restore(a.ID(), sn)
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	// the agent learns it at its next request (its memory of those
	// edits is out of date now)
	if ss, err := h.sessions.Get(sn.Session); err == nil && n > 0 {
		var paths []string
		for i, f := range tc.Files {
			if i == 20 {
				paths = append(paths, fmt.Sprintf("… %d more", len(tc.Files)-20))
				break
			}
			paths = append(paths, f.Path)
		}
		note := "[undone] The person undid the file changes of one of your earlier turns" +
			" (and of any later turn, for those files): " + strings.Join(paths, ", ") +
			" are back as they were before it; files it created are gone. Read a file again before relying on it."
		_ = a.Inject(ss, note, "undo")
	}
	return map[string]int{"restored": n}, nil
}
