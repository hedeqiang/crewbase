package seatbelt_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/sandbox/seatbelt"
)

func darwin(t *testing.T) *seatbelt.Seatbelt {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt is macOS only")
	}
	sb := seatbelt.New(seatbelt.Config{})
	if _, err := sb.Check(context.Background(), sandbox.Policy{Mode: sandbox.ModeReadOnly}); err != nil {
		t.Fatalf("sandbox-exec should work on darwin: %v", err)
	}
	return sb
}

// run executes a confined /bin/sh -c script and returns combined output.
func run(t *testing.T, sb *seatbelt.Seatbelt, cwd, script string, p sandbox.Policy) (string, error, sandbox.Confined) {
	t.Helper()
	c, err := sb.Confine(context.Background(), []string{"/bin/sh", "-c", script}, cwd, os.Environ(), p)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
	cmd.Dir, cmd.Env = cwd, c.Env
	out, err := cmd.CombinedOutput()
	return string(out), err, c
}

// dirs creates test directories outside the temp dirs (which the profile
// deliberately leaves writable).
func dirs(t *testing.T) (ws, outside string) {
	wd, _ := os.Getwd()
	skipIfUnderTemp(t, wd)
	base, err := os.MkdirTemp(wd, ".sbtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	ws, outside = filepath.Join(base, "ws"), filepath.Join(base, "outside")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(outside, 0o755)
	return
}

func TestWriteOutsideWorkspaceBlocked(t *testing.T) {
	sb := darwin(t)
	ws, outside := dirs(t)
	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}, Network: sandbox.NetworkNone}

	out, err, c := run(t, sb, ws, "echo in > "+filepath.Join(ws, "a.txt"), p)
	if err != nil {
		t.Fatalf("write inside workspace failed: %v %s", err, out)
	}
	if c.Enforcement != sandbox.EnforcementFull {
		t.Fatal(c.Enforcement)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "a.txt")); string(b) != "in\n" {
		t.Fatal(string(b))
	}

	target := filepath.Join(outside, "b.txt")
	out, err, c = run(t, sb, ws, "echo out > "+target, p)
	if err == nil {
		t.Fatal("write outside the workspace must fail")
	}
	if _, serr := os.Stat(target); serr == nil {
		t.Fatal("file outside the workspace was created")
	}
	if !sandbox.MatchBlocked(c.BlockedSignatures, out) {
		t.Fatalf("output should match a blocked signature: %q", out)
	}
	// symlink inside the workspace pointing outside does not help
	os.Symlink(outside, filepath.Join(ws, "link"))
	if _, err, _ := run(t, sb, ws, "echo x > link/c.txt", p); err == nil {
		t.Fatal("write through symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "c.txt")); err == nil {
		t.Fatal("escaped via symlink")
	}
	// temp dir stays writable
	if out, err, _ := run(t, sb, ws, `f=$(mktemp) && echo t > "$f" && rm "$f"`, p); err != nil {
		t.Fatalf("tmp should be writable: %v %s", err, out)
	}
}

func TestReadOnlyBlocksWorkspaceToo(t *testing.T) {
	sb := darwin(t)
	ws, _ := dirs(t)
	os.WriteFile(filepath.Join(ws, "r.txt"), []byte("data"), 0o644)
	p := sandbox.Policy{Mode: sandbox.ModeReadOnly}
	out, err, _ := run(t, sb, ws, "cat r.txt", p)
	if err != nil || out != "data" {
		t.Fatalf("read must work: %v %q", err, out)
	}
	if _, err, _ := run(t, sb, ws, "echo x > w.txt", p); err == nil {
		t.Fatal("read-only must block writes in the workspace")
	}
	if _, err := os.Stat(filepath.Join(ws, "w.txt")); err == nil {
		t.Fatal("file created in read-only mode")
	}
}

func TestNetwork(t *testing.T) {
	sb := darwin(t)
	ws, _ := dirs(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "pong") }))
	defer srv.Close()
	script := "/usr/bin/curl -sS -m 5 " + srv.URL

	none := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}, Network: sandbox.NetworkNone}
	out, err, c := run(t, sb, ws, script, none)
	if err == nil || strings.Contains(out, "pong") {
		t.Fatalf("network none must block: %q", out)
	}
	if !sandbox.MatchBlocked(c.BlockedSignatures, out) {
		t.Fatalf("blocked signature expected: %q", out)
	}
	open := none
	open.Network = sandbox.NetworkOpen
	if out, err, c := run(t, sb, ws, script, open); err != nil || out != "pong" || c.Enforcement != sandbox.EnforcementFull {
		t.Fatalf("open network: %v %q %s", err, out, c.Enforcement)
	}
	allow := none
	allow.Network, allow.AllowHosts = sandbox.NetworkAllowlist, []string{"example.com"}
	_, _, c = run(t, sb, ws, "true", allow)
	if c.Enforcement != sandbox.EnforcementPartial || len(c.Limits) == 0 {
		t.Fatal("allowlist is partial on seatbelt", c.Enforcement, c.Limits)
	}
}

