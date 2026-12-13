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
		for t := now.Truncate(time.Minute); t.After(first); t = t.Add(-time.Minute) {
			if has(c.mon, int(t.Month())) && c.dayMatches(t) && has(c.hour, t.Hour()) && has(c.min, t.Minute()) {
				return t
			}
		}
	}
	return first
}

func (s *Service) dueLocked(ctx context.Context, j *Job, now time.Time) {
	before := *j
	at := j.NextFire
	late := j.overdue || now.Sub(at) > MinInterval
	j.overdue = false
	if late {
		sp, err := Parse(j.Spec)
		if err != nil {
			s.plan(j, now)
			return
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
	// Persist the next deadline in the same write as the claim. Never
	// reclassify a claimed occurrence as missed after a crash.
	s.plan(j, now)
	if late && j.MissPolicy != Latest {
		if err := s.saveLocked(); err != nil {
			*j = before
			j.LastErr = err.Error()
		}
		return
	}
	if err := s.deliverLocked(ctx, j, timedFiring(j, at), now); err != nil {
		*j = before
		j.LastErr = err.Error()
	}
}

func timedFiring(j *Job, at time.Time) Firing {
	return Firing{Scheduled: at, Key: fmt.Sprintf("%s@%d", j.ID, at.Unix())}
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
	before := *j
	at := j.Miss.At
	j.Miss = &Miss{At: at, State: "skipped"}
	var err error
	if run {
		j.Miss.State = "replayed"
		err = s.deliverLocked(ctx, j, timedFiring(j, at), now)
	} else {
		err = s.saveLocked()
	}
	if err != nil {
		*j = before
	} else if run {
		err = s.saveLocked()
		if j.LastErr != "" {
			err = errors.New(j.LastErr)
		}
	}
	s.mu.Unlock()
	Changed.Emit(s.c, struct{}{})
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
