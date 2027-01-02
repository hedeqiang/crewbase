package toolsbasic_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
)

func TestClipOutputHeadTailRatioAndTailErrorPreserved(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	if toolsbasic.DefaultMaxResultBytes != 32<<10 {
		t.Fatalf("DefaultMaxResultBytes = %d, want 32KiB", toolsbasic.DefaultMaxResultBytes)
	}

	var b strings.Builder
	b.WriteString("HEADER-START: build initialized\n")
	for i := range 2000 {
		fmt.Fprintf(&b, "build log line %04d: compiling module alpha/beta/gamma\n", i)
	}
	b.WriteString("FAIL: TestPaymentSettlement (0.12s)\n")
	b.WriteString("panic: nil pointer dereference at settlement.go:42\n")
	raw := b.String()

	const limit = 4000
	out, spill, truncated := toolsbasic.ClipOutput(tools.Call{Workspace: t.TempDir()}, "bash", raw, limit)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if spill == "" {
		t.Fatal("expected spill file path")
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(spill)) })

	if !strings.Contains(out, "HEADER-START: build initialized") {
		t.Fatalf("head missing: %q", out[:min(200, len(out))])
	}
	if !strings.Contains(out, "FAIL: TestPaymentSettlement") || !strings.Contains(out, "panic: nil pointer dereference at settlement.go:42") {
		t.Fatalf("tail error missing: %q", out[max(0, len(out)-300):])
	}
	if !strings.Contains(out, spill) || !strings.Contains(out, "read_file") || !strings.Contains(out, "grep_search") {
		t.Fatalf("truncation notice missing spill guidance: %s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("%d bytes", len(raw))) {
		t.Fatalf("truncation notice missing total bytes: %s", out)
	}

	// Verify head/tail split ratio is approximately 35% head / 65% tail.
	idx := strings.Index(out, "…[output truncated:")
	if idx < 0 {
		t.Fatalf("missing truncation marker in %q", out)
	}
	endNotice := strings.IndexByte(out[idx:], '\n')
	if endNotice < 0 {
		t.Fatalf("malformed notice")
	}
	headPart := out[:idx]
	tailPart := out[idx+endNotice+1:]
	if len(headPart) >= len(tailPart) {
		t.Fatalf("expected tail (%d) larger than head (%d)", len(tailPart), len(headPart))
	}
	headShare := float64(len(headPart)) / float64(len(headPart)+len(tailPart))
	if headShare < 0.25 || headShare > 0.45 {
		t.Fatalf("head share = %.2f (head=%d tail=%d), want ~0.35", headShare, len(headPart), len(tailPart))
	}

	// Verify full raw output was spilled intact with 0600 permissions.
	got, err := os.ReadFile(spill)
	if err != nil {
		t.Fatalf("read spill file: %v", err)
	}
	if string(got) != raw {
		t.Fatalf("spilled content mismatch: got %d bytes, want %d", len(got), len(raw))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(spill)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("spill file mode = %o, want 0600", fi.Mode().Perm())
		}
	}
}

func TestClipOutputUTF8Safe(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	// Mix 3-byte Chinese runes and 4-byte emoji with no newlines so cuts land mid-rune.
	raw := strings.Repeat("中文日志🚀", 3000) + "尾部报错：编译失败🔥"
	for _, limit := range []int{100, 101, 102, 103, 500, 1024} {
		out, _, truncated := toolsbasic.ClipOutput(tools.Call{}, "test", raw, limit)
		if !truncated {
			t.Fatalf("limit=%d: expected truncation", limit)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("limit=%d: invalid UTF-8 in clipped output", limit)
		}
		if strings.ContainsRune(out, utf8.RuneError) {
			t.Fatalf("limit=%d: replacement rune found in clipped output", limit)
		}
		if !strings.HasSuffix(out, "尾部报错：编译失败🔥") {
			t.Fatalf("limit=%d: tail corrupted: %q", limit, out[max(0, len(out)-60):])
		}
	}
}

