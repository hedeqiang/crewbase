// Package schedule delivers timed and webhook triggers to owner handlers.
// It persists a claim before calling the handler outside the lock. Deliveries
// for one job are serialized. A crash after the claim can lose that firing,
// but cannot replay it.
package schedule

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/internal/ids"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "schedule"

// Job is a persisted trigger.
type Job struct {
	MissPolicy MissPolicy `json:"missPolicy,omitempty"`
	Miss       *Miss      `json:"miss,omitempty"`
	overdue    bool
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Owner      string          `json:"owner"` // handler kind, e.g. "routine"
	Spec       string          `json:"spec"`  // trigger spec, or "webhook"
	Payload    json.RawMessage `json:"payload,omitempty"`
	Enabled    bool            `json:"enabled"`
	Created    time.Time       `json:"created"`
	// Webhook jobs: secret required on POST /api/hooks/{id}.
	// When the vault is available, the secret is kept there and only SecretRef
	// is persisted to schedule.json.
	Secret    string    `json:"secret,omitempty"`
	SecretRef string    `json:"secretRef,omitempty"`
	LastFire  time.Time `json:"lastFire,omitzero"`
	LastKey   string    `json:"lastKey,omitempty"`
	NextFire  time.Time `json:"nextFire,omitzero"`
	Fires     int       `json:"fires"`
	LastErr   string    `json:"lastError,omitempty"`
}

// IsWebhook reports whether the job is triggered by HTTP.
func (j Job) IsWebhook() bool { return j.Spec == "webhook" }

// Firing is one delivery.
type Firing struct {
	Job       Job
	Key       string    // idempotency key
	Scheduled time.Time // planned time (or receive time for webhooks)
	Body      json.RawMessage
}

// Handler receives firings for one owner kind.
type Handler func(ctx context.Context, f Firing) error

// Changed notifies that jobs changed (no delta).
var Changed = kernel.NewEmit[struct{}]("schedule/changed")

// Service is the `schedule` service.
type Service struct {
	c    *kernel.Context
	path string
	now  func() time.Time

	mu       sync.Mutex // protects all state below, including writes to disk
	jobs     map[string]*Job
	handlers map[string]*Handler
	running  map[*Job]chan struct{}
	seen     map[string]map[string]time.Time // job ID -> recent idempotency key digests
}

func (s *Service) plan(j *Job, after time.Time) {
	j.NextFire = time.Time{}
	if !j.Enabled || j.IsWebhook() {
		return
	}
	sp, err := Parse(j.Spec)
	if err != nil {
		j.LastErr = err.Error()
		return
	}
	next := sp.Next(after)
	if earliest := j.LastFire.Add(MinInterval); !j.LastFire.IsZero() && !next.IsZero() && next.Before(earliest) {
		next = sp.Next(earliest.Add(-time.Second))
	}
	j.NextFire = next
}

// A public snapshot must never alias a mutable payload or a pending decision.
func (j Job) snapshot() Job {
	j.Secret = ""
	j.Payload = bytes.Clone(j.Payload)
	if j.Miss != nil {
		m := *j.Miss
		j.Miss = &m
	}
	return j
}

func (s *Service) issueSecret(j *Job) (string, error) {
	secret := ids.New("", 16)
	ref, err := s.storeSecret(j.ID, secret)
	if err != nil {
		return "", err
	}
	j.SecretRef = ref
	if ref == "" {
		j.Secret = secret
	}
	return secret, nil
}

func (s *Service) changed() {
	if s.c != nil {
		Changed.Emit(s.c, struct{}{})
	}
}

// Add creates a job. Only the creator receives the webhook secret.
func (s *Service) Add(j Job) (Job, error) {
	return s.AddWithState(j, true, "")
}

// AddWithState also supports restoring a paused job without making it
// runnable between two writes. On recovery copy the saved webhook credential
// to a fresh per-job vault entry without returning its value.
func (s *Service) AddWithState(j Job, enabled bool, webhookRef string) (Job, error) {
	if err := j.MissPolicy.Validate(); err != nil {
		return Job{}, err
	}
	if j.Owner == "" {
		return Job{}, errors.New("job owner is required")
	}
	if j.ID == "" {
		j.ID = ids.New("job_", 6)
	}
	j = Job{ID: j.ID, Owner: j.Owner, Name: j.Name, Spec: j.Spec, Payload: bytes.Clone(j.Payload), MissPolicy: j.MissPolicy, Enabled: enabled, Created: s.now().UTC()}
	var secret string
	if j.IsWebhook() {
		if _, ok := s.Get(j.ID); ok {
			return Job{}, fmt.Errorf("job %s exists", j.ID)
		}
		var err error
		if webhookRef == "" {
			secret, err = s.issueSecret(&j)
		} else {
			cs, ok := s.creds()
			if !ok {
				return Job{}, errors.New("webhook credential vault unavailable")
			}
			value, err := cs.Resolve(context.Background(), webhookRef)
			if err != nil {
				return Job{}, err
			}
			j.SecretRef, err = s.storeSecret(j.ID, value)
			if err != nil {
				return Job{}, err
			}
			if j.SecretRef == "" {
				return Job{}, errors.New("cannot store webhook credential")
			}
		}
		if err != nil {
			return Job{}, err
		}
	} else if _, err := Parse(j.Spec); err != nil {
		return Job{}, err
	}
	s.plan(&j, s.now())
	s.mu.Lock()
	if _, ok := s.jobs[j.ID]; ok {
		s.mu.Unlock()
		s.discardSecret(j.SecretRef)
		return Job{}, fmt.Errorf("job %s exists", j.ID)
	}
	s.jobs[j.ID] = &j
	out := j.snapshot()
	err := s.saveLocked()
	if err != nil {
		delete(s.jobs, j.ID)
	}
	s.mu.Unlock()
	if err != nil {
		s.discardSecret(out.SecretRef)
		return Job{}, err
	}
	out.Secret = secret
	s.changed()
	return out, nil
}

