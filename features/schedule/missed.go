package schedule

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/internal/ids"
)

// MissPolicy controls late starts. Existing jobs skip, never silently replay.
type MissPolicy string

const (
	Skip   MissPolicy = "skip"
	Latest MissPolicy = "latest"
	Ask    MissPolicy = "ask"
)

func (p MissPolicy) Validate() error {
	switch p {
	case "", Skip, Latest, Ask:
		return nil
	}
	return fmt.Errorf("unknown missed trigger policy %q", p)
}

// Miss is the last overdue occurrence. Only a pending decision has a token.
// A newer occurrence supersedes the old one, even if both have the same spec.
type Miss struct {
	At    time.Time `json:"at"`
	State string    `json:"state"`
	Token string    `json:"token,omitempty"`
}

// Latest matching time between the persisted next firing and now. Avoid
// walking an unbounded number of minute-by-minute intervals after downtime.
func (sp Spec) latest(first, now time.Time) time.Time {
	if sp.every > 0 {
		step := sp.every.Truncate(time.Second)
		return first.Add(now.Sub(first) / step * step)
	}
	if c := sp.cron; c != nil {
		lo, hi := first, now
		loc := now.Location()
		if c.fixedHours() {
			// Match cron.next on the wall clock, including times skipped
			// in spring and the first occurrence of a repeated hour.
			lo, hi = wallOf(first, loc), wallOf(now, loc)
			if start, _ := now.ZoneBounds(); !start.IsZero() {
				// Just after a rollback, later clock readings have
				// already happened once before the transition.
				if prev := wallOf(start.Add(-time.Minute), loc); prev.After(hi) {
					hi = prev
				}
			}
		}
		for t := hi.Truncate(time.Minute); t.After(lo); t = t.Add(-time.Minute) {
			if c.matches(t) {
				if c.fixedHours() {
					return atWall(t, loc)
				}
				return t
			}
		}
	}
	return first
}

func (s *Service) planDue(j Job, now time.Time) (Job, Firing) {
	at := j.NextFire
	late := j.overdue || now.Sub(at) > MinInterval
	j.overdue = false
	if late {
		sp, err := Parse(j.Spec)
		if err != nil {
			s.plan(&j, now)
			return j, Firing{}
		}
		at = sp.latest(at, now)
		j.Miss = &Miss{At: at, State: "skipped"}
		switch j.MissPolicy {
		case Ask:
			j.Miss = &Miss{At: at, State: "pending", Token: ids.New("", 16)}
		case Latest:
			j.Miss = &Miss{At: at, State: "replayed"}
		}
	} else if j.Miss != nil && j.Miss.Token != "" {
		j.Miss = &Miss{At: j.Miss.At, State: "expired"}
	}
	s.plan(&j, now)
	if late && j.MissPolicy != Latest {
		return j, Firing{}
	}
	return j, timedFiring(&j, at)
}

func timedFiring(j *Job, at time.Time) Firing {
	return Firing{Scheduled: at, Key: fmt.Sprintf("%s@%d", j.ID, at.Unix())}
}

// ReconcileInterrupted checks an owner's interrupted one-shot Ask deliveries
// before its handler starts. A durable receipt confirms delivery. Without
// one, only a fresh user decision can retry. An inconclusive lookup leaves
// the original error in place.
func (s *Service) ReconcileInterrupted(owner string, receipt func(Job) (bool, error)) error {
	for _, prior := range s.List(owner) {
		if prior.Owner != owner || !prior.Enabled || prior.MissPolicy != Ask || prior.LastErr != interrupted ||
			!prior.NextFire.IsZero() || prior.Fires == 0 || (prior.Miss != nil && prior.Miss.Token != "") {
			continue
		}
		sp, err := Parse(prior.Spec)
		if err != nil || sp.at.IsZero() || prior.LastKey != timedFiring(&prior, sp.at).Key {
			continue
		}
		queued, err := receipt(prior)
		if err != nil {
			continue
		}
		s.mu.Lock()
		j := s.jobs[prior.ID]
		if j == nil || s.running[j] != nil || j.Owner != owner || !j.Created.Equal(prior.Created) ||
			!sameDefinition(*j, prior) || j.LastErr != interrupted || j.LastKey != prior.LastKey || j.Fires != prior.Fires {
			s.mu.Unlock()
			continue
		}
		next := *j
		next.LastErr = ""
		if !queued {
			// Release just this claim. Keep the attempt count and timestamp.
			next.LastKey = ""
			next.Miss = &Miss{At: sp.at, State: "pending", Token: ids.New("", 16)}
		}
		_, err = s.commitLocked(j, next, Firing{}, s.now())
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// Resolve consumes a specific pending decision once under the delivery lock.
// The owner route must check current access before calling this method.
func (s *Service) Resolve(ctx context.Context, id, token string, run bool) error {
	s.mu.Lock()
	j := s.jobs[id]
	now := s.now()
	if j == nil || !j.Enabled || j.Miss == nil || token == "" || token != j.Miss.Token ||
		(!j.NextFire.IsZero() && !now.Before(j.NextFire)) {
		s.mu.Unlock()
		return errors.New("missed trigger decision has expired")
	}
	if s.running[j] != nil {
		s.mu.Unlock()
		return errors.New("job is already running")
	}
	next := *j
	next.Miss = &Miss{At: j.Miss.At, State: "skipped"}
	var f Firing
	if run {
		next.Miss.State = "replayed"
		f = timedFiring(j, next.Miss.At)
	}
	d, err := s.commitLocked(j, next, f, now)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	err = s.finish(ctx, d)
	s.changed()
	return err
}

// ResolveRequest is called only after the owning feature's visibility and
// write checks. A missing decision must not silently dismiss a reminder.
func (s *Service) ResolveRequest(ctx context.Context, r *gateway.Request, id string) (bool, error) {
	var b struct {
		Token string
		Run   *bool
	}
	if err := r.Decode(&b); err != nil {
		return false, err
	}
	if b.Run == nil || b.Token == "" {
		return false, gateway.BadRequest("token and run required")
	}
	if err := s.Resolve(context.WithoutCancel(ctx), id, b.Token, *b.Run); err != nil {
		return false, gateway.Conflict("%v", err)
	}
	return *b.Run, nil
}
