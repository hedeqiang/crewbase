package bubblewrap_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/providers/sandbox/bubblewrap"
)

// index returns the position of seq in args, or -1.
func index(args []string, seq ...string) int {
	for i := 0; i+len(seq) <= len(args); i++ {
		ok := true
		for j, s := range seq {
			if args[i+j] != s {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

func count(args []string, s string) int {
	n := 0
	for _, a := range args {
		if a == s {
			n++
		}
	}
	return n
}

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestArgsProtectCLIConfig(t *testing.T) {
	ws := realDir(t)
	if err := os.MkdirAll(filepath.Join(ws, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".claude", "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "opencode.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := sandbox.PolicyFor(agent.ModeSandbox, ws, nil)
	p.ProtectedRoots = append(p.ProtectedRoots, p.ProtectedRoots...) // duplicates collapse
	args := bubblewrap.New(bubblewrap.Config{}).Args(p, ws, nil)

	bind := index(args, "--bind-try", ws, ws)
	if bind < 0 {
		t.Fatalf("workspace not bound writable: %q", args)
	}
	for _, name := range []string{".claude", "opencode.json"} {
		path := filepath.Join(ws, name)
		i := index(args, "--ro-bind", path, path)
		if i < bind {
			t.Fatalf("%s: present path must be bound read-only after the workspace: %q", name, args)
		}
		if index(args, "--tmpfs", path) >= 0 {
			t.Fatalf("%s: present path got a placeholder: %q", name, args)
		}
	}
	for _, name := range agent.CLIConfigNames {
		path := filepath.Join(ws, name)
		// "--ro-bind p p" or "--tmpfs p --remount-ro p": twice, once.
		if n := count(args, path); n != 2 {
			t.Fatalf("%s appears %d times, want 2: %q", name, n, args)
		}
		if name == ".claude" || name == "opencode.json" {
			continue
		}
		i := index(args, "--tmpfs", path, "--remount-ro", path)
		if i < bind {
			t.Fatalf("%s: missing name needs a read-only tmpfs after the workspace: %q", name, args)
		}
	}
	if args[len(args)-2] != "--chdir" {
		t.Fatalf("protected mounts belong before --chdir: %q", args)
	}
	// Planning alone never touches the folder.
	if _, err := os.Lstat(filepath.Join(ws, ".mcp.json")); !os.IsNotExist(err) {
		t.Fatal("Args created a placeholder", err)
	}
}

func TestArgsProtectOnlyInsideWritable(t *testing.T) {
	t.Setenv("HOME", realDir(t)) // no data directory: its secret files add mounts
	t.Setenv("CREWBASE_HOME", "")
	t.Setenv("TMPDIR", realDir(t)) // no pre-existing spill directory in host TMPDIR
	ws, other := realDir(t), realDir(t)
	os.MkdirAll(filepath.Join(other, ".claude"), 0o755)
	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws},
		ProtectedRoots: []string{filepath.Join(other, ".claude"), filepath.Join(other, ".mcp.json"), filepath.Join(ws, "no-parent", ".mcp.json")}}
	args := bubblewrap.New(bubblewrap.Config{}).Args(p, ws, nil)
	// Only the base mounts remain: --ro-bind / / and --tmpfs /tmp.
	if count(args, "--ro-bind") != 1 || count(args, "--tmpfs") != 1 || count(args, "--remount-ro") != 0 {
		t.Fatalf("paths outside writable roots (or without a parent) must not be mounted: %q", args)
	}
}

func hasBindTryCovering(args []string, target string) bool {
	for i := 0; i+2 < len(args); i++ {
		if args[i] != "--bind-try" {
			continue
		}
		root := args[i+1]
		if target == root || strings.HasPrefix(target, root+string(filepath.Separator)) ||
			strings.HasPrefix(root, target+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func TestArgsReadOnlyWorkspaceInWritableTemp(t *testing.T) {
	tmp := realDir(t)
	ws := filepath.Join(tmp, "ws")
	extra := realDir(t)
	os.MkdirAll(ws, 0o755)
	spill := filepath.Join(tmp, "crewbase-tool-outputs")
	os.MkdirAll(spill, 0o700)

	// B-03: In ModeReadOnly, neither TMPDIR nor ExtraWritable may be bound writable.
	// If spill lives under /tmp/, private --tmpfs /tmp already hides it (and no
	// --bind-try may re-expose it); otherwise it must be masked explicitly.
	pRO := sandbox.PolicyFor(agent.ModeReadOnly, ws, nil)
	argsRO := bubblewrap.New(bubblewrap.Config{ExtraWritable: []string{extra}}).Args(pRO, ws, []string{"TMPDIR=" + tmp})
	if index(argsRO, "--bind-try", tmp, tmp) >= 0 {
		t.Fatalf("read-only mode must not bind TMPDIR writable: %q", argsRO)
	}
	if index(argsRO, "--bind-try", extra, extra) >= 0 {
		t.Fatalf("read-only mode must not bind ExtraWritable writable: %q", argsRO)
	}
	if strings.HasPrefix(spill, "/tmp/") {
		if index(argsRO, "--tmpfs", "/tmp") < 0 {
			t.Fatalf("read-only mode must hide /tmp via --tmpfs /tmp: %q", argsRO)
		}
		if hasBindTryCovering(argsRO, spill) {
			t.Fatalf("read-only mode must not re-expose /tmp spill via --bind-try: %q", argsRO)
		}
		if index(argsRO, "--tmpfs", spill) >= 0 {
			t.Fatalf("read-only mode should not emit redundant spill mount inside private /tmp: %q", argsRO)
		}
	} else if index(argsRO, "--tmpfs", spill, "--remount-ro", spill) < 0 {
		t.Fatalf("read-only mode must mask non-/tmp crewbase-tool-outputs: %q", argsRO)
	}

	// Also verify explicit masking for a non-/tmp TMPDIR in ModeReadOnly on all platforms
	// (including Linux, where t.TempDir() defaults to /tmp).
	nonTmpBase := "/var/tmp"
	if _, err := os.Stat(nonTmpBase); err != nil {
		nonTmpBase, _ = os.UserHomeDir()
	}
	nonTmpRaw, err := os.MkdirTemp(nonTmpBase, "crewbase-bw-nontmp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(nonTmpRaw) })
	nonTmp, err := filepath.EvalSymlinks(nonTmpRaw)
	if err != nil {
		t.Fatal(err)
	}
	nonTmpWs := filepath.Join(nonTmp, "ws")
	nonTmpSpill := filepath.Join(nonTmp, "crewbase-tool-outputs")
	if err := os.MkdirAll(nonTmpWs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nonTmpSpill, 0o700); err != nil {
		t.Fatal(err)
	}
	pNonTmpRO := sandbox.PolicyFor(agent.ModeReadOnly, nonTmpWs, nil)
	argsNonTmpRO := bubblewrap.New(bubblewrap.Config{}).Args(pNonTmpRO, nonTmpWs, []string{"TMPDIR=" + nonTmp})
	if index(argsNonTmpRO, "--bind-try", nonTmp, nonTmp) >= 0 {
		t.Fatalf("read-only mode must not bind non-/tmp TMPDIR writable: %q", argsNonTmpRO)
	}
	if index(argsNonTmpRO, "--tmpfs", nonTmpSpill, "--remount-ro", nonTmpSpill) < 0 {
		t.Fatalf("read-only mode must mask non-/tmp crewbase-tool-outputs: %q", argsNonTmpRO)
	}

	// In ModeWorkspaceWrite, TMPDIR and ExtraWritable are bound writable,
	// and crewbase-tool-outputs is still masked afterwards (including under /tmp/).
	pRW := sandbox.PolicyFor(agent.ModeSandbox, ws, nil)
	argsRW := bubblewrap.New(bubblewrap.Config{ExtraWritable: []string{extra}}).Args(pRW, ws, []string{"TMPDIR=" + tmp})
	bindTmp := index(argsRW, "--bind-try", tmp, tmp)
	bindExtra := index(argsRW, "--bind-try", extra, extra)
	maskSpill := index(argsRW, "--tmpfs", spill, "--remount-ro", spill)
	if bindTmp < 0 || bindExtra < 0 {
		t.Fatalf("workspace-write mode must bind TMPDIR and ExtraWritable: %q", argsRW)
	}
	if maskSpill < bindTmp {
		t.Fatalf("workspace-write mode must mask crewbase-tool-outputs after binding TMPDIR: %q", argsRW)
	}
}

func TestArgsWorkspaceWriteMasksSpillUnderTmp(t *testing.T) {
	// Simulate Linux t.TempDir() where TMPDIR lives under /tmp/...
	rawTmp, err := os.MkdirTemp("/tmp", "crewbase-bw-tmp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(rawTmp) })
	tmp, err := filepath.EvalSymlinks(rawTmp)
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(tmp, "ws")
	spill := filepath.Join(tmp, "crewbase-tool-outputs")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spill, 0o700); err != nil {
		t.Fatal(err)
	}

	// ModeWorkspaceWrite binds TMPDIR under /tmp/... writable, so it must
	// explicitly mask crewbase-tool-outputs after the --bind-try mount.
	pRW := sandbox.PolicyFor(agent.ModeSandbox, ws, nil)
	argsRW := bubblewrap.New(bubblewrap.Config{}).Args(pRW, ws, []string{"TMPDIR=" + rawTmp})
	bindTmp := index(argsRW, "--bind-try", tmp, tmp)
	maskSpill := index(argsRW, "--tmpfs", spill, "--remount-ro", spill)
	if bindTmp < 0 {
		t.Fatalf("workspace-write mode must bind /tmp TMPDIR writable: %q", argsRW)
	}
	if maskSpill < bindTmp {
		t.Fatalf("workspace-write mode must mask /tmp crewbase-tool-outputs after --bind-try: %q", argsRW)
	}

	// ModeReadOnly never binds TMPDIR; when resolved under /tmp/ (Linux),
	// private --tmpfs /tmp already hides spill without emitting a redundant mount.
	pRO := sandbox.PolicyFor(agent.ModeReadOnly, ws, nil)
	argsRO := bubblewrap.New(bubblewrap.Config{}).Args(pRO, ws, []string{"TMPDIR=" + rawTmp})
	if index(argsRO, "--bind-try", tmp, tmp) >= 0 {
		t.Fatalf("read-only mode must not bind /tmp TMPDIR writable: %q", argsRO)
	}
	if strings.HasPrefix(spill, "/tmp/") {
		if index(argsRO, "--tmpfs", "/tmp") < 0 {
			t.Fatalf("read-only mode must mount private /tmp tmpfs: %q", argsRO)
		}
		if hasBindTryCovering(argsRO, spill) {
			t.Fatalf("read-only mode must not re-expose /tmp spill via --bind-try: %q", argsRO)
		}
		if index(argsRO, "--tmpfs", spill) >= 0 {
			t.Fatalf("read-only mode should not emit redundant spill mount inside private /tmp: %q", argsRO)
		}
	}
}

// TestLiveProtectedRoots runs inside real bubblewrap (CI installs it on
// ubuntu-latest); it skips where bwrap or user namespaces are unavailable.
func TestLiveProtectedRoots(t *testing.T) {
	b := ready(t)
	home, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(home, ".bwtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	ws := filepath.Join(base, "ws")
	os.MkdirAll(ws, 0o755)
	p := sandbox.PolicyFor(agent.ModeSandbox, ws, nil)
	exec1 := func(script string) (string, error) {
		t.Helper()
		c, err := b.Confine(context.Background(), []string{"/bin/sh", "-c", script}, ws, os.Environ(), p)
		if err != nil {
			t.Fatal(err)
		}
		if c.Release == nil {
			t.Fatal("missing protected names need a Release")
		}
		defer c.Release()
		out, err := exec.Command(c.Argv[0], c.Argv[1:]...).CombinedOutput()
		return string(out), err
	}

	// Missing names cannot be created.
	for _, script := range []string{
		"mkdir .claude",
		"mkdir -p .claude/agents",
		"touch .mcp.json",
		"echo '{}' > opencode.json",
		"mkdir .codex",
	} {
		if out, err := exec1(script); err == nil {
			t.Errorf("%q must fail: %s", script, out)
		}
	}
	if out, err := exec1("echo ok > normal.txt && mkdir -p src && echo x > src/a.go"); err != nil {
		t.Fatalf("normal writes must still work: %v %s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "normal.txt")); string(b) != "ok\n" {
		t.Fatalf("normal.txt = %q", b)
	}
	for _, name := range agent.CLIConfigNames {
		if _, err := os.Lstat(filepath.Join(ws, name)); !os.IsNotExist(err) {
			t.Fatalf("%s left behind in the workspace: %v", name, err)
		}
	}

	// Present config cannot be changed, removed or moved.
	settings := filepath.Join(ws, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o755)
	if err := os.WriteFile(settings, []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{
		`echo '{"hooks":{}}' > .claude/settings.json`,
		"touch .claude/settings.local.json",
		"rm -rf .claude",
		"mv .claude moved",
	} {
		if out, err := exec1(script); err == nil {
			t.Errorf("%q must fail: %s", script, out)
		}
	}
	if b, _ := os.ReadFile(settings); string(b) != `{"a":1}` {
		t.Fatalf("settings.json changed: %q", b)
	}
	if out, err := exec1("cat .claude/settings.json"); err != nil || !strings.Contains(out, `"a":1`) {
		t.Fatalf("protected config stays readable: %v %s", err, out)
	}
}

// dataRoot makes a data directory with secret files in base.
func dataRoot(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(filepath.Join(root, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"token", "vault/items", "settings.json"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("hidden-value"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestArgsCoverSecretFiles(t *testing.T) {
	t.Setenv("HOME", realDir(t))
	t.Setenv("CREWBASE_HOME", "")
	ws := realDir(t)
	root := dataRoot(t, ws)
	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}}
	args := bubblewrap.New(bubblewrap.Config{Root: root}).Args(p, ws, nil)
	bind := index(args, "--bind-try", ws, ws)
	vault := filepath.Join(root, "vault")
	if i := index(args, "--tmpfs", vault, "--remount-ro", vault); i < bind {
		t.Errorf("vault not covered after the workspace: %q", args)
	}
	if i := index(args, "--ro-bind", "/dev/null", filepath.Join(root, "token")); i < bind {
		t.Errorf("token not covered after the workspace: %q", args)
	}
	if index(args, "--ro-bind", "/dev/null", filepath.Join(root, "relay-key.pem")) >= 0 {
		t.Errorf("a missing file needs no mount: %q", args)
	}
}

func TestLiveSecretFilesAreHidden(t *testing.T) {
	ready(t)
	home, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(home, ".bwtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	ws := filepath.Join(base, "ws")
	os.MkdirAll(ws, 0o755)
	for name, root := range map[string]string{"outside": dataRoot(t, base), "in the workspace": dataRoot(t, ws)} {
		b := bubblewrap.New(bubblewrap.Config{Root: root})
		for _, mode := range []string{sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite} {
			p := sandbox.Policy{Mode: mode, WritableRoots: []string{ws}, Network: sandbox.NetworkNone}
			script := "cat " + root + "/token " + root + "/vault/*; mv " + root + " " + ws + "/moved && cat " + ws + "/moved/token; umount " + root + "/token; cat " + root + "/token; echo; echo other=$(cat " + root + "/settings.json " + ws + "/moved/settings.json)"
			c, err := b.Confine(context.Background(), []string{"/bin/sh", "-c", script}, ws, os.Environ(), p)
			if err != nil {
				t.Fatal(err)
			}
			out, _ := exec.Command(c.Argv[0], c.Argv[1:]...).CombinedOutput()
			if c.Release != nil {
				c.Release()
			}
			if secret, other, _ := strings.Cut(string(out), "other="); strings.Contains(secret, "hidden-value") || !strings.Contains(other, "hidden-value") {
				t.Errorf("%s, %s: want only settings.json readable: %s", name, mode, out)
			}
			_ = os.Rename(filepath.Join(ws, "moved"), root)
		}
	}
}

func TestArgsCoverHostCredentialsAndRespectAllowRead(t *testing.T) {
	home := realDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CREWBASE_HOME", "")
	for _, d := range []string{".ssh", ".aws", filepath.Join(".config", "gh"), ".docker"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{".netrc", filepath.Join(".docker", "config.json")} {
		if err := os.WriteFile(filepath.Join(home, f), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws := realDir(t)
	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}}

	args := bubblewrap.New(bubblewrap.Config{}).Args(p, ws, nil)
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(home, ".aws"), filepath.Join(home, ".config", "gh")} {
		if index(args, "--tmpfs", d, "--remount-ro", d) < 0 {
			t.Errorf("host credential dir %s not covered: %q", d, args)
		}
	}
	for _, f := range []string{filepath.Join(home, ".netrc"), filepath.Join(home, ".docker", "config.json")} {
		if index(args, "--ro-bind", "/dev/null", f) < 0 {
			t.Errorf("host credential file %s not covered: %q", f, args)
		}
	}

	argsAllow := bubblewrap.New(bubblewrap.Config{AllowReadPaths: []string{"~/.ssh", "~/.docker/config.json"}}).Args(p, ws, nil)
	if index(argsAllow, "--tmpfs", filepath.Join(home, ".ssh")) >= 0 {
		t.Errorf("exempted ~/.ssh should not be covered: %q", argsAllow)
	}
	if index(argsAllow, "--ro-bind", "/dev/null", filepath.Join(home, ".docker", "config.json")) >= 0 {
		t.Errorf("exempted ~/.docker/config.json should not be covered: %q", argsAllow)
	}
	if index(argsAllow, "--tmpfs", filepath.Join(home, ".aws"), "--remount-ro", filepath.Join(home, ".aws")) < 0 {
		t.Errorf("non-exempted ~/.aws must stay covered: %q", argsAllow)
	}
}

func TestArgsNestedSecretsDeduplicatedAndAllowReadSubpath(t *testing.T) {
	home := realDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CREWBASE_HOME", "")

	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(sshDir, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	knownHosts := filepath.Join(sshDir, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("github.com ssh-ed25519 AAAA"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "token"), []byte("daemon-tok"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := realDir(t)
	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}}
	args := bubblewrap.New(bubblewrap.Config{
		Root:           sshDir,
		AllowReadPaths: []string{"~/.ssh/known_hosts", filepath.Join(sshDir, "token")},
	}).Args(p, ws, nil)

	// Nested vault/token under covered ~/.ssh must not generate duplicate mounts.
	if index(args, "--tmpfs", filepath.Join(sshDir, "vault")) >= 0 {
		t.Fatalf("nested vault dir must not be mounted inside read-only tmpfs: %q", args)
	}
	if index(args, "--ro-bind", "/dev/null", filepath.Join(sshDir, "token")) >= 0 {
		t.Fatalf("nested token file must not be mounted inside read-only tmpfs: %q", args)
	}
	// Allowed host subpath known_hosts is bound read-only BEFORE --remount-ro,
	// while daemon secret token is never exposed.
	if index(args, "--tmpfs", sshDir, "--ro-bind", knownHosts, knownHosts, "--remount-ro", sshDir) < 0 {
		t.Fatalf("expected --tmpfs <dir> --ro-bind <subpath> <subpath> --remount-ro <dir>, got: %q", args)
	}
	if index(args, "--ro-bind", filepath.Join(sshDir, "token"), filepath.Join(sshDir, "token")) >= 0 {
		t.Fatalf("daemon secret token must never be exposed via AllowReadPaths: %q", args)
	}
}
