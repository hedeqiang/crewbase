package schedule

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/ids"
	"github.com/hedeqiang/crewbase/kernel"
)

// Keep the schedule.json array compatible with older jobs. Key history
// belongs only on disk, never in public job views or handler payloads.
type storedJob struct {
	Job
	Seen map[string]time.Time `json:"seen,omitempty"`
}

func keyDigest(key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// New creates a service persisting to dir ("" = memory).
func New(c *kernel.Context, dir string, now func() time.Time) (*Service, error) {
	if now == nil {
		now = time.Now
	}
	s := &Service{c: c, now: now, jobs: map[string]*Job{}, handlers: map[string]*Handler{}, running: map[*Job]chan struct{}{}, seen: map[string]map[string]time.Time{}}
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
	var migrated []string
	rollback := func() {
		for _, ref := range migrated {
			s.discardSecret(ref)
		}
	}
	for _, j := range s.jobs {
		if j.IsWebhook() && j.Secret != "" && j.SecretRef == "" {
			ref, err := s.storeSecret(j.ID, j.Secret)
			if err != nil {
				rollback()
				return nil, err
			}
			if ref != "" {
				j.SecretRef = ref
				j.Secret = ""
				migrated = append(migrated, ref)
			}
		}
	}
	if len(migrated) > 0 {
		if err := s.saveLocked(); err != nil {
			rollback()
			return nil, err
		}
	}
	// Keep persisted deadlines until the owner has registered its handler.
	t := s.now()
	for _, j := range s.jobs {
		if j.Enabled && !j.IsWebhook() && !j.NextFire.IsZero() {
			j.repairSpringGap(t.Location())
			// as late as a running daemon allows: a restart of a few
			// seconds across a due time still runs it
			j.overdue = t.Sub(j.NextFire) > MinInterval
		} else {
			s.plan(j, t)
		}
	}
	return s, nil
}

func (s *Service) creds() (*credentials.Service, bool) {
	if s.c == nil {
		return nil, false
	}
	return kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
}

func (s *Service) storeSecret(id, secret string) (string, error) {
	cs, ok := s.creds()
	if !ok || cs == nil {
		return "", nil
	}
	// A removed job and a new job with the same ID must never share a
	// vault entry. A failed save can then safely discard just its own key.
	ref := "vault:crewbase/schedule-" + id + "-" + ids.New("", 8)
	if err := cs.Set(ref, secret); err != nil {
		if errors.Is(err, credentials.ErrUnsupported) {
			return "", nil
		}
		return "", fmt.Errorf("store webhook secret: %w", err)
	}
	return ref, nil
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
	sort.Slice(out, func(i, k int) bool {
		if out[i].Created.Equal(out[k].Created) {
			return out[i].ID < out[k].ID
		}
		return out[i].Created.Before(out[k].Created)
	})
	return out
}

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
			j.Payload = bytes.Clone(next)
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

func (s *Service) discardSecret(ref string) {
	if ref == "" {
		return
	}
	if cs, ok := s.creds(); ok && cs != nil {
		if err := cs.Delete(ref); err != nil {
			s.c.Log().Warn("could not remove webhook secret", "err", err)
		}
	}
}
