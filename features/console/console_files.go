package console

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
)

// fileEntry is one row of a workspace folder listing.
type fileEntry struct {
	Name     string    `json:"name"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// Index: a folder with an index.html (the files panel offers 预览)
	Index bool `json:"index,omitempty"`
	// Project: a folder with a package.json (a Vite / React / Vue app
	// that runs through its dev server, not as plain files)
	Project bool `json:"project,omitempty"`
}

// listFiles lists one folder of an agent's workspace.
func (h *handlers) listFiles(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	p, err := resolveIn(a.Workspace(), r.HTTP.URL.Query().Get("path"))
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	des, err := os.ReadDir(p)
	if err != nil {
		return nil, gateway.NotFound()
	}
	out := []fileEntry{}
	for _, d := range des {
		if d.Name() == "agent.json" || d.Name() == "browser" || d.Name() == ".remote" || d.Name() == ".git" || d.Name() == ".DS_Store" {
			continue // internal (agent.json: spec of older versions, migrated out at start)
		}
		info, err := d.Info()
		if err != nil {
			continue
		}
		e := fileEntry{Name: d.Name(), Dir: d.IsDir(), Size: info.Size(), Modified: info.ModTime()}
		if e.Dir {
			if fi, err := os.Stat(filepath.Join(p, d.Name(), "index.html")); err == nil && fi.Mode().IsRegular() {
				e.Index = true
			}
			if fi, err := os.Stat(filepath.Join(p, d.Name(), "package.json")); err == nil && fi.Mode().IsRegular() {
				e.Project = true
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	return map[string]any{"entries": out}, nil
}

// searchFiles finds workspace files by name (recent first without a query).
func (h *handlers) searchFiles(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	rootDir := a.Workspace()
	q := strings.ToLower(strings.TrimSpace(r.HTTP.URL.Query().Get("q")))
	limit := 24
	if s := r.HTTP.URL.Query().Get("limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	type fileHit struct {
		Path     string    `json:"path"`
		Name     string    `json:"name"`
		Size     int64     `json:"size"`
		Modified time.Time `json:"modified"`
		rank     int
	}
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "dist": true, "build": true,
		"target": true, ".venv": true, "__pycache__": true, ".next": true,
		".cache": true, "vendor": true, ".remote": true, "browser": true,
	}
	var hits []fileHit
	visited := 0
	const maxWalk = 4000
	_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == rootDir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if name == "agent.json" || name == ".DS_Store" {
			return nil
		}
		visited++
		if visited > maxWalk {
			return fs.SkipAll
		}
		rel, err := filepath.Rel(rootDir, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		rank := 3
		if q != "" {
			lname := strings.ToLower(name)
			lrel := strings.ToLower(rel)
			switch {
			case lname == q:
				rank = 0
			case strings.HasPrefix(lname, q):
				rank = 1
			case strings.Contains(lname, q):
				rank = 2
			case strings.Contains(lrel, q):
				rank = 3
			default:
				return nil
			}
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		hits = append(hits, fileHit{Path: rel, Name: name, Size: info.Size(), Modified: info.ModTime(), rank: rank})
		return nil
	})
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		if q == "" && !hits[i].Modified.Equal(hits[j].Modified) {
			return hits[i].Modified.After(hits[j].Modified)
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return map[string]any{"files": hits}, nil
}

// readFile returns one workspace file (up to maxFileBytes).
func (h *handlers) readFile(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	rel := r.HTTP.URL.Query().Get("path")
	p, err := resolveIn(a.Workspace(), rel)
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return nil, gateway.NotFound()
	}
	if info.Size() > maxFileBytes {
		return map[string]any{"path": rel, "size": info.Size(), "tooLarge": true}, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": rel, "size": info.Size(), "content": string(b), "binary": !utf8ish(b)}, nil
}

// validateWriteFile checks a file PUT body.
func (h *handlers) validateWriteFile(r *gateway.Request) error {
	var b struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := r.Decode(&b); err != nil {
		return err
	}
	if b.Path == "" || len(b.Content) > maxFileBytes {
		return gateway.BadRequest("path is required and content must be under 1 MiB")
	}
	return nil
}

// writeFile replaces a workspace file atomically, through an os.Root so
// it cannot escape the workspace.
func (h *handlers) writeFile(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	_ = r.Decode(&b)
	p, err := resolveIn(a.Workspace(), b.Path)
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	rootReal, err := filepath.EvalSymlinks(a.Workspace())
	if err != nil {
		return nil, err
	}
	relPath, err := filepath.Rel(rootReal, p)
	if err != nil || relPath == "." || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
		return nil, gateway.BadRequest("path is outside the workspace")
	}
	root, err := os.OpenRoot(rootReal)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if dir := filepath.Dir(relPath); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	tmpRel := filepath.Join(filepath.Dir(relPath), "."+filepath.Base(relPath)+".crewbase-tmp-"+hex.EncodeToString(rnd[:]))
	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = root.Remove(tmpRel)
		}
	}()
	if _, err := f.WriteString(b.Content); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := root.Rename(tmpRel, relPath); err != nil {
		return nil, err
	}
	ok = true
	return map[string]any{"path": b.Path, "size": len(b.Content)}, nil
}
