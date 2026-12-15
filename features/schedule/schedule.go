// Package schedule provides the `schedule` capability: timed (cron, every,
// daily, weekly, at) and webhook triggers that deliver firings to owner
// handlers (routines, workflows…). Management and delivery are serialized;
// timed jobs fire at most once a minute; every firing carries an idempotency
// key that is persisted before delivery (at-most-once — a crash between the
// two loses that firing rather than repeating it).
package schedule

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/ids"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "schedule"

const replayWindow = 24 * time.Hour

// Keep the schedule.json array compatible with older jobs. Key history
// belongs only on disk, never in public job views or handler payloads.
type storedJob struct {
	Job
	Seen map[string]time.Time `json:"seen,omitempty"`
}

func keyDigest(key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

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

	mu       sync.Mutex // serializes management and delivery
	jobs     map[string]*Job
	handlers map[string]Handler
	seen     map[string]map[string]time.Time // job ID -> recent idempotency key digests
}

// New creates a service persisting to dir ("" = memory).
func New(c *kernel.Context, dir string, now func() time.Time) (*Service, error) {
	if now == nil {
		now = time.Now
	}
	s := &Service{c: c, now: now, jobs: map[string]*Job{}, handlers: map[string]Handler{}, seen: map[string]map[string]time.Time{}}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		s.path = filepath.Join(dir, "schedule.json")
		b, err := os.ReadFile(s.path)
		if err == nil {
			var jobs []storedJob
			if err := json.Unmarshal(b, &jobs); err != nil {
				return nil, fmt.Errorf("schedule.json: %w", err)
			}
			for _, j := range jobs {
				s.jobs[j.ID] = &j.Job
				// Legacy files only recorded the most recent key.
				if j.Seen == nil && strings.HasPrefix(j.LastKey, j.ID+"#") {
					j.Seen = map[string]time.Time{keyDigest(j.LastKey): j.LastFire}
				}
				s.seen[j.ID] = j.Seen
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	// Migrate any legacy plaintext webhook secrets into the vault.
	migrated := false
	for _, j := range s.jobs {
		if j.IsWebhook() && j.Secret != "" && j.SecretRef == "" {
			if ref, ok := s.storeSecret(j.ID, j.Secret); ok {
				j.SecretRef = ref
				j.Secret = ""
				migrated = true
			}
		}
	}
	if migrated {
		_ = s.saveLocked()
	}
	// Keep persisted deadlines until the owner has registered its handler.
	t := s.now()
	for _, j := range s.jobs {
		if j.Enabled && !j.IsWebhook() && !j.NextFire.IsZero() {
			j.overdue = j.NextFire.Before(t)
		} else {
			s.plan(j, t)
		}
	}
	return s, nil
}

func secretRef(id string) string { return "vault:crewbase/schedule-" + id }

func (s *Service) creds() (*credentials.Service, bool) {
	if s.c == nil {
		return nil, false
	}
	return kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
}

func (s *Service) storeSecret(id, secret string) (string, bool) {
	cs, ok := s.creds()
	if !ok || cs == nil {
		return "", false
	}
	ref := secretRef(id)
	if err := cs.Set(ref, secret); err != nil {
		return "", false
	}
	return ref, true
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

func (s *Service) saveLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]storedJob, 0, len(s.jobs))
	for _, j := range s.listLocked() {
		list = append(list, storedJob{Job: j, Seen: s.seen[j.ID]})
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.path, b, 0o600)
}

func (s *Service) listLocked() []Job {
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Created.Before(out[k].Created) })
	return out
}