// Update edits a detached definition.
func (s *Service) Update(id string, fn func(*Job)) (Job, error) {
	return s.UpdateChecked(id, func(j *Job) error { fn(j); return nil })
}

// UpdateChecked validates an owner's edit against the same snapshot it
// read. Callbacks run outside the mutex and may abort the change.
func (s *Service) UpdateChecked(id string, fn func(*Job) error) (Job, error) {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil {
		s.mu.Unlock()
		return Job{}, fmt.Errorf("job %s not found", id)
	}
	original := *j
	s.mu.Unlock()
	edit := original.snapshot()
	if err := fn(&edit); err != nil {
		return Job{}, err
	}
	if err := edit.MissPolicy.Validate(); err != nil {
		return Job{}, err
	}
	var secret, ref string
	if !edit.IsWebhook() {
		if _, err := Parse(edit.Spec); err != nil {
			return Job{}, err
		}
	} else if !original.IsWebhook() {
		hook := Job{ID: id}
		var err error
		secret, err = s.issueSecret(&hook)
		if err != nil {
			return Job{}, err
		}
		ref = hook.SecretRef
	}
	s.mu.Lock()
	if s.jobs[id] != j || !sameDefinition(*j, original) {
		s.mu.Unlock()
		s.discardSecret(ref)
		return Job{}, fmt.Errorf("job %s changed during update", id)
	}
	if sameDefinition(*j, edit) {
		out := j.snapshot()
		s.mu.Unlock()
		return out, nil
	}
	before := *j
	j.Spec, j.Enabled, j.Name, j.MissPolicy, j.Payload = edit.Spec, edit.Enabled, edit.Name, edit.MissPolicy, bytes.Clone(edit.Payload)
	if j.IsWebhook() != before.IsWebhook() {
		j.Secret, j.SecretRef = "", ref
		if ref == "" {
			j.Secret = secret
		}
	}
	// Edits invalidate a pending approval but must not push a recurring
	// deadline forward just because the owner changed the prompt or name.
	j.Miss = nil
	if before.Spec != j.Spec || before.Enabled != j.Enabled {
		j.overdue = false
		s.plan(j, s.now())
	}
	err := s.saveLocked()
	if err != nil {
		*j = before
	}
	out := j.snapshot()
	s.mu.Unlock()
	if err != nil {
		s.discardSecret(ref)
		return Job{}, err
	}
	if before.SecretRef != out.SecretRef {
		s.discardSecret(before.SecretRef)
	}
	out.Secret = secret
	s.changed()
	return out, nil
}

func sameDefinition(a, b Job) bool {
	return a.Spec == b.Spec && a.Enabled == b.Enabled && a.Name == b.Name && a.MissPolicy == b.MissPolicy && bytes.Equal(a.Payload, b.Payload)
}

// Remove deletes a job.
func (s *Service) Remove(id string) error {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("job %s not found", id)
	}
	ref := j.SecretRef
	delete(s.jobs, id)
	err := s.saveLocked()
	if err != nil {
		s.jobs[id] = j
		s.mu.Unlock()
		return err
	}
	delete(s.seen, id)
	s.mu.Unlock()
	s.discardSecret(ref)
	s.changed()
	return nil
}

// Get returns a job.
func (s *Service) Get(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.snapshot(), true
}

// List returns jobs, optionally filtered by owner.
func (s *Service) List(owner string) []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Job
	for _, j := range s.listLocked() {
		if owner == "" || j.Owner == owner {
			out = append(out, j.snapshot())
		}
	}
	return out
}

// Handle registers the handler for an owner kind (bound to ctx).
func (s *Service) Handle(c *kernel.Context, owner string, h Handler) {
	s.mu.Lock()
	s.handlers[owner] = &h
	s.mu.Unlock()
	c.Defer(func() {
		s.mu.Lock()
		if s.handlers[owner] == &h {
			delete(s.handlers, owner)
		}
		s.mu.Unlock()
	})
}

// A webhook can be removed and recreated between authentication and
// delivery. Bind the request to the key it actually authenticated with.
type hookKey struct {
	ref, secret string
}

func (j *Job) hookKey() hookKey { return hookKey{j.SecretRef, j.Secret} }

func (s *Service) authenticate(ctx context.Context, id, secret string) (hookKey, bool) {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil || !j.IsWebhook() || secret == "" {
		s.mu.Unlock()
		return hookKey{}, false
	}
	key := j.hookKey()
	s.mu.Unlock()
	expected := key.secret
	if key.ref != "" {
		cs, ok := s.creds()
		if !ok || cs == nil {
			return hookKey{}, false
		}
		v, err := cs.Resolve(ctx, key.ref)
		if err != nil {
			return hookKey{}, false
		}
		expected = v
	}
	return key, subtle.ConstantTimeCompare([]byte(expected), []byte(secret)) == 1
}

// CheckSecret validates a webhook secret in constant time.
func (s *Service) CheckSecret(id, secret string) bool {
	_, ok := s.authenticate(context.Background(), id, secret)
	return ok
}
