package agent

import (
	"errors"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// ConversationCleared names the retired session only after replacement succeeds.
var ConversationCleared = kernel.NewEmit[string]("agent/conversation-cleared")

var (
	ErrConversationBusy    = errors.New("finish pending work and resume the queue before clearing this conversation")
	ErrConversationChanged = errors.New("the current conversation has changed")
)

// ClearConversation replaces only the direct conversation shown when the user
// confirmed. A fresh ID also isolates model context, checkpoints and local CLI
// resumes. The retired log stays on disk for audit, like a deleted branch.
func (a *Agent) ClearConversation(expected string) (*session.Session, error) {
	var fresh *session.Session
	var err error
	if !a.WhileIdle(func() {
		fresh, err = a.replaceConversation(expected)
		if err == nil {
			// Incoming messages can queue again while the branch tree is updated.
			a.reg.sessions.ReparentBranches(expected, fresh.ID())
			ConversationCleared.Emit(a.ctx, expected)
		}
	}) {
		return nil, ErrConversationBusy
	}
	return fresh, err
}

func (a *Agent) replaceConversation(expected string) (*session.Session, error) {
	if !a.sessionMu.TryLock() {
		return nil, ErrConversationBusy
	}
	defer a.sessionMu.Unlock()
	// An enqueue may have finished between WhileIdle and TryLock.
	if len(a.Queue()) != 0 {
		return nil, ErrConversationBusy
	}
	sp := a.Spec()
	if expected == "" || expected != sp.Session || sp.Ephemeral {
		return nil, ErrConversationChanged
	}
	old, err := a.Session()
	if err != nil {
		return nil, err
	}
	m := old.Meta()
	if m.Kind != "agent" || m.Parent != "" || m.Deleted || len(m.Agents) != 1 || m.Agents[0] != a.ID() {
		return nil, ErrConversationChanged
	}
	fresh, err := a.reg.sessions.Create(session.Meta{Kind: "agent", Title: sp.Name, Agents: []string{sp.ID}, Folder: sp.Folder})
	if err != nil {
		return nil, err
	}
	if err := a.setSession(fresh.ID()); err != nil {
		a.reg.dropUnusedSession(fresh.ID())
		return nil, err
	}
	if err := old.UpdateMeta(func(m *session.Meta) {
		m.Deleted = true
		m.ReplacedBy = fresh.ID()
	}); err != nil {
		if undo := a.setSession(expected); undo != nil {
			return nil, errors.Join(err, undo)
		}
		a.reg.dropUnusedSession(fresh.ID())
		return nil, err
	}
	return fresh, nil
}