// Add creates a job. Webhook jobs get a random secret.
func (s *Service) Add(j Job) (Job, error) {
	if err := j.MissPolicy.Validate(); err != nil {
		return j, err
	}
	j.Miss = nil
	if j.Owner == "" {
		return j, errors.New("job owner is required")
	}
	if j.ID == "" {
		j.ID = ids.New("job_", 6)
	}
	var plainSecret string
	if j.IsWebhook() {
		plainSecret = ids.New("", 16)
		if ref, ok := s.storeSecret(j.ID, plainSecret); ok {
			j.SecretRef = ref
			j.Secret = ""
		} else {
			j.Secret = plainSecret
		}
	} else if _, err := Parse(j.Spec); err != nil {
		return j, err
	}
	j.Created = s.now().UTC()
	j.Enabled = true
	s.mu.Lock()
	if _, ok := s.jobs[j.ID]; ok {
		s.mu.Unlock()
		return j, fmt.Errorf("job %s exists", j.ID)
	}
	jj := j
	s.plan(&jj, s.now())
	s.jobs[j.ID] = &jj
	err := s.saveLocked()
	if err != nil {
		delete(s.jobs, j.ID)
	}
	out := jj
	if plainSecret != "" {
		out.Secret = plainSecret
	}
	s.mu.Unlock()
	Changed.Emit(s.c, struct{}{})
	return out, err
}

// Update changes spec/name/payload/enabled of a job.
func (s *Service) Update(id string, fn func(*Job)) (Job, error) {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return Job{}, fmt.Errorf("job %s not found", id)
	}
	cp := *j
	fn(&cp)
	cp.ID, cp.Owner, cp.Created, cp.Secret, cp.SecretRef = j.ID, j.Owner, j.Created, j.Secret, j.SecretRef
	if err := cp.MissPolicy.Validate(); err != nil {
		s.mu.Unlock()
		return Job{}, err
	}
	if !cp.IsWebhook() {
		if _, err := Parse(cp.Spec); err != nil {
			s.mu.Unlock()
			return Job{}, err
		}
	}
	old := *j
	if cp.Enabled != j.Enabled || cp.Spec != j.Spec || cp.MissPolicy != j.MissPolicy || cp.Name != j.Name || !bytes.Equal(cp.Payload, j.Payload) {
		cp.Miss = nil
		cp.overdue = false
		s.plan(&cp, s.now())
	}
	*j = cp
	err := s.saveLocked()
	if err != nil {
		*j = old
	}
	s.mu.Unlock()
	Changed.Emit(s.c, struct{}{})
	return cp, err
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
	if ref != "" {
		if cs, ok := s.creds(); ok && cs != nil {
			_ = cs.Delete(ref)
		}
	}
	Changed.Emit(s.c, struct{}{})
	return err
}

// Get returns a job.
func (s *Service) Get(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// List returns jobs, optionally filtered by owner.
func (s *Service) List(owner string) []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Job
	for _, j := range s.listLocked() {
		if owner == "" || j.Owner == owner {
			out = append(out, j)
		}
	}
	return out
}

// Handle registers the handler for an owner kind (bound to ctx).
func (s *Service) Handle(c *kernel.Context, owner string, h Handler) {
	s.mu.Lock()
	s.handlers[owner] = h
	s.mu.Unlock()
	c.Defer(func() {
		s.mu.Lock()
		delete(s.handlers, owner)
		s.mu.Unlock()
	})
}

// Tick fires every due job (called each second by the plugin; tests call
// it directly with a fake clock).
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	now := s.now()
	var due []*Job
	for _, j := range s.jobs {
		if j.Enabled && !j.NextFire.IsZero() && !now.Before(j.NextFire) && s.handlers[j.Owner] != nil {
			// A late tick or a replay can be just seconds before the next
			// cron boundary. Keep the scheduled time for its delivery key.
			if !j.LastFire.IsZero() && now.Sub(j.LastFire) < MinInterval {
				continue
			}
			due = append(due, j)
		}
	}
	sort.Slice(due, func(i, k int) bool { return due[i].NextFire.Before(due[k].NextFire) })
	for _, j := range due {
		s.dueLocked(ctx, j, now)
	}
	if len(due) > 0 {
		_ = s.saveLocked()
	}
	s.mu.Unlock()
	if len(due) > 0 {
		Changed.Emit(s.c, struct{}{})
	}
}

// deliverLocked records the key durably, then calls the handler.
func (s *Service) deliverLocked(ctx context.Context, j *Job, f Firing, now time.Time) error {
	if j.LastKey == f.Key && strings.HasPrefix(f.Key, j.ID+"@") {
		return nil // already delivered
	}
	j.LastKey, j.LastFire = f.Key, now
	j.Fires++
	j.LastErr = "delivery interrupted before confirmation"
	if err := s.saveLocked(); err != nil {
		return fmt.Errorf("persist: %w", err)
	}
	h := s.handlers[j.Owner]
	if h == nil {
		j.LastErr = "no handler for " + j.Owner
		return nil
	}
	f.Job = *j
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("handler panic: %v", r)
			}
		}()
		return h(ctx, f)
	}()
	if err != nil {
		j.LastErr = err.Error()
	} else {
		j.LastErr = ""
	}
	return nil
}

