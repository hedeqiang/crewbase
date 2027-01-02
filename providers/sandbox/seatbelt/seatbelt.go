// Package seatbelt is sandbox-seatbelt: the macOS provider of the
// `sandbox` capability. It wraps commands in `sandbox-exec -p <profile>`
// with a profile generated from the per-call policy:
//
//   - file writes are denied everywhere except the writable roots, the temp
//     directories and a few /dev nodes (reads are not restricted: the file
//     sandbox governs file effects, docs/06 §2);
//   - Crewbase's own secret files (vault, token, relay key) can be neither
//     read nor changed;
//   - network is denied unless the policy says open. Seatbelt cannot filter
//     by domain, so an allowlist policy allows the network and reports
//     enforcement "partial".
//
// Paths are passed as -D parameters rather than spliced into the profile,
// so a path can never change the profile's meaning.
package seatbelt

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/sandbox/internal/secrets"
)

// DefaultBinary is the sandbox-exec location on macOS.
const DefaultBinary = "/usr/bin/sandbox-exec"

// Config is the plugin config.
type Config struct {
	// Binary overrides the sandbox-exec path.
	Binary string `json:"binary,omitempty"`
	// ExtraWritable are always-writable paths (e.g. a build cache).
	ExtraWritable []string `json:"extraWritable,omitempty"`
	// Root is the daemon's data directory: its secret files are hidden.
	Root string `json:"root,omitempty"`
	// AllowReadPaths exempts specific host credential paths (e.g. "~/.ssh",
	// "~/.config/gh") from the default sensitive-credential deny-read list.
	// Crewbase's own daemon secrets can never be exempted.
	AllowReadPaths []string `json:"allowReadPaths,omitempty"`
}

// Seatbelt implements sandbox.Sandbox.
type Seatbelt struct {
	binary    string
	extra     []string
	root      string
	allowRead []string

	mu      sync.Mutex
	probed  time.Time
	probeOK bool
	probeE  error
}

// New creates a provider. binary "" uses DefaultBinary.
func New(cfg Config) *Seatbelt {
	if cfg.Binary == "" {
		cfg.Binary = DefaultBinary
	}
	return &Seatbelt{
		binary:    cfg.Binary,
		extra:     cfg.ExtraWritable,
		root:      cfg.Root,
		allowRead: append([]string(nil), cfg.AllowReadPaths...),
	}
}

func (s *Seatbelt) Name() string { return "seatbelt" }

