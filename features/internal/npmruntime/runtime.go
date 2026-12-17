// Package npmruntime installs self-contained npm CLIs for the desktop plugins.
package npmruntime

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runtime owns the installation directory and Node requirements of one app.
type Runtime struct {
	Package, Dir, Registry string
	Entry                  string
	Bins                   []string
	NodePath               string
	MinNode                [3]int

	mu      sync.Mutex
	node    NodeInfo
	checked time.Time
}

type Module struct {
	Dir, Version, Script string
}

const maxTarball = 256 << 20

type release struct {
	Version, Tarball, Integrity string
}

var versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

func (r *Runtime) Latest(ctx context.Context) (string, error) {
	rel, err := r.lookup(ctx, "")
	return rel.Version, err
}

func (r *Runtime) lookup(ctx context.Context, version string) (release, error) {
	registry := r.Registry
	if registry == "" {
		registry = "https://registry.npmjs.org"
	}
	u := strings.TrimRight(registry, "/") + "/" + url.PathEscape(r.Package)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json; q=1.0, application/json; q=0.8")
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return release{}, fmt.Errorf("the npm registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("the npm registry answered %d for %s", resp.StatusCode, r.Package)
	}
	var doc struct {
		Tags     map[string]string `json:"dist-tags"`
		Versions map[string]struct {
			Dist struct {
				Tarball   string `json:"tarball"`
				Integrity string `json:"integrity"`
			} `json:"dist"`
		} `json:"versions"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&doc); err != nil {
		return release{}, fmt.Errorf("the npm registry: %w", err)
	}
	if version == "" {
		version = doc.Tags["latest"]
	}
	v, ok := doc.Versions[version]
	if !ok || !versionRe.MatchString(version) {
		return release{}, fmt.Errorf("%s has no version %q", r.Package, version)
	}
	if !strings.HasPrefix(v.Dist.Integrity, "sha512-") {
		return release{}, fmt.Errorf("%s %s publishes no sha512 integrity digest; not installing it", r.Package, version)
	}
	return release{Version: version, Tarball: v.Dist.Tarball, Integrity: v.Dist.Integrity}, nil
}

// Install verifies the requested release before publishing it under its version.
func (r *Runtime) Install(ctx context.Context, version string) (string, error) {
	if node := r.Node(ctx); !node.OK {
		return "", errors.New(node.Problem)
	}
	rel, err := r.lookup(ctx, version)
	if err != nil {
		return "", err
	}
	if err := r.install(ctx, rel); err != nil {
		return "", err
	}
	return rel.Version, nil
}

func (r *Runtime) install(ctx context.Context, rel release) error {
	apps := r.Dir
	dest := filepath.Join(apps, rel.Version)
	if _, err := r.resolve(dest, rel.Version); err == nil {
		return nil
	}
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.Tarball, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return fmt.Errorf("download %s %s: %w", r.Package, rel.Version, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s %s: HTTP %d", r.Package, rel.Version, resp.StatusCode)
	}
	tmp, err := os.CreateTemp(apps, ".download-*.tgz")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha512.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxTarball+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download %s %s: %w", r.Package, rel.Version, err)
	}
	if n > maxTarball {
		return fmt.Errorf("%s %s is larger than %d MB; not installing it", r.Package, rel.Version, maxTarball>>20)
	}
	want, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(rel.Integrity, "sha512-"))
	if err != nil || string(want) != string(h.Sum(nil)) {
		return fmt.Errorf("the download of %s %s does not match its published sha512 digest; nothing was installed", r.Package, rel.Version)
	}
	stage, err := os.MkdirTemp(apps, ".unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := untar(tmp.Name(), stage); err != nil {
		return fmt.Errorf("unpack %s %s: %w", r.Package, rel.Version, err)
	}
	root := filepath.Join(stage, "package")
	if _, err := r.resolve(root, rel.Version); err != nil {
		return fmt.Errorf("%s %s is not a runtime: %v", r.Package, rel.Version, err)
	}
	return os.Rename(root, dest)
}

// untar extracts regular files and directories safely inside dir.
func untar(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(strings.TrimPrefix(hd.Name, "./"))
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") {
			return fmt.Errorf("unsafe path %q in the archive", hd.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch hd.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += hd.Size
			if total > 1<<30 {
				return errors.New("the archive unpacks to more than 1 GB")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hd.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(tr, hd.Size))
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}

// Resolve reads a single manifest for both the CLI entrypoint and bridge metadata.
func (r *Runtime) Resolve(version string) Module {
	if !versionRe.MatchString(version) {
		return Module{}
	}
	m, _ := r.resolve(filepath.Join(r.Dir, version), version)
	return m
}

func (r *Runtime) resolve(dir, version string) (Module, error) {
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return Module{}, err
	}
	var p struct {
		Name, Version string
		Bin           map[string]string
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return Module{}, err
	}
	if p.Name != r.Package || p.Version != version {
		return Module{}, fmt.Errorf("package.json declares %s@%s, expected %s@%s", p.Name, p.Version, r.Package, version)
	}
	paths := make([]string, 0, len(r.Bins)+1)
	for _, name := range r.Bins {
		if path := p.Bin[name]; path != "" {
			paths = append(paths, path)
		}
	}
	for _, path := range append(paths, r.Entry) {
		if !filepath.IsLocal(path) {
			continue
		}
		script := filepath.Join(dir, path)
		if st, err := os.Stat(script); err == nil && st.Mode().IsRegular() {
			return Module{Dir: dir, Version: p.Version, Script: script}, nil
		}
	}
	return Module{}, fmt.Errorf("no %s CLI entrypoint (%s)", r.Package, r.Entry)
}

func (r *Runtime) Installed() []string {
	entries, _ := os.ReadDir(r.Dir)
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && r.Resolve(e.Name()).Script != "" {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return newer(out[i], out[j]) })
	return out
}

// Prune keeps the selected release and one other installed release.
func (r *Runtime) Prune(keep string) {
	spare := true
	for _, v := range r.Installed() {
		if v == keep {
			continue
		}
		if spare {
			spare = false
			continue
		}
		_ = os.RemoveAll(filepath.Join(r.Dir, v))
	}
}