func TestProfileUsesParams(t *testing.T) {
	sb := seatbelt.New(seatbelt.Config{})
	evil := `/tmp/x") (allow file-write* (subpath "/`
	prof, params := sb.Profile(sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{evil}}, nil)
	if strings.Contains(prof, evil) {
		t.Fatal("paths must not be spliced into the profile")
	}
	found := false
	for _, p := range params {
		if strings.Contains(p, `x") (allow`) {
			found = true
		}
	}
	if !found {
		t.Fatal("path passed as -D param", params)
	}
	if !strings.Contains(prof, "(deny network* (remote ip))") {
		t.Fatal("network none denies ip")
	}
	prof, _ = sb.Profile(sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, Network: sandbox.NetworkOpen}, nil)
	if strings.Contains(prof, "deny network") {
		t.Fatal("open network")
	}
}

func TestFullAndUnavailable(t *testing.T) {
	sb := seatbelt.New(seatbelt.Config{Binary: "/nonexistent/sandbox-exec"})
	c, err := sb.Confine(context.Background(), []string{"ls"}, "/", nil, sandbox.Policy{Mode: sandbox.ModeFull})
	if err != nil || c.Enforcement != sandbox.EnforcementNone || c.Argv[0] != "ls" {
		t.Fatal(c, err)
	}
	_, err = sb.Confine(context.Background(), []string{"ls"}, "/", nil, sandbox.Policy{Mode: sandbox.ModeReadOnly})
	if !errors.Is(err, sandbox.ErrUnavailable) {
		t.Fatal("missing binary must be SANDBOX_UNAVAILABLE", err)
	}
}

func TestPlugin(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	h.Load(seatbelt.Plugin, kernel.LoadOptions{Config: map[string]any{"extraWritable": []string{"/tmp/cache"}}})
	sb, ok := kernel.Lookup[sandbox.Sandbox](h.Root(), sandbox.ServiceKey)
	if !ok || sb.Name() != "seatbelt" {
		t.Fatal(h.Plugins())
	}
}

// skipIfUnderTemp: the sandbox profile deliberately leaves temp dirs
// writable, so "outside the workspace" checks need a checkout elsewhere.
func skipIfUnderTemp(t *testing.T, dir string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		real = dir
	}
	for _, tmp := range []string{os.TempDir(), "/tmp", "/private/tmp", "/var/folders", "/private/var/folders"} {
		if r, err := filepath.EvalSymlinks(tmp); err == nil {
			tmp = r
		}
		if strings.HasPrefix(real+"/", strings.TrimSuffix(tmp, "/")+"/") {
			t.Skip("checkout is under a temp dir, which the sandbox leaves writable")
		}
	}
}

// A workspace inside a temp dir (which the profile keeps writable as
// scratch space) is still read-only in read-only mode, through
// PolicyFor's protected roots; scratch writes elsewhere in /tmp still work.
func TestReadOnlyWorkspaceUnderTemp(t *testing.T) {
	sb := darwin(t)
	base, err := os.MkdirTemp("/tmp", "cb-ro-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	ws := filepath.Join(base, "workspaces", "a")
	os.MkdirAll(ws, 0o755)
	p := sandbox.PolicyFor("read-only", ws, nil)
	if len(p.ProtectedRoots) != 1 {
		t.Fatalf("policy %+v", p)
	}
	if _, err, _ := run(t, sb, ws, "echo x > out.txt", p); err == nil {
		t.Fatal("read-only workspace under /tmp was writable")
	}
	if _, err := os.Stat(filepath.Join(ws, "out.txt")); err == nil {
		t.Fatal("file created in a read-only workspace")
	}
	scratch := filepath.Join(base, "scratch.txt")
	if out, err, _ := run(t, sb, ws, "echo ok > "+scratch+" && cat "+scratch, p); err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("scratch space outside the workspace should stay writable: %v %q", err, out)
	}
	// sandbox mode still writes its workspace
	if _, err, _ := run(t, sb, ws, "echo y > w.txt", sandbox.PolicyFor("sandbox", ws, nil)); err != nil {
		t.Fatalf("sandbox mode write: %v", err)
	}
}

