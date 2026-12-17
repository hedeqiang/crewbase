// Package localagent drives installed official coding agent CLIs (Codex,
// Antigravity, Claude Code) as child processes over their official structured
// stdio protocols without touching user credentials or llm.Registry (ADR-0004).
package localagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

const ServiceKey = "localagent"

// AgentInfo describes one supported local CLI agent as reported to the UI.
// It contains zero account, email, plan or quota fields.
type AgentInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Vendor     string `json:"vendor"`
	Binary     string `json:"binary"`
	Installed  bool   `json:"installed"`
	Enabled    bool   `json:"enabled"`
	Path       string `json:"path,omitempty"`
	CustomPath string `json:"customPath,omitempty"`
	LoginHint  string `json:"loginHint,omitempty"`
	Website    string `json:"website,omitempty"`
}

type builtinDef struct {
	id        string
	name      string
	vendor    string
	binary    string
	loginHint string
	website   string
}

var builtinCatalog = []builtinDef{
	{
		id:        agent.LocalClaudeCode,
		name:      "Claude Code",
		vendor:    "claude",
		binary:    "claude",
		loginHint: "claude",
		website:   "https://code.claude.com/docs",
	},
	{
		id:        agent.LocalCodex,
		name:      "Codex",
		vendor:    "codex",
		binary:    "codex",
		loginHint: "codex login",
		website:   "https://developers.openai.com/codex",
	},
	{
		id:        agent.LocalAntigravity,
		name:      "Antigravity",
		vendor:    "antigravity",
		binary:    "agy",
		loginHint: "agy",
		website:   "https://antigravity.google/docs/cli",
	},
}

func findBuiltin(id string) (builtinDef, bool) {
	for _, b := range builtinCatalog {
		if b.id == id {
			return b, true
		}
	}
	return builtinDef{}, false
}

// ItemSetting persists user overrides for one local agent in local-agents.json.
type ItemSetting struct {
	CustomPath string `json:"customPath,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"`
}

type settingsFile struct {
	Agents map[string]ItemSetting `json:"agents,omitempty"`
}

type configStore struct {
	mu   sync.Mutex
	path string
	data settingsFile
	// lookPath can be overridden in unit tests.
	lookPath func(string) (string, error)
}

func newConfigStore(dir string) *configStore {
	s := &configStore{
		lookPath: passiveLookPath,
		data:     settingsFile{Agents: map[string]ItemSetting{}},
	}
	if dir != "" {
		s.path = filepath.Join(dir, "local-agents.json")
		if b, err := os.ReadFile(s.path); err == nil {
			var loaded settingsFile
			if json.Unmarshal(b, &loaded) == nil && loaded.Agents != nil {
				s.data = loaded
			}
		}
	}
	return s
}

func (s *configStore) list() []AgentInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AgentInfo, 0, len(builtinCatalog))
	for _, b := range builtinCatalog {
		out = append(out, s.inspectLocked(b))
	}
	return out
}

func (s *configStore) get(id string) (AgentInfo, bool) {
	b, ok := findBuiltin(id)
	if !ok {
		return AgentInfo{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inspectLocked(b), true
}

func (s *configStore) inspectLocked(b builtinDef) AgentInfo {
	st, configured := s.data.Agents[b.id]
	// The Claude stdio control channel is not a documented public permission
	// contract. Require an explicit local opt-in, including after upgrades.
	if !configured && b.id == agent.LocalClaudeCode {
		st.Disabled = true
	}
	info := AgentInfo{
		ID:         b.id,
		Name:       b.name,
		Vendor:     b.vendor,
		Binary:     b.binary,
		Enabled:    !st.Disabled,
		CustomPath: st.CustomPath,
		LoginHint:  b.loginHint,
		Website:    b.website,
	}
	if st.CustomPath != "" {
		if p, ok := checkExecutable(st.CustomPath); ok {
			info.Installed = true
			info.Path = p
		}
		return info
	}
	look := s.lookPath
	if look == nil {
		look = passiveLookPath
	}
	if p, err := look(b.binary); err == nil && p != "" {
		info.Installed = true
		info.Path = p
	}
	return info
}

func (s *configStore) update(id string, customPath *string, enabled *bool) (AgentInfo, error) {
	b, ok := findBuiltin(id)
	if !ok {
		return AgentInfo{}, fmt.Errorf("unknown local agent %q", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, configured := s.data.Agents[id]
	if !configured && id == agent.LocalClaudeCode {
		cur.Disabled = true
	}
	if customPath != nil {
		cp := strings.TrimSpace(*customPath)
		if cp != "" {
			if strings.HasPrefix(cp, "~/") {
				if home, err := os.UserHomeDir(); err == nil {
					cp = filepath.Join(home, strings.TrimPrefix(cp, "~/"))
				}
			}
			if !filepath.IsAbs(cp) {
				return AgentInfo{}, errors.New("自定义路径必须是绝对路径")
			}
			resolved, ok := checkExecutable(cp)
			if !ok {
				return AgentInfo{}, fmt.Errorf("未找到可执行文件：%s", cp)
			}
			cp = resolved
		}
		cur.CustomPath = cp
	}
	if enabled != nil {
		cur.Disabled = !*enabled
	}
	if s.data.Agents == nil {
		s.data.Agents = map[string]ItemSetting{}
	}
	next := settingsFile{Agents: maps.Clone(s.data.Agents)}
	if cur.CustomPath == "" && !cur.Disabled && id != agent.LocalClaudeCode {
		delete(next.Agents, id)
	} else {
		next.Agents[id] = cur
	}
	if s.path != "" {
		raw, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return AgentInfo{}, err
		}
		if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
			return AgentInfo{}, err
		}
		if err := atomicfile.WriteFile(s.path, append(raw, '\n'), 0o600); err != nil {
			return AgentInfo{}, err
		}
	}
	s.data = next
	return s.inspectLocked(b), nil
}

// passiveLookPath locates binary using PATH and standard user install bin
// folders without ever executing the binary or touching CLI config folders.
func passiveLookPath(binary string) (string, error) {
	if p, err := exec.LookPath(binary); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, nil
		}
		return p, nil
	}
	if runtime.GOOS == "windows" {
		return "", exec.ErrNotFound
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, rel := range []string{
			".local/bin", "bin", ".npm-global/bin", ".bun/bin", ".volta/bin", ".cargo/bin",
			".local/share/mise/shims", ".local/share/pnpm", "Library/pnpm",
			".fnm/aliases/default/bin", "Library/Application Support/fnm/aliases/default/bin",
			".asdf/shims",
		} {
			dirs = append(dirs, filepath.Join(home, rel))
		}
		if entries, err := os.ReadDir(filepath.Join(home, ".nvm", "versions", "node")); err == nil {
			for i := len(entries) - 1; i >= 0; i-- {
				if entries[i].IsDir() {
					dirs = append(dirs, filepath.Join(home, ".nvm", "versions", "node", entries[i].Name(), "bin"))
				}
			}
		}
	}
	for _, d := range dirs {
		if p, ok := checkExecutable(filepath.Join(d, binary)); ok {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

func checkExecutable(p string) (string, bool) {
	clean := filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		clean = r
	}
	st, err := os.Stat(clean)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
		return "", false
	}
	return clean, true
}