func TestSpillFileReadableInSessionAndIsolatedAcrossSessions(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	e := setup(t, sandboxnone.Plugin)
	st := kernel.Use[*session.Store](e.h.Root(), session.ServiceKey)
	otherSS, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}

	// Build >32KiB output with a unique marker in the omitted middle.
	var b strings.Builder
	b.WriteString("BEGIN-OUTPUT\n")
	for i := range 800 {
		if i == 400 {
			b.WriteString("MIDDLE-NEEDLE: secret_diagnostic_code=4242\n")
		}
		fmt.Fprintf(&b, "log entry %04d: padding text to exceed thirty two kilobytes easily\n", i)
	}
	b.WriteString("END-ERROR: exit status 2\n")
	raw := b.String()

	callA := tools.Call{ID: "c1", Name: "bash", Agent: "kai", Session: e.ss, Workspace: e.ws, Mode: "sandbox"}
	out, spillPath, truncated := toolsbasic.ClipOutput(callA, "bash", raw, toolsbasic.DefaultMaxResultBytes)
	if !truncated || spillPath == "" {
		t.Fatalf("expected spill, truncated=%v spill=%q", truncated, spillPath)
	}
	if strings.Contains(out, "MIDDLE-NEEDLE") {
		t.Fatal("expected middle needle to be omitted from inline preview")
	}
	if !strings.Contains(out, "END-ERROR: exit status 2") {
		t.Fatal("expected trailing error to remain inline")
	}

	// Same session can inspect spilled output with read_file and grep_search in sandbox mode.
	exe, _ := e.run("sandbox", "grep_search", map[string]any{"pattern": "MIDDLE-NEEDLE", "path": spillPath})
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "secret_diagnostic_code=4242") {
		t.Fatalf("grep_search on own spill file failed: %+v", exe.Result)
	}
	exe, _ = e.run("sandbox", "read_file", map[string]any{"path": spillPath, "offset": 1, "limit": 5})
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "BEGIN-OUTPUT") {
		t.Fatalf("read_file on own spill file failed: %+v", exe.Result)
	}

	// Spilled output cannot be overwritten in sandbox mode.
	exe, _ = e.run("sandbox", "write_file", map[string]any{"path": spillPath, "content": "tamper"})
	if !exe.Result.IsError {
		t.Fatalf("write_file to spill file should fail: %+v", exe.Result)
	}

	// Another session cannot read session A's spilled output.
	otherCall := tools.Call{
		ID: "c2", Name: "read_file", Agent: "kai", Session: otherSS,
		Workspace: e.ws, Mode: "sandbox",
		Args: []byte(fmt.Sprintf(`{"path":%q}`, spillPath)),
	}
	otherExe := e.reg.Run(t.Context(), e.h.Root(), otherCall)
	if !otherExe.Result.IsError || strings.Contains(otherExe.Result.Content, "BEGIN-OUTPUT") {
		t.Fatalf("other session must not read spilled output: %+v", otherExe.Result)
	}
}

func TestBashLargeOutputClipsAndSpills(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	e := setup(t, sandboxnone.Plugin)
	// Generate >32KiB output with a trailing failure line.
	cmd := `printf 'HEAD_MARKER\n'; i=0; while [ $i -lt 900 ]; do printf 'line %04d: verbose compiler output padding 1234567890\n' $i; i=$((i+1)); done; printf 'TAIL_FAILURE: compilation failed\n'`
	exe, _ := e.run("host", "bash", map[string]string{"command": cmd})
	if exe.Result.IsError {
		t.Fatalf("unexpected error: %+v", exe.Result)
	}
	if !strings.Contains(exe.Result.Content, "HEAD_MARKER") {
		t.Fatal("missing head marker")
	}
	if !strings.Contains(exe.Result.Content, "TAIL_FAILURE: compilation failed") {
		t.Fatal("missing tail failure marker")
	}
	if !strings.Contains(exe.Result.Content, "full output saved to ") {
		t.Fatalf("expected spill notice in bash output: %s", exe.Result.Content)
	}
}