// In sandbox mode the coding CLIs' project config in the workspace stays
// read-only (PolicyFor's protected roots): creating it, in any letter case,
// as a file, a directory or a symlink, or by renaming, fails; the rest of
// the workspace and look-alike names stay writable.
func TestSandboxProtectsCLIConfig(t *testing.T) {
	sb := darwin(t)
	base, err := os.MkdirTemp("/tmp", "cb-cfg-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	ws := filepath.Join(base, "workspaces", "a")
	os.MkdirAll(ws, 0o755)
	p := sandbox.PolicyFor("sandbox", ws, nil)
	for _, script := range []string{
		"mkdir .claude",
		"mkdir .CLAUDE",
		"ln -s /tmp .Claude",
		"echo '{}' > .mcp.json",
		"mkdir -p .gemini && echo '{}' > .gemini/settings.json",
		"mkdir sub && echo x > sub/s.json && mv sub .codex",
		"echo '{}' > opencode.json",
	} {
		if out, err, _ := run(t, sb, ws, script, p); err == nil {
			t.Errorf("%q succeeded: %s", script, out)
		}
	}
	ents, _ := os.ReadDir(ws)
	for _, e := range ents {
		for _, n := range []string{".claude", ".mcp.json", ".gemini", ".codex", "opencode.json"} {
			if strings.EqualFold(e.Name(), n) {
				t.Errorf("%s was created", e.Name())
			}
		}
	}
	if out, err, _ := run(t, sb, ws, "echo ok > notes.md && mkdir -p .claudex proj/.claude && echo y > proj/.claude/x", p); err != nil {
		t.Fatalf("ordinary writes must work: %v %s", err, out)
	}
}

// Rules match paths: moving a folder above a protected path would carry
// .git/config out from under its rule, to be rewritten (a filter driver
// that Crewbase's own git then runs on the host) and moved back. Ordinary
// work inside .git, a commit, still goes through.
func TestFoldersAboveProtectedPathsKeepTheirNames(t *testing.T) {
	sb := darwin(t)
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	git := exec.Command("git", "init", "-q", ws)
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	p := sandbox.PolicyFor("sandbox", ws, nil)
	commit := "echo a > a.txt && git add a.txt && git -c user.name=t -c user.email=t@t commit -qm a && git log --oneline | wc -l"
	if out, err, _ := run(t, sb, ws, commit, p); err != nil || strings.TrimSpace(out) != "1" {
		t.Fatalf("commit inside the sandbox: %v %s", err, out)
	}
	for _, mv := range []string{"mv .git .gx", "mv .git/hooks .git/h2"} {
		if out, err, _ := run(t, sb, ws, mv, p); err == nil {
			t.Fatalf("%s went through: %s", mv, out)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, ".git", "config")); err != nil {
		t.Fatal(err)
	}
}

// The daemon's token and vault can be read by no sandboxed command, also
// when its data directory is not ~/.crewbase, and also when that directory
// is inside a writable root, where the file could be moved first.
func TestSecretFilesOfTheDataDirectoryAreHidden(t *testing.T) {
	darwin(t)
	ws, outside := dirs(t)
	for name, root := range map[string]string{"outside": filepath.Join(outside, "root"), "in the workspace": filepath.Join(ws, "deep", "root")} {
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Join(root, "vault"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"token", "vault/items", "settings.json"} {
				if err := os.WriteFile(filepath.Join(root, f), []byte("hidden-value"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			sb := seatbelt.New(seatbelt.Config{Root: root})
			for _, mode := range []string{sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite} {
				p := sandbox.Policy{Mode: mode, WritableRoots: []string{ws}, Network: sandbox.NetworkNone}
				for _, script := range []string{
					"cat %[1]s/token",
					"cat %[1]s/vault/items",
					"ls %[1]s/vault && cat %[1]s/vault/*",
					"mv %[1]s/token moved; cat moved",
					"ln %[1]s/token linked; cat linked",
					"mv %[1]s/vault moved; cat moved/items",
					"mv %[1]s elsewhere; cat elsewhere/token",
					"mv deep deeper; cat deeper/root/token",
					"cp -R %[1]s copy; cat copy/token",
				} {
					out, _, _ := run(t, sb, ws, fmt.Sprintf(script, root), p)
					if strings.Contains(out, "hidden-value") {
						t.Errorf("%s: %q read a secret: %s", mode, script, out)
					}
				}
				if out, err, _ := run(t, sb, ws, "cat "+root+"/settings.json", p); err != nil || out != "hidden-value" {
					t.Errorf("%s: other files stay readable: %v %s", mode, err, out)
				}
			}
		})
	}
}

// H4: When the host sets a custom TMPDIR (e.g. /tmp/...), os.TempDir() no
// longer points at macOS's DARWIN_USER_TEMP_DIR (/var/folders/.../T/).
// Seatbelt must still include DARWIN_USER_TEMP_DIR so mktemp and Foundation
// temp APIs keep working without weakening outside-workspace blocking.
func TestCustomTMPDIRAllowsDarwinUserTempDir(t *testing.T) {
	sb := darwin(t)
	ws, outside := dirs(t)
	customTmp, err := os.MkdirTemp("/tmp", "cb-custom-tmp-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(customTmp)
	t.Setenv("TMPDIR", customTmp)

	darwinRaw, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output()
	if err != nil {
		t.Fatalf("getconf DARWIN_USER_TEMP_DIR: %v", err)
	}
	darwinDir := strings.TrimSpace(string(darwinRaw))
	if darwinDir == "" {
		t.Fatal("empty DARWIN_USER_TEMP_DIR")
	}
	resolvedDarwin, err := filepath.EvalSymlinks(darwinDir)
	if err != nil {
		resolvedDarwin = filepath.Clean(darwinDir)
	}

	p := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: []string{ws}, Network: sandbox.NetworkNone}
	_, params := sb.Profile(p, []string{"TMPDIR=" + filepath.Join(darwinDir, "sub"), "TMPDIR=" + outside})
	joined := strings.Join(params, " ")
	if !strings.Contains(joined, resolvedDarwin) {
		t.Fatalf("profile params missing DARWIN_USER_TEMP_DIR %q: %v", resolvedDarwin, params)
	}
	if strings.Contains(joined, outside) {
		t.Fatalf("profile promoted non-temp TMPDIR %q: %v", outside, params)
	}

	// Both default mktemp (using DARWIN_USER_TEMP_DIR when TMPDIR is unset)
	// and mktemp under custom TMPDIR must work.
	for _, script := range []string{
		`f=$(mktemp) && echo ok > "$f" && rm "$f"`,
		`unset TMPDIR && f=$(mktemp) && echo ok > "$f" && rm "$f"`,
	} {
		if out, err, _ := run(t, sb, ws, script, p); err != nil {
			t.Fatalf("%q failed with custom TMPDIR=%s: %v %s", script, customTmp, err, out)
		}
	}
	// Writes outside the workspace stay blocked.
	if _, err, _ := run(t, sb, ws, "echo x > "+filepath.Join(outside, "nope.txt"), p); err == nil {
		t.Fatal("write outside workspace succeeded under custom TMPDIR")
	}
}

func TestDefaultSandboxDeniesHostCredentialReads(t *testing.T) {
	darwin(t)
	ws, outside := dirs(t)
	fakeHome := filepath.Join(outside, "home")
	for _, rel := range []string{
		".ssh/id_rsa",
		".ssh/known_hosts",
		".aws/credentials",
		".gnupg/secring.gpg",
		".kube/config",
		".netrc",
		".npmrc",
		".pypirc",
		".config/gh/hosts.yml",
		".docker/config.json",
	} {
		full := filepath.Join(fakeHome, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("SECRET_CREDENTIAL_"+rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", fakeHome)

	sb := seatbelt.New(seatbelt.Config{})
	p := sandbox.PolicyFor("sandbox", ws, nil)

	// Default sandbox denies reading every default sensitive credential path.
	for _, rel := range []string{
		".ssh/id_rsa",
		".aws/credentials",
		".gnupg/secring.gpg",
		".kube/config",
		".netrc",
		".npmrc",
		".pypirc",
		".config/gh/hosts.yml",
		".docker/config.json",
	} {
		target := filepath.Join(fakeHome, rel)
		out, err, _ := run(t, sb, ws, "cat "+target, p)
		if err == nil || strings.Contains(out, "SECRET_CREDENTIAL_") {
			t.Errorf("default sandbox must deny reading %s, got err=%v out=%q", rel, err, out)
		}
	}

	// Workspace and temp dir reads/writes remain unaffected.
	if out, err, _ := run(t, sb, ws, `echo ok > work.txt && cat work.txt && f=$(mktemp) && echo tmp > "$f" && cat "$f" && rm "$f"`, p); err != nil || !strings.Contains(out, "ok") || !strings.Contains(out, "tmp") {
		t.Fatalf("workspace and temp dir operations failed: %v %q", err, out)
	}

	// Explicit AllowReadPaths allows opted-in paths (whole dir and targeted sub-file)
	// while keeping other credentials denied.
	sbAllow := seatbelt.New(seatbelt.Config{
		AllowReadPaths: []string{"~/.config/gh", "~/.ssh/known_hosts"},
	})
	if out, err, _ := run(t, sbAllow, ws, "cat "+filepath.Join(fakeHome, ".config/gh/hosts.yml"), p); err != nil || !strings.Contains(out, "SECRET_CREDENTIAL_.config/gh/hosts.yml") {
		t.Fatalf("explicitly allowed ~/.config/gh should be readable: %v %q", err, out)
	}
	if out, err, _ := run(t, sbAllow, ws, "cat "+filepath.Join(fakeHome, ".ssh/known_hosts"), p); err != nil || !strings.Contains(out, "SECRET_CREDENTIAL_.ssh/known_hosts") {
		t.Fatalf("explicitly allowed ~/.ssh/known_hosts should be readable: %v %q", err, out)
	}
	if out, err, _ := run(t, sbAllow, ws, "cat "+filepath.Join(fakeHome, ".ssh/id_rsa"), p); err == nil || strings.Contains(out, "SECRET_CREDENTIAL_") {
		t.Fatalf("non-allowed ~/.ssh/id_rsa must stay denied: %v %q", err, out)
	}
	if out, err, _ := run(t, sbAllow, ws, "cat "+filepath.Join(fakeHome, ".aws/credentials"), p); err == nil || strings.Contains(out, "SECRET_CREDENTIAL_") {
		t.Fatalf("non-allowed ~/.aws/credentials must stay denied: %v %q", err, out)
	}
}

func TestSeatbeltDeniesSpillBaseDirAndAllowsSymlinkedCredentialSubpath(t *testing.T) {
	darwin(t)
	ws, outside := dirs(t)

	// 1. Spilled tool output directory under TMPDIR must be denied read AND write inside sandbox.
	customTmp, err := os.MkdirTemp("/tmp", "cb-spill-sb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(customTmp)
	t.Setenv("TMPDIR", customTmp)
	spillDir := filepath.Join(customTmp, "crewbase-tool-outputs", "sess-other")
	if err := os.MkdirAll(spillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	spillFile := filepath.Join(spillDir, "bash-1.txt")
	if err := os.WriteFile(spillFile, []byte("OTHER_SESSION_SPILL_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Symlinked ~/.ssh -> realSSH with AllowReadPaths: ["~/.ssh/known_hosts"].
	fakeHome := filepath.Join(outside, "home-symlink")
	realSSH := filepath.Join(outside, "dotfiles-ssh")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realSSH, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSSH, "known_hosts"), []byte("KNOWN_HOST_OK"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSSH, "id_rsa"), []byte("PRIVATE_KEY_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSSH, filepath.Join(fakeHome, ".ssh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	sb := seatbelt.New(seatbelt.Config{
		AllowReadPaths: []string{"~/.ssh/known_hosts"},
	})
	p := sandbox.PolicyFor("sandbox", ws, nil)

	// Sandbox must deny reading and tampering with SpillBaseDir, while regular mktemp still works.
	if out, err, _ := run(t, sb, ws, "cat "+spillFile, p); err == nil || strings.Contains(out, "OTHER_SESSION_SPILL_SECRET") {
		t.Fatalf("sandbox must deny reading spill file: err=%v out=%q", err, out)
	}
	if out, err, _ := run(t, sb, ws, "echo tamper > "+filepath.Join(spillDir, "tamper.txt"), p); err == nil {
		t.Fatalf("sandbox must deny writing into SpillBaseDir: out=%q", out)
	}
	if out, err, _ := run(t, sb, ws, `f=$(mktemp) && echo scratch > "$f" && cat "$f" && rm "$f"`, p); err != nil || !strings.Contains(out, "scratch") {
		t.Fatalf("regular temp files must stay writable: %v %q", err, out)
	}

	// Symlink traversal for allowed subpath ~/.ssh/known_hosts must succeed, while id_rsa stays denied.
	if out, err, _ := run(t, sb, ws, "cat "+filepath.Join(fakeHome, ".ssh", "known_hosts"), p); err != nil || !strings.Contains(out, "KNOWN_HOST_OK") {
		t.Fatalf("allowed subpath under symlinked ~/.ssh should be readable: %v %q", err, out)
	}
	if out, err, _ := run(t, sb, ws, "cat "+filepath.Join(fakeHome, ".ssh", "id_rsa"), p); err == nil || strings.Contains(out, "PRIVATE_KEY_SECRET") {
		t.Fatalf("private key under symlinked ~/.ssh must remain denied: %v %q", err, out)
	}
}
