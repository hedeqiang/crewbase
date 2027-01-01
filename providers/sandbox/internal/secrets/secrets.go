// Package secrets names the files and directories a sandboxed command must
// not read:
//
//   - Crewbase's own vault, gateway token and relay key (a command with the
//     token could drive the gateway as the owner and approve its own requests);
//   - Sensitive host user credential directories and files (~/.ssh, ~/.aws,
//     ~/.gnupg, ~/.kube, ~/.netrc, ~/.npmrc, ~/.pypirc, ~/.config/gh,
//     ~/.docker/config.json), unless explicitly exempted via allowRead.
package secrets

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// names are the secret entries of a Crewbase data directory.
var names = []string{"vault", "token", "relay-key.pem"}

// hostCredentialRelPaths are the default host sensitive credential
// directories and files relative to the user's home directory.
var hostCredentialRelPaths = []string{
	".ssh",
	".aws",
	".gnupg",
	".kube",
	".netrc",
	".npmrc",
	".pypirc",
	filepath.Join(".config", "gh"),
	filepath.Join(".docker", "config.json"),
}

// Paths lists the secret paths of every Crewbase data directory known here:
// root (the running daemon's), ~/.crewbase and CREWBASE_HOME, of this process
// and of the command's env. They may not exist, and are not resolved.
func Paths(root string, env []string) []string {
	homes := []string{root}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		homes = append(homes, filepath.Join(h, ".crewbase"))
	}
	homes = append(homes, os.Getenv("CREWBASE_HOME"))
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CREWBASE_HOME="); ok {
			homes = append(homes, v)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, dir := range homes {
		if dir == "" || hasControlChar(dir) {
			continue
		}
		dir, err := filepath.Abs(dir)
		if err != nil || seen[dir] {
			continue
		}
		seen[dir] = true
		for _, name := range names {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out
}

type credMapping struct {
	resolved string
	lexical  string
}

func hostCredentialMappings(env, allowRead []string) []credMapping {
	homes := userHomes(env)
	if len(homes) == 0 {
		return nil
	}
	allowed := normalizeAllowList(allowRead, homes)
	var out []credMapping
	for _, home := range homes {
		realHome := resolvePath(home)
		if realHome == "" || realHome == "/" {
			continue
		}
		if fi, err := os.Stat(realHome); err != nil || !fi.IsDir() {
			continue
		}
		for _, rel := range hostCredentialRelPaths {
			cand := filepath.Join(home, rel)
			// Only emit rules when the target itself or a safe existing parent
			// under home exists, keeping sandbox profiles clean and valid.
			if !hasSafeParent(cand, realHome) {
				continue
			}
			resolved := resolvePath(cand)
			// Guard against malicious symlinks pointing to / or an ancestor of
			// $HOME (e.g. ~/.ssh -> /Users), which would lock out $HOME itself.
			if resolved == "" || resolved == "/" || resolved == realHome || strictlyUnder(realHome, resolved) || hasControlChar(resolved) {
				continue
			}
			lexical := filepath.Join(resolvePath(filepath.Dir(cand)), filepath.Base(cand))
			if isExempt(resolved, allowed) || (lexical != "" && isExempt(lexical, allowed)) {
				continue
			}
			out = append(out, credMapping{resolved: resolved, lexical: lexical})
		}
	}
	return out
}

// HostCredentialPaths returns normalized sensitive host credential paths
// (such as ~/.ssh, ~/.aws, ~/.gnupg, ~/.kube, ~/.netrc, ~/.npmrc, ~/.pypirc,
// ~/.config/gh, ~/.docker/config.json) whose path or safe parent directory
// exists on disk. Entries matching allowRead (equal to or an ancestor of a
// credential path) are omitted.
func HostCredentialPaths(env, allowRead []string) []string {
	mappings := hostCredentialMappings(env, allowRead)
	seen := map[string]bool{}
	var out []string
	for _, m := range mappings {
		if !seen[m.resolved] {
			seen[m.resolved] = true
			out = append(out, m.resolved)
		}
		// If the credential entry is itself a symlink, also cover its
		// symlink location (when safe) so readlink/lstat cannot leak it.
		if m.lexical != m.resolved && m.lexical != "" && m.lexical != "/" && !hasControlChar(m.lexical) && !seen[m.lexical] {
			seen[m.lexical] = true
			out = append(out, m.lexical)
		}
	}
	return out
}

// AllowedHostReadSubpaths returns normalized entries from allowRead that lie
// strictly inside a denied host credential path (e.g. "~/.ssh/known_hosts"),
// excluding anything overlapping Crewbase's own daemon secrets.
func AllowedHostReadSubpaths(root string, env, allowRead []string) []string {
	if len(allowRead) == 0 {
		return nil
	}
	denied := HostCredentialPaths(env, allowRead)
	if len(denied) == 0 {
		return nil
	}
	daemon := resolvedDaemonSecrets(root, env)
	allowed := normalizeAllowList(allowRead, userHomes(env))
	seen := map[string]bool{}
	var out []string
	for _, a := range allowed {
		if a == "" || a == "/" || hasControlChar(a) || seen[a] {
			continue
		}
		if overlapsAny(a, daemon) {
			continue
		}
		for _, d := range denied {
			if strictlyUnder(a, d) {
				seen[a] = true
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// AllowedHostReadSymlinks returns symlink paths of denied host credential
// directories (e.g. ~/.ssh when ~/.ssh is a symlink to another directory)
// that must be traversable via literal read in Seatbelt so that an allowed
// subpath inside them (e.g. ~/.ssh/known_hosts) can be resolved.
func AllowedHostReadSymlinks(root string, env, allowRead []string) []string {
	subs := AllowedHostReadSubpaths(root, env, allowRead)
	if len(subs) == 0 {
		return nil
	}
	mappings := hostCredentialMappings(env, allowRead)
	daemon := resolvedDaemonSecrets(root, env)
	seen := map[string]bool{}
	var out []string
	for _, m := range mappings {
		if m.lexical == "" || m.lexical == m.resolved || seen[m.lexical] || overlapsAny(m.lexical, daemon) {
			continue
		}
		for _, sub := range subs {
			if strictlyUnder(sub, m.resolved) {
				seen[m.lexical] = true
				out = append(out, m.lexical)
				break
			}
		}
	}
	return out
}

// Existing splits the Crewbase secret and default host credential paths that
// exist into directories and files, with symlinks resolved and duplicates
// removed: what a mount can cover.
func Existing(root string, env []string) (dirs, files []string) {
	return ExistingWithAllow(root, env, nil)
}

// ExistingWithAllow is like Existing, exempting host credential paths covered
// by allowRead. Crewbase's own daemon secrets are never exempted. Nested
// directories and files that lie strictly under an already-covered directory
// are omitted so mount-based sandboxes (like bubblewrap) never attempt to
// mount children on top of a read-only tmpfs (which would fail with EROFS).
func ExistingWithAllow(root string, env, allowRead []string) (dirs, files []string) {
	seen := map[string]bool{}
	all := append(Paths(root, env), HostCredentialPaths(env, allowRead)...)
	var rawDirs, rawFiles []string
	for _, p := range all {
		r, err := filepath.EvalSymlinks(p)
		if err != nil || r == "" || r == "/" || seen[r] {
			continue
		}
		st, err := os.Stat(r)
		if err != nil {
			continue
		}
		seen[r] = true
		if st.IsDir() {
			rawDirs = append(rawDirs, r)
		} else {
			rawFiles = append(rawFiles, r)
		}
	}
	// Keep only top-level directories; any directory strictly inside another
	// covered directory is already hidden by the parent empty tmpfs.
	sort.Slice(rawDirs, func(i, j int) bool {
		if len(rawDirs[i]) != len(rawDirs[j]) {
			return len(rawDirs[i]) < len(rawDirs[j])
		}
		return rawDirs[i] < rawDirs[j]
	})
	for _, d := range rawDirs {
		covered := false
		for _, parent := range dirs {
			if strictlyUnder(d, parent) {
				covered = true
				break
			}
		}
		if !covered {
			dirs = append(dirs, d)
		}
	}
	// Omit files already strictly inside any covered directory.
	for _, f := range rawFiles {
		covered := false
		for _, parent := range dirs {
			if strictlyUnder(f, parent) {
				covered = true
				break
			}
		}
		if !covered {
			files = append(files, f)
		}
	}
	return dirs, files
}

func userHomes(env []string) []string {
	var raw []string
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		raw = append(raw, h)
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok && v != "" {
			raw = append(raw, v)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range raw {
		if h == "" || hasControlChar(h) {
			continue
		}
		abs, err := filepath.Abs(h)
		if err != nil || abs == "/" || seen[abs] {
			continue
		}
		seen[abs] = true
		out = append(out, abs)
	}
	return out
}

func normalizeAllowList(allowRead, homes []string) []string {
	if len(allowRead) == 0 {
		return nil
	}
	primaryHome := ""
	if len(homes) > 0 {
		primaryHome = homes[0]
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		r := resolvePath(p)
		if r == "" || r == "/" || hasControlChar(r) || seen[r] {
			return
		}
		seen[r] = true
		out = append(out, r)
	}
	for _, entry := range allowRead {
		entry = strings.TrimSpace(entry)
		if entry == "" || hasControlChar(entry) {
			continue
		}
		if entry == "~" || strings.HasPrefix(entry, "~/") || strings.HasPrefix(entry, `~\`) {
			if primaryHome == "" {
				continue
			}
			for _, h := range homes {
				if entry == "~" {
					add(h)
				} else {
					add(filepath.Join(h, entry[2:]))
				}
			}
			continue
		}
		if !filepath.IsAbs(entry) {
			continue
		}
		add(entry)
	}
	return out
}

func resolvedDaemonSecrets(root string, env []string) []string {
	var out []string
	for _, p := range Paths(root, env) {
		if r := resolvePath(p); r != "" && r != "/" {
			out = append(out, r)
		}
	}
	return out
}

func hasSafeParent(p, realHome string) bool {
	if _, err := os.Lstat(p); err == nil {
		return true
	}
	// Walk up until we hit an existing directory; it must be home or under home.
	for cur := filepath.Dir(p); cur != "" && cur != "/" && cur != filepath.Dir(cur); cur = filepath.Dir(cur) {
		if fi, err := os.Stat(cur); err == nil && fi.IsDir() {
			r := resolvePath(cur)
			return r == realHome || strictlyUnder(r, realHome)
		}
	}
	return false
}

func resolvePath(p string) string {
	if p == "" || !filepath.IsAbs(p) || hasControlChar(p) {
		return ""
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	dir := filepath.Dir(p)
	if dir == p || dir == "" {
		return p
	}
	if r := resolvePath(dir); r != "" {
		return filepath.Join(r, filepath.Base(p))
	}
	return p
}

func isExempt(p string, allowed []string) bool {
	for _, a := range allowed {
		if p == a || strictlyUnder(p, a) {
			return true
		}
	}
	return false
}

func overlapsAny(p string, targets []string) bool {
	for _, t := range targets {
		if p == t || strictlyUnder(p, t) || strictlyUnder(t, p) {
			return true
		}
	}
	return false
}

func strictlyUnder(p, dir string) bool {
	if dir == "" || dir == "/" {
		return false
	}
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}

func hasControlChar(s string) bool {
	return strings.ContainsAny(s, "\x00\r\n")
}
