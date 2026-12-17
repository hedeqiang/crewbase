package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/internal/ids"
)

const replayWindow = 24 * time.Hour

const interrupted = "delivery interrupted before confirmation"

// A delivery owns a snapshot and the identity of the original job. A handler
// may query, edit or remove jobs. Its result must not affect a replacement.
type delivery struct {
	job     *Job
	handler Handler
	firing  Firing
}

// commitLocked persists a decision, deadline and optional delivery together.
// A zero firing records a skip or pending decision without claiming a run.
func (s *Service) commitLocked(j *Job, next Job, f Firing, now time.Time) (*delivery, error) {
	var d *delivery
	if f.Key != "" && !(f.Key == j.LastKey && strings.HasPrefix(f.Key, j.ID+"@")) {
		h := s.handlers[j.Owner]
		if h == nil || *h == nil {
			return nil, fmt.Errorf("no handler for %s", j.Owner)
		}
		next.LastKey, next.LastFire = f.Key, now
		next.Fires++
		next.LastErr = interrupted
		f.Job = next.snapshot()
		d = &delivery{job: j, handler: *h, firing: f}
	}
	before := *j
	*j = next
	if err := s.saveLocked(); err != nil {
		*j = before
		return nil, fmt.Errorf("persist: %w", err)
	}
	if d != nil {
		s.running[j] = make(chan struct{})
	}
	return d, nil
}

type activeDelivery struct{}

func (d *delivery) call(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return d.handler(context.WithValue(ctx, activeDelivery{}, d.job), d.firing)
}

// Run callbacks without holding the scheduler mutex. Only the durable claim
// can trigger work, even if the acknowledgement cannot be written.
func (s *Service) finish(ctx context.Context, d *delivery) error {
	if d == nil {
		return nil
	}
	err := d.call(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	j := d.job
	close(s.running[j])
	delete(s.running, j)
	if s.jobs[d.firing.Job.ID] != j {
		return err
	}
	j.LastErr = ""
	if err != nil {
		j.LastErr = err.Error()
	}
	if saveErr := s.saveLocked(); saveErr != nil {
		persistErr := fmt.Errorf("persist delivery result: %w", saveErr)
		err = errors.Join(err, persistErr)
		j.LastErr = err.Error()
	}
	return err
}

func (s *Service) dueLocked(j *Job, now time.Time) bool {
	return j.Enabled && !j.NextFire.IsZero() && !now.Before(j.NextFire) &&
		(j.LastFire.IsZero() || now.Sub(j.LastFire) >= MinInterval) &&
		s.handlers[j.Owner] != nil && s.running[j] == nil
}

// Tick rechecks each candidate because an earlier handler may have changed it.
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	now := s.now()
	var due []*Job
	for _, j := range s.jobs {
		if s.dueLocked(j, now) {
			due = append(due, j)
		}
	}
	sort.Slice(due, func(i, k int) bool {
		if due[i].NextFire.Equal(due[k].NextFire) {
			return due[i].ID < due[k].ID
		}
		return due[i].NextFire.Before(due[k].NextFire)
	})
	s.mu.Unlock()
	changed := false
	for _, j := range due {
		if ctx.Err() != nil {
			break
		}
		s.mu.Lock()
		now = s.now()
		if s.jobs[j.ID] != j || !s.dueLocked(j, now) {
			s.mu.Unlock()
			continue
		}
		next, f := s.planDue(*j, now)
		d, err := s.commitLocked(j, next, f, now)
		if err != nil {
			j.LastErr = err.Error()
		}
		s.mu.Unlock()
		// finish records failures on the job for the owner's status view.
		_ = s.finish(ctx, d)
		changed = true
	}
	if changed {
		s.changed()
	}
}

// Trigger fires a job now (manual "run now" or webhook). Serialise distinct
// requests for the same job without blocking reads or unrelated deliveries.
func (s *Service) Trigger(ctx context.Context, id, key string, body json.RawMessage) error {
	return s.trigger(ctx, id, key, body, nil)
}

func (s *Service) trigger(ctx context.Context, id, key string, body json.RawMessage, auth *hookKey) error {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil {
		s.mu.Unlock()
		return fmt.Errorf("job %s not found", id)
	}
	for s.running[j] != nil {
		// A handler waiting on a busy job could create a cycle.
		if ctx.Value(activeDelivery{}) != nil {
			s.mu.Unlock()
			return errors.New("nested delivery cannot wait on a busy job")
		}
		done := s.running[j]
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
		s.mu.Lock()
	}
	if s.jobs[id] != j || !j.Enabled {
		s.mu.Unlock()
		return errors.New("job was removed or disabled")
	}
	if auth != nil && (!j.IsWebhook() || *auth != j.hookKey()) {
		s.mu.Unlock()
		return errors.New("webhook changed during delivery")
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	d, err := s.triggerLocked(j, key, body)
	s.mu.Unlock()
	if err != nil || d == nil {
		return err
	}
	err = s.finish(ctx, d)
	s.changed()
	return err
}

func (s *Service) triggerLocked(j *Job, key string, body json.RawMessage) (*delivery, error) {
	now := s.now()
	seen := s.seen[j.ID]
	for k, t := range seen {
		if now.Sub(t) > replayWindow {
			delete(seen, k)
		}
	}
	var digest string
	if key == "" {
		key = ids.New("", 8)
	} else {
		digest = keyDigest(j.ID + "#" + key)
		if _, dup := seen[digest]; dup {
			return nil, nil
		}
		if seen == nil {
			seen = make(map[string]time.Time)
			s.seen[j.ID] = seen
		}
		seen[digest] = now
	}
	d, err := s.commitLocked(j, *j, Firing{Key: j.ID + "#" + key, Scheduled: now, Body: body}, now)
	if err != nil {
		delete(seen, digest)
	}
	return d, err
}