// available probes sandbox-exec once (failures are re-probed after 30s):
// a process that is itself sandboxed cannot apply a nested profile, which
// would otherwise surface as a confusing per-command failure.
func (s *Seatbelt) available(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return sandbox.Unavailable("sandbox-seatbelt requires macOS (running on %s)", runtime.GOOS)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probeOK {
		return nil
	}
	if !s.probed.IsZero() && time.Since(s.probed) < 30*time.Second {
		return s.probeE
	}
	s.probed = time.Now()
	if _, err := os.Stat(s.binary); err != nil {
		s.probeE = sandbox.Unavailable("sandbox-exec not found at %s", s.binary)
		return s.probeE
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, s.binary, "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput()
	if err != nil {
		s.probeE = sandbox.Unavailable("sandbox-exec probe failed: %v %s", err, strings.TrimSpace(string(out)))
		return s.probeE
	}
	s.probeOK, s.probeE = true, nil
	return nil
}

func (s *Seatbelt) Check(ctx context.Context, p sandbox.Policy) (string, error) {
	p = p.Normalize()
	if p.Mode == sandbox.ModeFull {
		return sandbox.EnforcementNone, nil
	}
	if err := s.available(ctx); err != nil {
		return "", err
	}
	if p.Network == sandbox.NetworkAllowlist {
		return sandbox.EnforcementPartial, nil
	}
	return sandbox.EnforcementFull, nil
}

// Profile returns the seatbelt profile and its -D parameters for p.
// Exported for tests and diagnostics.
func (s *Seatbelt) Profile(p sandbox.Policy, env []string) (string, []string) {
	p = p.Normalize()
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	b.WriteString("(deny file-write*)\n")
	b.WriteString(`(allow file-write*
  (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty")
  (literal "/dev/dtracehelper") (regex #"^/dev/fd/[0-9]+$") (regex #"^/dev/ttys[0-9]+$"))
`)
	var roots []string
	if p.Mode == sandbox.ModeWorkspaceWrite {
		roots = append(roots, p.WritableRoots...)
	}
	roots = append(roots, tempDirs(p.Mode, env)...)
	roots = append(roots, s.extra...)
	var params []string
	seen := map[string]bool{}
	n := 0
	for _, r := range roots {
		r = resolve(r)
		if r == "" || r == "/" || seen[r] {
			continue
		}
		seen[r] = true
		key := fmt.Sprintf("WRITABLE_ROOT_%d", n)
		n++
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(allow file-write* (subpath (param %q)))\n", key)
	}
	// Protected roots come last: in seatbelt the last matching rule wins,
	// so they stay read-only even inside an allowed temp dir.
	held := map[string]bool{}
	// Rules match paths, not files: renaming a folder above a protected
	// path (mv .git .gx) would move it out from under its rule, to be
	// rewritten and moved back. The folders between it and the writable
	// root it is in keep their names (what is inside them is still
	// writable).
	hold := func(r string) {
		for d := filepath.Dir(r); d != r && insideAny(d, seen); r, d = d, filepath.Dir(d) {
			if held[d] {
				continue
			}
			held[d] = true
			key := fmt.Sprintf("PROTECTED_DIR_%d", len(held)-1)
			params = append(params, "-D", key+"="+d)
			fmt.Fprintf(&b, "(deny file-write* (literal (param %q)))\n", key)
		}
	}
	for i, r := range p.ProtectedRoots {
		r = resolve(r)
		if r == "" || r == "/" {
			continue
		}
		key := fmt.Sprintf("PROTECTED_ROOT_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(deny file-write* (subpath (param %q)))\n", key)
		hold(r)
	}
	// Host sensitive credential directories/files (~/.ssh, ~/.aws, etc.) are
	// denied read/write by default in confined modes unless explicitly exempted.
	for i, r := range secrets.HostCredentialPaths(env, s.allowRead) {
		key := fmt.Sprintf("DENY_CRED_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(deny file-read* file-write* (subpath (param %q)))\n", key)
		hold(r)
	}
	for i, r := range secrets.AllowedHostReadSymlinks(s.root, env, s.allowRead) {
		key := fmt.Sprintf("ALLOW_CRED_LINK_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(allow file-read* (literal (param %q)))\n", key)
	}
	for i, r := range secrets.AllowedHostReadSubpaths(s.root, env, s.allowRead) {
		key := fmt.Sprintf("ALLOW_CRED_READ_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(allow file-read* (subpath (param %q)))\n", key)
	}
	// Spilled tool outputs live in a host-managed temp directory; sandboxed
	// commands must neither read other sessions' outputs nor tamper with them.
	for i, r := range s.spillBasePaths(env) {
		key := fmt.Sprintf("DENY_SPILL_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(deny file-read* file-write* (subpath (param %q)))\n", key)
		hold(r)
	}
	// Crewbase's own secret files (vault, token, relay key) come last so they
	// can never be read, moved, or uncovered by an allowReadPaths entry.
	for i, r := range s.secretPaths(env) {
		key := fmt.Sprintf("DENY_READ_%d", i)
		params = append(params, "-D", key+"="+r)
		fmt.Fprintf(&b, "(deny file-read* file-write* (subpath (param %q)))\n", key)
		hold(r)
	}
	switch p.Network {
	case sandbox.NetworkOpen, sandbox.NetworkAllowlist:
		// allowlist cannot be filtered by domain here: reported as partial.
	default:
		b.WriteString("(deny network* (remote ip))\n")
		b.WriteString("(deny network* (remote unix-socket))\n")
		b.WriteString(`(allow network-outbound (remote unix-socket (path-literal "/var/run/syslog") (path-literal "/private/var/run/syslog")))` + "\n")
	}
	return b.String(), params
}

func (s *Seatbelt) Confine(ctx context.Context, argv []string, cwd string, env []string, p sandbox.Policy) (sandbox.Confined, error) {
	p = p.Normalize()
	if err := sandbox.Validate(argv, p); err != nil {
		return sandbox.Confined{}, err
	}
	if p.Mode == sandbox.ModeFull {
		return sandbox.Unconfined(argv, env), nil
	}
	enf, err := s.Check(ctx, p)
	if err != nil {
		return sandbox.Confined{}, err
	}
	profile, params := s.Profile(p, env)
	out := []string{s.binary, "-p", profile}
	out = append(out, params...)
	out = append(out, argv...)
	c := sandbox.Confined{
		Argv:        out,
		Env:         append([]string(nil), env...),
		Enforcement: enf,
		BlockedSignatures: []string{
			"Operation not permitted",
			"sandbox-exec:",
			"deny(1)",
		},
	}
	if p.Network == sandbox.NetworkAllowlist {
		c.Limits = append(c.Limits, "seatbelt cannot filter network by domain; allowlist is not enforced")
	}
	if p.Network == sandbox.NetworkNone {
		c.BlockedSignatures = append(c.BlockedSignatures, "Couldn't connect to server", "Failed to connect to", "Network is unreachable")
	}
	return c, nil
}

var (
	darwinTempOnce sync.Once
	darwinTempVal  string
)

// darwinUserTempDir returns macOS's per-user temp directory
// (_CS_DARWIN_USER_TEMP_DIR, typically /var/folders/.../T/), cached once per
// process. When the host sets a custom TMPDIR (e.g. /tmp/...), os.TempDir()
// no longer includes this path, yet macOS tools (mktemp, Foundation, Xcode)
// still resolve it via confstr.
func darwinUserTempDir() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	darwinTempOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output()
		if err != nil {
			return
		}
		if p := strings.TrimSpace(string(out)); p != "" && filepath.IsAbs(p) {
			darwinTempVal = filepath.Clean(p)
		}
	})
	return darwinTempVal
}

