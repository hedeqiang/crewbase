package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// SecretBackend abstracts credential storage (iOS Keychain via mygo.Secrets in
// production, or an in-memory/file fallback in unit tests).
type SecretBackend interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

type mygoSecrets struct{}

func (mygoSecrets) Set(key string, value []byte) error { return mygo.Secrets.Set(key, value) }
func (mygoSecrets) Get(key string) ([]byte, error)     { return mygo.Secrets.Get(key) }
func (mygoSecrets) Delete(key string) error            { return mygo.Secrets.Delete(key) }

// HostProfile describes one paired Crewbase host (LAN direct or E2E Relay).
type HostProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Mode            string `json:"mode"`              // "lan" | "relay"
	URL             string `json:"url"`               // LAN base URL or Relay server base URL
	HostID          string `json:"hostId,omitempty"`  // Relay host id
	HostKey         string `json:"hostKey,omitempty"` // Relay static P-256 public key (base64url)
	DeviceID        string `json:"deviceId,omitempty"`
	DeviceName      string `json:"deviceName,omitempty"`
	Tier            string `json:"tier,omitempty"` // "mobile" | "desktop"
	AddedAt         string `json:"addedAt"`
	LastConnectedAt string `json:"lastConnectedAt,omitempty"`
}

type persistedState struct {
	ActiveHostID  string        `json:"activeHostId,omitempty"`
	BiometricLock bool          `json:"biometricLock,omitempty"`
	Hosts         []HostProfile `json:"hosts"`
}

// HostStore persists paired Crewbase hosts on disk while storing every Bearer
// token in the platform Keychain (iOS Keychain / macOS Keychain / Android Keystore).
type HostStore struct {
	dir     string
	secrets SecretBackend

	mu             sync.RWMutex
	st             persistedState
	fallbackTokens map[string]string // used only if SecretBackend reports ErrUnsupported
}

func newHostStore(dir string, secrets SecretBackend) (*HostStore, error) {
	if dir == "" {
		if d, err := mygo.App.Path(mygo.PathUserData); err == nil && d != "" {
			dir = d
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".crewbase-mobile")
		} else {
			dir = ".crewbase-mobile"
		}
	}
	if secrets == nil {
		secrets = mygoSecrets{}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	hs := &HostStore{
		dir:            dir,
		secrets:        secrets,
		fallbackTokens: map[string]string{},
	}
	hs.load()
	return hs, nil
}

func (s *HostStore) statePath() string  { return filepath.Join(s.dir, "hosts.json") }
func (s *HostStore) tokensPath() string { return filepath.Join(s.dir, "tokens.fallback.json") }

func (s *HostStore) load() {
	if b, err := os.ReadFile(s.statePath()); err == nil {
		_ = json.Unmarshal(b, &s.st)
	}
	if b, err := os.ReadFile(s.tokensPath()); err == nil {
		_ = json.Unmarshal(b, &s.fallbackTokens)
	}
}

func (s *HostStore) saveLocked() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.statePath())
}

func (s *HostStore) saveFallbackTokensLocked() {
	if len(s.fallbackTokens) == 0 {
		_ = os.Remove(s.tokensPath())
		return
	}
	if b, err := json.Marshal(s.fallbackTokens); err == nil {
		tmp := s.tokensPath() + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, s.tokensPath())
		}
	}
}

func secretKeyForHost(id string) string { return "host-token:" + id }