func TestClipOutputRedactsBeforeSlicingBoundaryPEMAndSecrets(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ws := t.TempDir()

	// Build a PEM private key that starts inside the head window (before 350B)
	// and extends into the tail window so slicing BEFORE redaction would sever
	// the BEGIN/END headers and leak raw key body lines past post-execute redact.
	const marker = "SUPERSECRETPEMBODY1234567890"
	pemBlock := "-----BEGIN RSA PRIVATE KEY-----\n" +
		strings.Repeat(marker+"\n", 120) +
		"-----END RSA PRIVATE KEY-----\n"
	extraSecret := "MY_EXPLICIT_VAULT_TOKEN_987654"
	raw := "head-prefix\n" +
		pemBlock +
		"extra=" + extraSecret + "\n" +
		strings.Repeat("tail log line\n", 150)

	out, spill, truncated := toolsbasic.ClipOutput(tools.Call{Workspace: ws}, "bash", raw, 1000, extraSecret)
	if !truncated || spill == "" {
		t.Fatalf("expected truncation and spill, truncated=%v spill=%q", truncated, spill)
	}
	if strings.Contains(out, marker) || strings.Contains(out, extraSecret) {
		t.Fatalf("secret leaked into inline clipped output: %s", out)
	}
	if !strings.Contains(out, "[redacted]") {
		t.Fatalf("expected [redacted] marker in inline output: %s", out)
	}
	spilled, err := os.ReadFile(spill)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(spilled), marker) || strings.Contains(string(spilled), extraSecret) || !strings.Contains(string(spilled), "[redacted]") {
		t.Fatalf("secret leaked or not redacted in spilled file")
	}

	// If redaction shrinks raw below maxBytes, return clean output without spilling.
	onlyPEM := "prefix\n" + pemBlock + "suffix\n"
	out2, spill2, trunc2 := toolsbasic.ClipOutput(tools.Call{Workspace: ws}, "bash", onlyPEM, 200)
	if trunc2 || spill2 != "" {
		t.Fatalf("expected redacted output to fit inline without spill, trunc=%v spill=%q", trunc2, spill2)
	}
	if strings.Contains(out2, marker) || !strings.Contains(out2, "[redacted]") {
		t.Fatalf("unexpected redacted inline output: %q", out2)
	}
}

func TestSpillBaseSymlinkRejected(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	victim := t.TempDir()
	if err := os.Symlink(victim, toolsbasic.SpillBaseDir()); err != nil {
		t.Fatal(err)
	}
	raw := strings.Repeat("a", 2000)
	out, spill, truncated := toolsbasic.ClipOutput(tools.Call{Workspace: t.TempDir()}, "bash", raw, 500)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if spill != "" {
		t.Fatalf("must not spill through symlinked SpillBaseDir, got %q", spill)
	}
	if strings.Contains(out, "full output saved to") {
		t.Fatalf("notice should not advertise spill path when rejected: %s", out)
	}
	ents, _ := os.ReadDir(victim)
	if len(ents) != 0 {
		t.Fatalf("wrote into symlink target: %v", ents)
	}
}

