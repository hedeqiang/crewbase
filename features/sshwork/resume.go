package sshwork

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

// A saved binding belongs to a single conversation. Only its connection
// metadata and opaque keychain reference survive shutdown. Never put the
// credential or terminal input in the session log.
func (l *Logins) bindingPath(agent, session string) string {
	b, _ := json.Marshal([]string{agent, session})
	return filepath.Join(l.dir, fmt.Sprintf("resume-%x.json", sha256.Sum256(b)))
}

// Called under Service.mu before publishing the replacement binding.
func (l *Logins) recordBinding(agent, session string, t Target) error {
	if l == nil {
		return nil
	}
	file := l.bindingPath(agent, session)
	if !t.Persistent || t.Login == "" {
		err := os.Remove(file)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(file, b, 0600)
}

func (l *Logins) savedBinding(agent, session, id string) (Target, bool) {
	if l == nil || id == "" {
		return Target{}, false
	}
	data, err := os.ReadFile(l.bindingPath(agent, session))
	var t Target
	if err != nil || json.Unmarshal(data, &t) != nil || t.ID != id || !t.Persistent || t.Login == "" || t.Fingerprint == "" {
		return Target{}, false
	}
	direct := t.Auth == "password" || t.Auth == "key" || t.Auth == "certificate"
	return t, direct && t.validate() == nil && path.IsAbs(t.Dir) && path.Clean(t.Dir) == t.Dir
}

// ResumeWorkspace is called by the driver only when it actually needs
// to continue a remote turn. Idle and paused chats do not dial at startup.
func (s *Service) ResumeWorkspace(ctx context.Context, agent, session, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if !s.closed && s.work[session] == nil {
		if t, ok := s.Logins.savedBinding(agent, session, id); ok {
			if s.work == nil {
				s.work = make(map[string]*workspace)
			}
			w := &workspace{agent: agent, Target: t}
			s.work[session] = w
			s.watch(session, w)
		}
	}
	w := s.work[session]
	s.mu.Unlock()
	if w == nil || w.agent != agent || w.ID != id {
		return errors.New("SSH workspace disconnected")
	}
	if w.Persistent {
		return s.waitForConnection(ctx, agent, session, id)
	}
	return nil
}

func (w *workspace) disconnected() bool {
	// A saved binding waiting for its first dial must never fall back to local OpenSSH.
	return w.client == nil && w.Persistent || w.client.disconnected()
}
