// Package skills loads skills on demand (C-4). A skill is a folder with a
// SKILL.md (YAML front matter: name, description). Agents only see the
// catalog (name + description) in their system prompt; the full text is
// loaded with the skill_load tool when needed, so skills take no resident
// context. Sources by rank (highest wins on name clash): the agent's
// workspace `skills/`, then configured directories in order.
package skills

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"gopkg.in/yaml.v3"
)

const ServiceKey = "skills"

// Skill is one discovered skill.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version,omitempty"`
	Dir         string `json:"dir"`
	Source      string `json:"source"` // workspace | <configured dir>
	// Agent is the agent whose workspace holds the skill (All only).
	Agent string `json:"agent,omitempty"`
}

// Changed notifies that the catalog changed (no delta).
var Changed = kernel.NewEmit[struct{}]("skills/changed")

// Service is the `skills` service.
type Service struct {
	c      *kernel.Context
	dirs   []string
	agents *agent.Registry

	mu            sync.Mutex
	cache         map[string]cached // dir → scan result
	usage         map[string]*popularity
	pinned        []string
	catalogTokens int
}

type cached struct {
	files  map[string]fileMeta
	skills []Skill
}

type fileMeta struct {
	modified, size int64
	skill          Skill
}

func (s *Service) scan(dir, source string) []Skill {
	s.mu.Lock()
	list, changed := s.scanLocked(dir, source)
	s.mu.Unlock()
	if changed {
		Changed.Emit(s.c, struct{}{})
	}
	return list
}

// Use the same directory snapshot for the cache key and the catalog. Staged
// installs are hidden and must not invalidate it or trigger change events.
func (s *Service) scanLocked(dir, source string) ([]Skill, bool) {
	entries, _ := os.ReadDir(dir)
	prev, had := s.cache[dir]
	next := make(map[string]fileMeta, len(entries))
	changed := false
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		folder := filepath.Join(dir, e.Name())
		info, err := os.Stat(filepath.Join(folder, "SKILL.md"))
		if err != nil {
			continue
		}
		meta, ok := prev.files[folder]
		if !ok || meta.modified != info.ModTime().UnixNano() || meta.size != info.Size() || meta.skill.Source != source {
			changed = true
			meta = fileMeta{modified: info.ModTime().UnixNano(), size: info.Size()}
			// On a miss only parse enough to produce the listing. A single
			// edited file must not reparse every installed skill.
			if sk, _, err := readSkillFile(folder, source, true); err == nil {
				meta.skill = sk
			} else {
				meta.skill.Source = source
			}
		}
		next[folder] = meta
	}
	if had && !changed && len(next) == len(prev.files) {
		return prev.skills, false
	}
	var out []Skill
	// Keep deterministic shadowing even for two same-name folders.
	for _, folder := range slices.Sorted(maps.Keys(next)) {
		if sk := next[folder].skill; sk.Name != "" {
			out = append(out, sk)
		}
	}
	slices.SortStableFunc(out, byName)
	s.cache[dir] = cached{files: next, skills: out}
	return out, had
}

func readSkillFile(dir, source string, metadataOnly bool) (Skill, string, error) {
	f, err := os.Open(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return Skill{}, "", err
	}
	defer f.Close()
	sk, body, err := parse(f, metadataOnly)
	if sk.Name == "" {
		sk.Name = filepath.Base(dir)
	}
	sk.Dir, sk.Source = dir, source
	return sk, body, err
}

// Parse reads the same SKILL.md metadata and instructions for catalog previews,
// installs and agent invocations.
func Parse(r io.Reader) (Skill, string, error) {
	return parse(r, false)
}