// Trigger fires a job now (manual "run now" or webhook). key may be empty.
func (s *Service) Trigger(ctx context.Context, id, key string, body json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	j, ok := s.jobs[id]
	if !ok {
		return fmt.Errorf("job %s not found", id)
	}
	if !j.Enabled {
		return errors.New("job is disabled")
	}
	seen := s.seen[id]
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
			return nil
		}
		if seen == nil {
			seen = make(map[string]time.Time)
			s.seen[id] = seen
		}
		// Persist the claim in the same atomic write as LastKey, before
		// the handler runs. A failed write must allow the caller to retry.
		seen[digest] = now
	}
	key = j.ID + "#" + key
	before := *j
	if err := s.deliverLocked(ctx, j, Firing{Key: key, Scheduled: now, Body: body}, now); err != nil {
		delete(seen, digest)
		*j = before
		return err
	}
	_ = s.saveLocked()
	go Changed.Emit(s.c, struct{}{})
	if j.LastErr != "" {
		return errors.New(j.LastErr)
	}
	return nil
}

// CheckSecret validates a webhook secret in constant time.
func (s *Service) CheckSecret(id, secret string) bool {
	j, ok := s.Get(id)
	if !ok || !j.IsWebhook() {
		return false
	}
	expected := j.Secret
	if j.SecretRef != "" {
		if cs, ok := s.creds(); ok && cs != nil {
			if v, err := cs.Resolve(context.Background(), j.SecretRef); err == nil && v != "" {
				expected = v
			}
		}
	}
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(secret)) == 1
}

// Plugin provides the schedule service. Config: {"dir": "${root}"}.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/schedule",
	Optional:    []string{credentials.ServiceKey},
	Description: "Cron / interval / webhook triggers with idempotent delivery.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir string `json:"dir"`
		}](c)
		if err != nil {
			return err
		}
		s, err := New(c, cfg.Dir, nil)
		if err != nil {
			return err
		}
		c.GoLoop("schedule/tick", kernel.Supervised(func(ctx context.Context) {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.Tick(ctx)
				}
			}
		}))
		return c.Provide(ServiceKey, s)
	},
})

// WebhookPlugin exposes POST /api/hooks/{id} (authenticated by the hook's
// own secret via the X-Crewbase-Secret header, never the desktop token).
var WebhookPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/webhook",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Webhook triggers on the gateway.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/hooks/{id}", Public: true,
			Validate: func(r *gateway.Request) error {
				if !s.CheckSecret(r.Params["id"], r.HTTP.Header.Get("X-Crewbase-Secret")) {
					return &gateway.Error{Status: 401, Code: "unauthorized", Message: "missing or invalid token"}
				}
				return nil
			},
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				// Detach from the HTTP request: the handler only enqueues.
				err := s.Trigger(context.WithoutCancel(ctx), r.Params["id"], r.HTTP.Header.Get("Idempotency-Key"), r.Body)
				if err != nil {
					return nil, gateway.Conflict("%v", err)
				}
				return map[string]bool{"accepted": true}, nil
			}})
		return nil
	},
})

// MigratePayload upgrades an owner's persisted jobs before installing its
// handler. Unlike a user edit this preserves deadlines and pending decisions.
func (s *Service) MigratePayload(owner string, upgrade func(json.RawMessage) json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := map[*Job]json.RawMessage{}
	for _, j := range s.jobs {
		if j.Owner != owner {
			continue
		}
		if next := upgrade(bytes.Clone(j.Payload)); len(next) > 0 && !bytes.Equal(next, j.Payload) {
			old[j] = j.Payload
			j.Payload = next
		}
	}
	if len(old) == 0 {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		for j, b := range old {
			j.Payload = b
		}
		return err
	}
	return nil
}
