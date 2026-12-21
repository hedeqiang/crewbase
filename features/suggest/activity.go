package suggest

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// A composer only reports whether it could display a suggestion. Never
// transmit drafts, partial text, selections, or keystrokes to the daemon.
type presence struct {
	ready    bool
	revision int64
	at       time.Time
}
type client struct {
	place
	device, view string
}

// Visible composers renew a short lease. A closed tab cannot keep
// predictions alive forever, and a hidden tab never becomes an unknown
// (legacy) client just because a model took a long time to finish.
const activeLease = 90 * time.Second

func (s *Service) readyLocked(p place) bool {
	known := false
	for k, v := range s.views {
		if k.place == p {
			known = true
			if v.ready && time.Since(v.at) < activeLease {
				return true
			}
		}
	}
	// Existing API clients don't announce visibility.
	return !known
}

func (s *Service) activity(k client, ready bool, revision int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.views[k]; ok && old.revision >= revision {
		return
	}
	if _, exists := s.views[k]; !exists && len(s.views) >= 512 {
		var oldest client
		var at time.Time
		for key, v := range s.views {
			if at.IsZero() || v.at.Before(at) {
				at, oldest = v.at, key
			}
		}
		delete(s.views, oldest)
	}
	s.views[k] = presence{ready, revision, time.Now()}
	if !s.readyLocked(k.place) {
		if cancel := s.running[k.place]; cancel != nil {
			cancel()
		}
	}
}

func (s *Service) predict(ctx context.Context, j job) (string, bool) {
	s.mu.Lock()
	if s.gen[j.place] != j.gen || !s.readyLocked(j.place) {
		s.mu.Unlock()
		return "", false
	}
	ctx, cancel := context.WithCancel(ctx)
	s.running[j.place] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.running, j.place)
		s.mu.Unlock()
	}()
	text, ok := s.generate(ctx, j)
	return text, ok && ctx.Err() == nil && s.Enabled()
}

func (s *Service) activityRoute(c *kernel.Context, g *gateway.Gateway) {
	g.Handle(c, gateway.Route{Method: "POST", Path: "/api/sessions/{id}/suggestions/activity", Devices: []string{"mobile"},
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			id := r.Params["id"]
			if acc, _ := kernel.Lookup[access](c, "access"); acc != nil && !acc.Session(r.DeviceID, id) {
				return nil, gateway.NotFound()
			}
			var req struct {
				View             string
				Thread, Revision int64
				Ready            bool
			}
			if err := r.Decode(&req); err != nil {
				return nil, err
			}
			if req.Thread < 0 || req.Revision <= 0 || len(req.View) == 0 || len(req.View) > 64 {
				return nil, gateway.BadRequest("invalid composer state")
			}
			if _, err := s.sessions.Info(id); err != nil {
				return nil, gateway.NotFound()
			}
			s.activity(client{place{id, req.Thread}, r.DeviceID, req.View}, req.Ready, req.Revision)
			return struct{}{}, nil
		}})
}