func TestGrepSearchLargeSingleFileReturnsExplicitHint(t *testing.T) {
	e := setup(t, sandboxnone.Plugin)
	bigPath := filepath.Join(e.ws, "huge.log")
	if err := os.WriteFile(bigPath, make([]byte, (2<<20)+1024), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, _ := e.run("sandbox", "grep_search", map[string]any{"pattern": "needle", "path": "huge.log"})
	if !exe.Result.IsError || !strings.Contains(exe.Result.Content, "too large") || !strings.Contains(exe.Result.Content, "read_file") {
		t.Fatalf("expected explicit too-large hint, got: %+v", exe.Result)
	}
}

func TestClipOutputContextLayeredPolicy(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ws := t.TempDir()

	const (
		pemMarker   = "BOUNDARYPEMBODYFORLAYEREDTEST999"
		vaultSecret = "VAULT_REAL_CREDENTIAL_ABCDEF1234"
		extraSecret = "BASH_EXTRA_INJECTED_SECRET_56789"
	)
	pemBlock := "-----BEGIN RSA PRIVATE KEY-----\n" +
		strings.Repeat(pemMarker+"\n", 100) +
		"-----END RSA PRIVATE KEY-----\n"
	raw := "head-prefix\n" +
		"vault=" + vaultSecret + "\n" +
		"extra=" + extraSecret + "\n" +
		pemBlock +
		strings.Repeat("tail log line\n", 150)

	// Load an isolated host with credentials + redact (redactToolPatterns: false).
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(credentials.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(redact.Plugin, kernel.LoadOptions{Config: map[string]any{"redactToolPatterns": false}}); err != nil {
		t.Fatal(err)
	}
	creds := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	creds.Set("mem:vault_clip", vaultSecret)

	// 1. With redactToolPatterns=false: known Vault secret + extraSecret are
	// still scrubbed before slicing/spilling, while non-vault PEM is preserved.
	ctxOff := redact.WithService(h.Root(), context.Background())
	out, spill, trunc := toolsbasic.ClipOutputContext(ctxOff, tools.Call{Workspace: ws}, "bash", raw, 1000, extraSecret)
	if !trunc || spill == "" {
		t.Fatalf("expected truncation and spill, trunc=%v spill=%q", trunc, spill)
	}
	spilled, err := os.ReadFile(spill)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{out, string(spilled)} {
		if strings.Contains(s, vaultSecret) || strings.Contains(s, extraSecret) {
			t.Fatalf("known secret leaked when redactToolPatterns=false: %s", s)
		}
	}
	if !strings.Contains(string(spilled), pemMarker) {
		t.Fatalf("expected non-vault PEM preserved in spilled file when redactToolPatterns=false")
	}

	// 2. With default redactToolPatterns=true on a pure local model context:
	// broad PEM pattern is skipped while known Vault secret + extraSecret are
	// still scrubbed before slicing/spilling.
	hDefault := kernel.NewHost(nil)
	t.Cleanup(hDefault.Close)
	if _, err := hDefault.Load(credentials.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := hDefault.Load(redact.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	kernel.Use[*credentials.Service](hDefault.Root(), credentials.ServiceKey).Set("mem:vault_clip2", vaultSecret)

	localCtx := redact.WithService(hDefault.Root(), agentloop.WithLocalModel(context.Background(), true))
	outLocal, spillLocal, truncLocal := toolsbasic.ClipOutputContext(localCtx, tools.Call{Workspace: ws}, "bash", raw, 1000, extraSecret)
	if !truncLocal || spillLocal == "" {
		t.Fatalf("expected local truncation and spill")
	}
	spilledLocal, err := os.ReadFile(spillLocal)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{outLocal, string(spilledLocal)} {
		if strings.Contains(s, vaultSecret) || strings.Contains(s, extraSecret) {
			t.Fatalf("known secret leaked on local model context: %s", s)
		}
	}
	if !strings.Contains(string(spilledLocal), pemMarker) {
		t.Fatalf("expected non-vault PEM preserved on local model context")
	}

	// 3. Same host on a cloud context (default): both PEM and Vault secrets
	// are redacted before slicing and spilling.
	cloudCtx := redact.WithService(hDefault.Root(), context.Background())
	outCloud, spillCloud, truncCloud := toolsbasic.ClipOutputContext(cloudCtx, tools.Call{Workspace: ws}, "bash", raw, 1000, extraSecret)
	if !truncCloud || spillCloud == "" {
		t.Fatalf("expected cloud truncation and spill")
	}
	spilledCloud, err := os.ReadFile(spillCloud)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{outCloud, string(spilledCloud)} {
		if strings.Contains(s, vaultSecret) || strings.Contains(s, extraSecret) || strings.Contains(s, pemMarker) {
			t.Fatalf("secret or PEM leaked on cloud context: %s", s)
		}
	}
}

func TestClipOutputScrubsExtraSecretsWhenNotTruncated(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	const secret = "MY_SHORT_OUTPUT_EXTRA_SECRET_999"
	raw := "ok token=" + secret + "\n"
	out, spill, trunc := toolsbasic.ClipOutputContext(context.Background(), tools.Call{Workspace: t.TempDir()}, "bash", raw, 4096, secret)
	if trunc || spill != "" {
		t.Fatalf("unexpected truncation: trunc=%v spill=%q", trunc, spill)
	}
	if strings.Contains(out, secret) || !strings.Contains(out, "[redacted]") {
		t.Fatalf("extraSecrets not scrubbed on short output: %q", out)
	}
}
