package sshwork

import (
	"errors"
	"strings"
)

// Drafts are private to a local editor tab. They live in daemon memory,
// never in an agent's file cache, in browser storage or on the SSH host.
type Draft struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Text    string `json:"text"`
	Version string `json:"version"`
}

func (s *Service) EditorDraft(agent, session, id, tab string, write bool, draft *Draft) (*Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A tab must still be able to recover while the transport is down.
	w := s.work[session]
	if w == nil || w.ID != id || w.agent != agent {
		return nil, errors.New("SSH workspace changed")
	}
	if len(tab) < 16 || len(tab) > 64 {
		return nil, errors.New("invalid editor tab")
	}
	if !write {
		return w.drafts[tab], nil
	}
	if draft == nil {
		delete(w.drafts, tab)
		return nil, nil
	}
	if len(draft.Content) > maxText || len(draft.Text) > maxText || len(draft.Version) > 64 || len(draft.Path) > 4096 || draft.Path == "" || strings.HasPrefix(draft.Path, "/") {
		return nil, errors.New("invalid SSH draft")
	}
	if _, err := w.resolve(draft.Path); err != nil {
		return nil, err
	}
	if w.drafts == nil {
		w.drafts = make(map[string]*Draft)
	}
	if w.drafts[tab] == nil && len(w.drafts) >= 8 {
		return nil, errors.New("too many SSH editor tabs")
	}
	copy := *draft
	w.drafts[tab] = &copy
	return nil, nil
}
