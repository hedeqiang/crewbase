package sshwork

import (
	"context"
	"errors"
	"io"
	"net"
	"time"
)

// One watcher per remembered binding, independent of browser tabs. It never
// replays commands or input. The old ID remains valid only for this same
// host, identity and canonical workspace.
func (s *Service) watch(session string, w *workspace) {
	if w.Login == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.reconnectDone = ctx.Done()
	go func() {
		defer cancel()
		delay := time.Duration(0)
		if w.client != nil {
			select {
			case <-ctx.Done():
				return
			case <-w.client.done:
			}
			delay = time.Second
		}
		for ; ; delay = min(max(time.Second, delay*2), 30*time.Second) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			err := s.restore(ctx, session, w)
			if err == nil || ctx.Err() != nil {
				return
			}
			// Only retry transport failures. Authentication failures, changed
			// fingerprints and missing credentials require user intervention.
			var network net.Error
			if errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				continue
			}
			s.mu.Lock()
			if s.work[session] == w {
				w.failed = true
			}
			s.mu.Unlock()
			return
		}
	}()
}

func (s *Service) restore(ctx context.Context, session string, old *workspace) error {
	c, err := s.Logins.load(old.Target)
	if err != nil {
		return err
	}
	client, err := dial(ctx, old.Target, c)
	if err != nil {
		return err
	}
	w := &workspace{agent: old.agent, Target: old.Target, client: client}
	if err := w.prepare(ctx, session, old.Dir); err != nil {
		w.close()
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.work[session] != old || old.forgotten {
		w.close()
		return errors.New("SSH workspace changed")
	}
	w.drafts = old.drafts
	w.Revision++
	// A browser can outlive a daemon restart. Advance its terminal revision
	// even if the last transport had already reconnected once.
	if w.Persistent {
		_ = s.Logins.recordBinding(w.agent, session, w.Target)
	}
	if old.terminals != nil {
		old.terminals.CloseAll()
	}
	s.work[session] = w
	s.watch(session, w)
	return nil
}

func (s *Service) Forget(t Target) error {
	if err := s.Logins.remove(t); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for session, w := range s.work {
		if w.Login == t.Login && s.Logins.account(w.Target) == s.Logins.account(t) {
			w.forgotten = true
			_ = s.Logins.recordBinding(w.agent, session, Target{})
			if w.cancel != nil {
				w.cancel()
			}
		}
	}
	return nil
}

// Only wait before starting an operation. Never retry an operation that
// might already have changed the remote machine.
func (s *Service) waitForConnection(ctx context.Context, agent, session, id string) error {
	for {
		s.mu.Lock()
		w := s.work[session]
		if w == nil || w.ID != id || w.agent != agent {
			s.mu.Unlock()
			return errors.New("SSH workspace disconnected")
		}
		if !w.disconnected() {
			s.mu.Unlock()
			return nil
		}
		if w.failed || w.forgotten || w.reconnectDone == nil {
			s.mu.Unlock()
			return errors.New("SSH automatic reconnect unavailable")
		}
		done := w.reconnectDone
		s.mu.Unlock()
		// A retained job may outlive a lengthy outage. Wait for the watcher
		// without consuming model steps, but always honour Stop and shutdown.
		var timeout <-chan time.Time
		if !w.Persistent {
			timeout = time.After(20 * time.Second)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		case <-timeout:
			return errors.New("SSH reconnecting; operation not started")
		}
	}
}
