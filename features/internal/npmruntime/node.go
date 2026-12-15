package npmruntime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func newer(a, b string) bool {
	pa, pb := parts(a), parts(b)
	return slices.Compare(pa[:], pb[:]) > 0
}

func parts(v string) [3]int {
	var out [3]int
	core, _, _ := strings.Cut(v, "-")
	for i, s := range strings.SplitN(core, ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}

// NodeInfo describes the Node.js binary used by a runtime.
type NodeInfo struct {
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	OK      bool   `json:"ok"`
	Problem string `json:"problem,omitempty"`
}

// Node caches only successful PATH probes, separately for each app's
// minimum version. A cancelled settings request cannot cache a failure.
func (r *Runtime) Node(ctx context.Context) NodeInfo {
	if r.NodePath != "" {
		return r.checkNode(ctx, r.NodePath)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.node.OK && time.Since(r.checked) < 30*time.Second {
		return r.node
	}
	r.node, r.checked = r.searchNode(ctx, nodeCandidates()), time.Now()
	return r.node
}

func (r *Runtime) searchNode(ctx context.Context, cands []string) NodeInfo {
	var first NodeInfo
	for _, p := range cands {
		if ctx.Err() != nil {
			return NodeInfo{Problem: ctx.Err().Error()}
		}
		n := r.checkNode(ctx, p)
		if n.OK {
			return n
		}
		if first.Path == "" {
			first = n
		}
	}
	if first.Path == "" {
		return NodeInfo{Problem: fmt.Sprintf("Node.js is not installed (%s needs Node %d.%d or later)", r.Package, r.MinNode[0], r.MinNode[1])}
	}
	return first
}

func nodeCandidates() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	nodeName := "node"
	if runtime.GOOS == "windows" {
		nodeName = "node.exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" {
			add(filepath.Join(dir, nodeName))
		}
	}
	add("/opt/homebrew/bin/node")
	add("/usr/local/bin/node")
	globs := []string{"/opt/homebrew/opt/node*/bin/node", "/usr/local/opt/node*/bin/node"}
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, ".volta", "bin", "node"))
		globs = append(globs,
			filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node"),
			filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin", "node"),
			filepath.Join(home, "Library", "Application Support", "fnm", "node-versions", "*", "installation", "bin", "node"),
			filepath.Join(home, ".local", "share", "mise", "installs", "node", "*", "bin", "node"),
			filepath.Join(home, ".asdf", "installs", "nodejs", "*", "bin", "node"))
	}
	for _, g := range globs {
		ms, _ := filepath.Glob(g)
		sort.Slice(ms, func(i, j int) bool {
			a, b := verIn(ms[i]), verIn(ms[j])
			return newer(a, b) || (a == b && ms[i] > ms[j])
		})
		for _, m := range ms {
			add(m)
		}
	}
	return out
}

var verInRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

func verIn(p string) string {
	if m := verInRe.FindString(p); m != "" {
		return m
	}
	if i := strings.Index(p, "node@"); i >= 0 {
		major := p[i+5:]
		if j := strings.IndexByte(major, '/'); j >= 0 {
			major = major[:j]
		}
		return major + ".0.0"
	}
	return "0.0.0"
}

func (r *Runtime) checkNode(ctx context.Context, p string) NodeInfo {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, p, "--version")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		why := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(why, '\n'); i >= 0 {
			why = why[:i]
		}
		if why == "" {
			why = err.Error()
		}
		return NodeInfo{Path: p, Problem: fmt.Sprintf("%s does not start (%s)", p, why)}
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
	n := NodeInfo{Path: p, Version: v}
	got := parts(v)
	n.OK = slices.Compare(got[:], r.MinNode[:]) >= 0
	if !n.OK {
		n.Problem = fmt.Sprintf("Node %s (%s) is too old: %s needs %d.%d or later", v, p, r.Package, r.MinNode[0], r.MinNode[1])
	}
	return n
}