func (s *HostStore) setToken(id, token string) error {
	if err := s.secrets.Set(secretKeyForHost(id), []byte(token)); err == nil {
		s.mu.Lock()
		delete(s.fallbackTokens, id)
		s.saveFallbackTokensLocked()
		s.mu.Unlock()
		return nil
	} else if !errors.Is(err, errors.ErrUnsupported) {
		// On simulators or unsigned dev runs without keychain entitlements,
		// gracefully fall back to a 0600 private file inside the app sandbox.
		s.mu.Lock()
		s.fallbackTokens[id] = token
		s.saveFallbackTokensLocked()
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	s.fallbackTokens[id] = token
	s.saveFallbackTokensLocked()
	s.mu.Unlock()
	return nil
}

// Token resolves the stored Bearer token for host id from Keychain (or sandbox fallback).
func (s *HostStore) Token(id string) string {
	if id == "" {
		return ""
	}
	if b, err := s.secrets.Get(secretKeyForHost(id)); err == nil && len(b) > 0 {
		return strings.TrimSpace(string(b))
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return strings.TrimSpace(s.fallbackTokens[id])
}

func newHostID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "h_" + hex.EncodeToString(b[:])
}

// Upsert saves or updates a paired host profile and its Keychain token, making it active.
func (s *HostStore) Upsert(p HostProfile, token string) (HostProfile, error) {
	p.URL = strings.TrimRight(strings.TrimSpace(p.URL), "/")
	p.Name = strings.TrimSpace(p.Name)
	if p.Mode != "relay" {
		p.Mode = "lan"
	}
	if p.Name == "" {
		p.Name = defaultHostName(p)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if p.AddedAt == "" {
		p.AddedAt = now
	}
	p.LastConnectedAt = now

	s.mu.Lock()
	// Deduplicate by exact endpoint (LAN URL or Relay URL + HostID)
	idx := -1
	for i, existing := range s.st.Hosts {
		if p.ID != "" && existing.ID == p.ID {
			idx = i
			break
		}
		if existing.Mode == p.Mode && strings.EqualFold(existing.URL, p.URL) && existing.HostID == p.HostID {
			idx = i
			p.ID = existing.ID
			p.AddedAt = existing.AddedAt
			break
		}
	}
	if p.ID == "" {
		p.ID = newHostID()
	}
	if idx >= 0 {
		s.st.Hosts[idx] = p
	} else {
		s.st.Hosts = append(s.st.Hosts, p)
	}
	s.st.ActiveHostID = p.ID
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return HostProfile{}, err
	}
	if strings.TrimSpace(token) != "" {
		_ = s.setToken(p.ID, strings.TrimSpace(token))
	}
	return p, nil
}

// List returns all saved hosts sorted with the most recently connected first.
func (s *HostStore) List() []HostProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]HostProfile, len(s.st.Hosts))
	copy(out, s.st.Hosts)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID == s.st.ActiveHostID {
			return true
		}
		if out[j].ID == s.st.ActiveHostID {
			return false
		}
		return out[i].LastConnectedAt > out[j].LastConnectedAt
	})
	return out
}

// Active returns the currently selected host profile, if any.
func (s *HostStore) Active() (HostProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.st.Hosts {
		if h.ID == s.st.ActiveHostID {
			return h, true
		}
	}
	if len(s.st.Hosts) > 0 {
		return s.st.Hosts[0], true
	}
	return HostProfile{}, false
}

// SetActive selects another saved host by ID.
func (s *HostStore) SetActive(id string) (HostProfile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Hosts {
		if s.st.Hosts[i].ID == id {
			s.st.ActiveHostID = id
			s.st.Hosts[i].LastConnectedAt = time.Now().UTC().Format(time.RFC3339)
			_ = s.saveLocked()
			return s.st.Hosts[i], true
		}
	}
	return HostProfile{}, false
}

// Remove deletes a saved host and wipes its token from Keychain.
func (s *HostStore) Remove(id string) error {
	s.mu.Lock()
	kept := make([]HostProfile, 0, len(s.st.Hosts))
	for _, h := range s.st.Hosts {
		if h.ID != id {
			kept = append(kept, h)
		}
	}
	s.st.Hosts = kept
	if s.st.ActiveHostID == id {
		if len(kept) > 0 {
			s.st.ActiveHostID = kept[0].ID
		} else {
			s.st.ActiveHostID = ""
		}
	}
	delete(s.fallbackTokens, id)
	s.saveFallbackTokensLocked()
	err := s.saveLocked()
	s.mu.Unlock()
	_ = s.secrets.Delete(secretKeyForHost(id))
	return err
}

func (s *HostStore) BiometricLock() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st.BiometricLock
}

func (s *HostStore) SetBiometricLock(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.BiometricLock = on
	return s.saveLocked()
}

func defaultHostName(p HostProfile) string {
	if p.Mode == "relay" {
		if len(p.HostID) >= 8 {
			return "Crewbase 中继 (" + p.HostID[:8] + ")"
		}
		return "Crewbase 远程主机"
	}
	u := strings.TrimPrefix(strings.TrimPrefix(p.URL, "https://"), "http://")
	if u != "" {
		return u
	}
	return "Crewbase 主机"
}