func parse(r io.Reader, metadataOnly bool) (Skill, string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 4<<20)
	var fm struct {
		Name, Description, Version string
		Metadata                   struct{ Version string }
	}
	var head, body []string
	inHeader := false
	for line := 0; sc.Scan(); line++ {
		text := sc.Text()
		if line == 0 && strings.TrimSpace(text) == "---" {
			inHeader = true
		} else if !inHeader {
			if metadataOnly {
				if t := strings.TrimSpace(text); t != "" && !strings.HasPrefix(t, "#") {
					fm.Description = t
					break
				}
				continue
			}
			body = append(body, text)
		} else if strings.TrimSpace(text) == "---" {
			inHeader = false
			if err := yaml.Unmarshal([]byte(strings.Join(head, "\n")), &fm); err != nil {
				return Skill{}, "", fmt.Errorf("SKILL.md front matter: %w", err)
			}
			if metadataOnly && fm.Description != "" {
				break
			}
		} else {
			head = append(head, text)
		}
	}
	if err := sc.Err(); err != nil {
		return Skill{}, "", err
	}
	if inHeader {
		return Skill{}, "", errors.New("unterminated SKILL.md front matter")
	}
	if fm.Description == "" {
		for _, line := range body {
			if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
				fm.Description = t
				break
			}
		}
	}
	version := strings.TrimSpace(fm.Version)
	if version == "" {
		version = strings.TrimSpace(fm.Metadata.Version)
	}
	sk := Skill{Name: strings.TrimSpace(fm.Name), Description: strings.Join(strings.Fields(fm.Description), " "), Version: version}
	return sk, strings.TrimSpace(strings.Join(body, "\n")), nil
}

func byName(a, b Skill) int { return strings.Compare(a.Name, b.Name) }

// Resolve name clashes once, in priority order. Only listing needs a sort.
func (s *Service) visible(agentID string) map[string]Skill {
	out := make(map[string]Skill)
	add := func(skills []Skill) {
		for _, sk := range skills {
			if _, exists := out[sk.Name]; !exists {
				out[sk.Name] = sk
			}
		}
	}
	if a, ok := s.agents.Get(agentID); ok {
		add(s.scan(filepath.Join(a.Workspace(), "skills"), "workspace"))
	}
	for _, d := range s.dirs {
		add(s.scan(d, d))
	}
	return out
}

// List returns skills visible to the agent ("" = global only), sorted by name.
func (s *Service) List(agentID string) []Skill {
	return slices.SortedFunc(maps.Values(s.visible(agentID)), byName)
}