// tempDirs lists the system temp directories commands may write to.
// Caller-supplied TMPDIR values are never blindly promoted outside system temp
// directories, and are never added in read-only mode.
func tempDirs(mode string, env []string) []string {
	out := []string{"/private/tmp", "/private/var/tmp", os.TempDir()}
	if d := darwinUserTempDir(); d != "" {
		out = append(out, d)
	}
	if mode == sandbox.ModeReadOnly {
		return out
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok && v != "" && isAllowedTempDir(v) {
			out = append(out, v)
		}
	}
	return out
}

func isAllowedTempDir(v string) bool {
	r := resolve(v)
	if r == "" || r == "/" {
		return false
	}
	bases := []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", os.TempDir()}
	if d := darwinUserTempDir(); d != "" {
		bases = append(bases, d)
	}
	for _, base := range bases {
		br := resolve(base)
		if br == "" || br == "/" {
			continue
		}
		if r == br || strings.HasPrefix(r, br+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// spillBasePaths returns the resolved locations of Crewbase's spilled tool
// output directory under the temp roots allowed for sandboxed commands.
func (s *Seatbelt) spillBasePaths(env []string) []string {
	seen := map[string]bool{}
	names := []string{"crewbase-tool-outputs"}
	if uid := os.Getuid(); uid >= 0 {
		names = append(names, fmt.Sprintf("crewbase-tool-outputs-%d", uid))
	}
	var out []string
	for _, dir := range tempDirs(sandbox.ModeWorkspaceWrite, env) {
		r := resolve(dir)
		if r == "" || r == "/" {
			continue
		}
		for _, name := range names {
			p := filepath.Join(r, name)
			if seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// secretPaths resolves Crewbase's secret storage paths.
func (s *Seatbelt) secretPaths(env []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range secrets.Paths(s.root, env) {
		r := resolve(p)
		if r == "" || r == "/" || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

// resolve makes p absolute and resolves symlinks (seatbelt matches real
// paths: /tmp is /private/tmp). A missing path resolves its parent.
func resolve(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, base := filepath.Split(p)
	if dir == p || dir == "" {
		return p
	}
	if r := resolve(strings.TrimSuffix(dir, "/")); r != "" {
		return filepath.Join(r, base)
	}
	return p
}

var _ sandbox.Sandbox = (*Seatbelt)(nil)

// Plugin provides `sandbox` via macOS sandbox-exec.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/sandbox-seatbelt",
	Description: "macOS sandbox-exec (seatbelt) sandbox: writes confined to writable roots, network denied unless open.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		return c.Provide(sandbox.ServiceKey, New(cfg))
	},
})

// insideAny reports whether dir is strictly inside one of roots.
func insideAny(dir string, roots map[string]bool) bool {
	for r := range roots {
		if strings.HasPrefix(dir, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