// Load returns a skill's full text and its other files.
func (s *Service) Load(agentID, name string) (Skill, string, []string, error) {
	sk, ok := s.visible(agentID)[name]
	if !ok {
		return Skill{}, "", nil, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	return s.load(sk)
}

func (s *Service) load(sk Skill) (Skill, string, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, body, err := readSkillFile(sk.Dir, sk.Source, false)
	if err != nil {
		return sk, "", nil, err
	}
	if current.Name != sk.Name {
		return Skill{}, "", nil, ErrNotFound
	}
	var files []string
	_ = filepath.WalkDir(sk.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, _ := filepath.Rel(sk.Dir, p); rel != "SKILL.md" && rel != OriginFile {
			files = append(files, rel)
			if len(files) == 100 {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return current, body, files, nil
}

// All returns every installed skill: the configured directories (shared by
// all agents) and each agent's workspace skills (Agent set). Unlike List it
// does not resolve name clashes, so a settings page can show both copies.
func (s *Service) All() []Skill {
	var out []Skill
	for _, d := range s.dirs {
		out = append(out, s.scan(d, d)...)
	}
	for _, a := range s.agents.List() {
		for _, sk := range s.scan(filepath.Join(a.Workspace(), "skills"), "workspace") {
			sk.Agent = a.ID()
			out = append(out, sk)
		}
	}
	return out
}

// Errors of Install and Remove.
var (
	ErrInvalid  = errors.New("invalid skill")
	ErrExists   = errors.New("skill already installed")
	ErrNotFound = errors.New("skill not found")
)

// installDir is where Install writes and Remove deletes: the agent's
// workspace skills/ for an agent, else the first configured directory
// (${root}/skills). Other configured directories are the person's own and
// are never written to.
func (s *Service) installDir(agentID string) (dir, source string, err error) {
	if agentID != "" {
		a, ok := s.agents.Get(agentID)
		if !ok {
			return "", "", fmt.Errorf("unknown agent %q", agentID)
		}
		return filepath.Join(a.Workspace(), "skills"), "workspace", nil
	}
	if len(s.dirs) == 0 {
		return "", "", errors.New("no skills directory is configured")
	}
	return s.dirs[0], s.dirs[0], nil
}

var folderRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Install writes a skill folder <name>/ holding files (slash-separated
// relative paths, at least SKILL.md) for agentID ("" = every agent). It
// never overwrites: a skill of that name already there is ErrExists.
func (s *Service) Install(agentID, name string, files map[string][]byte) (Skill, error) {
	return s.InstallAs(agentID, files, func(string) string { return name })
}

// InstallAs lets an importer derive a folder from the parsed SKILL.md name.
func (s *Service) InstallAs(agentID string, files map[string][]byte, folder func(string) string) (Skill, error) {
	return s.write(agentID, files, folder, false)
}

// OriginFile records where a skill was installed from for catalog updates.
const OriginFile = ".crewbase-origin.json"

// Replace publishes an update only after the new skill has been parsed.
func (s *Service) Replace(agentID, name string, files map[string][]byte) (Skill, error) {
	return s.write(agentID, files, func(string) string { return name }, true)
}

// Serialize publication with catalog scans. Notify once, outside the lock,
// so a listener can immediately read the new catalog.
func (s *Service) edit(root, source string, apply func([]Skill) error) error {
	s.mu.Lock()
	list, changed := s.scanLocked(root, source)
	err := apply(list)
	if err == nil {
		delete(s.cache, root)
	}
	s.mu.Unlock()
	if err == nil || changed {
		Changed.Emit(s.c, struct{}{})
	}
	return err
}

func (s *Service) write(agentID string, files map[string][]byte, folder func(string) string, replace bool) (Skill, error) {
	content, ok := files["SKILL.md"]
	if !ok {
		return Skill{}, fmt.Errorf("%w: missing SKILL.md", ErrInvalid)
	}
	sk, _, err := Parse(bytes.NewReader(content))
	if err != nil {
		return Skill{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	name := folder(sk.Name)
	if !folderRe.MatchString(name) {
		return Skill{}, fmt.Errorf("%w: bad skill name %q", ErrInvalid, name)
	}
	if sk.Name == "" {
		sk.Name = name
	}
	root, source, err := s.installDir(agentID)
	if err != nil {
		return Skill{}, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return Skill{}, err
	}
	tmp, err := os.MkdirTemp(root, ".install-")
	if err != nil {
		return Skill{}, err
	}
	defer os.RemoveAll(tmp)
	for rel, b := range files {
		local, err := filepath.Localize(rel)
		if err != nil {
			return Skill{}, fmt.Errorf("%w: bad file path %q", ErrInvalid, rel)
		}
		p := filepath.Join(tmp, local)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return Skill{}, err
		}
		// Two distinct archive names can refer to one file on this volume.
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, os.ErrExist) {
			return Skill{}, fmt.Errorf("%w: duplicate path %q", ErrInvalid, rel)
		}
		if err != nil {
			return Skill{}, err
		}
		_, err = f.Write(b)
		if err := errors.Join(err, f.Close()); err != nil {
			return Skill{}, err
		}
	}
	dir := filepath.Join(root, name)
	sk.Dir, sk.Source, sk.Agent = dir, source, agentID
	err = s.edit(root, source, func(list []Skill) error {
		for _, existing := range list {
			if existing.Name == sk.Name && existing.Dir != dir {
				return ErrExists
			}
		}
		fi, err := os.Lstat(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !replace {
			if fi != nil {
				return ErrExists
			}
			return os.Rename(tmp, dir)
		}
		if fi == nil || !fi.IsDir() {
			return ErrNotFound
		}
		old := tmp + "-previous"
		if err := os.Rename(dir, old); err != nil {
			return err
		}
		if err := os.Rename(tmp, dir); err != nil {
			return errors.Join(err, os.Rename(old, dir))
		}
		_ = os.RemoveAll(old)
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	return sk, nil
}

// Remove deletes a skill from its writable directory.
func (s *Service) Remove(agentID, name string) error {
	root, source, err := s.installDir(agentID)
	if err != nil {
		return err
	}
	return s.edit(root, source, func(list []Skill) error {
		for _, sk := range list {
			if sk.Name == name {
				return os.RemoveAll(sk.Dir)
			}
		}
		return ErrNotFound
	})
}

// slashRe is "/name" opening a message (how people pick a skill where
// there is no menu, such as Telegram or Feishu).
var slashRe = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9._-]{0,127})(?:\s+|$)`)

func instructions(sk Skill, body string, files []string) string {
	text := fmt.Sprintf("Folder: %s\n\n%s", sk.Dir, body)
	if len(files) > 0 {
		text += "\n\nOther files in this skill (read them with read_file if needed):\n- " + strings.Join(files, "\n- ")
	}
	return text
}

func (s *Service) resolve(in *agentloop.UseRequest) error {
	var index map[string]Skill
	if len(in.Use) == 0 {
		m := slashRe.FindStringSubmatch(in.Text)
		if m == nil {
			return nil
		}
		index = s.visible(in.Agent)
		if _, ok := index[m[1]]; !ok {
			return nil
		}
		in.Use = []session.Invoke{{Kind: session.InvokeSkill, Name: m[1]}}
		in.Text = strings.TrimSpace(in.Text[len(m[0]):])
	}
	// Duplicate picks in one message only need one copy.
	seen := map[string]bool{}
	in.Use = slices.DeleteFunc(slices.Clone(in.Use), func(u session.Invoke) bool {
		if u.Kind != session.InvokeSkill {
			return false
		}
		if seen[u.Name] {
			return true
		}
		seen[u.Name] = true
		return false
	})
	for i, u := range in.Use {
		if u.Kind != session.InvokeSkill || u.Text != "" {
			continue
		}
		if index == nil {
			index = s.visible(in.Agent)
		}
		sk, ok := index[u.Name]
		if !ok {
			return fmt.Errorf("skill %q is not available to this agent", u.Name)
		}
		current, body, files, err := s.load(sk)
		if err != nil {
			return err
		}
		text, err := instructionPage(current, body, files, 1)
		if err != nil {
			return err
		}
		s.noteUse(in.Agent, current)
		in.Use[i].Text = text
	}
	return nil
}

// Config of the skills plugin.
type Config struct {
	// CatalogTokens bounds the resident directory. Pinned names have first claim.
	CatalogTokens int      `json:"catalogTokens,omitempty"`
	Pinned        []string `json:"pinned,omitempty"`
	Dirs          []string `json:"dirs"` // e.g. ["${root}/skills"]
}

// Plugin provides on-demand skills.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/skills",
	Inject:      []string{agent.ServiceKey, prompt.ServiceKey, tools.ServiceKey},
	Description: "Skills (SKILL.md folders) loaded on demand; only the catalog is resident.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		for _, d := range cfg.Dirs {
			_ = os.MkdirAll(d, 0o755)
		}
		s := &Service{c: c, dirs: cfg.Dirs, pinned: cfg.Pinned, catalogTokens: cfg.CatalogTokens, agents: kernel.Use[*agent.Registry](c, agent.ServiceKey), cache: map[string]cached{}}
		kernel.Use[*prompt.Assembler](c, prompt.ServiceKey).Register(c, &prompt.Fragment{
			Name: "skills-catalog", Order: 30, Render: s.render,
		})
		// a skill picked with / is loaded when its turn starts (and recorded
		// with the message, see session.Invoke)
		agentloop.ResolveUse.Use(c, func(ctx context.Context, r *agentloop.UseRequest, next kernel.Next[*agentloop.UseRequest, *agentloop.UseRequest]) (*agentloop.UseRequest, error) {
			if err := s.resolve(r); err != nil {
				return nil, err
			}
			return next(ctx, r)
		})
		kernel.Use[*tools.Registry](c, tools.ServiceKey).Register(c, s.skillTool())
		agent.Deleted.Listen(c, func(id string) { s.mu.Lock(); delete(s.usage, id); s.mu.Unlock() })
		// Notify changes without a watcher dependency: a light poll.
		c.Go(func(ctx context.Context) {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					for _, d := range s.dirs {
						s.scan(d, d)
					}
				}
			}
		})
		return c.Provide(ServiceKey, s)
	},
})
