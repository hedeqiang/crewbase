package toolsbasic_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
)

func TestGlobFilesRespectsGitignoreAndSortOrder(t *testing.T) {
	e := setup(t, sandboxnone.Plugin)
	write := func(rel, body string, mtime time.Time) {
		t.Helper()
		p := filepath.Join(e.ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if !mtime.IsZero() {
			_ = os.Chtimes(p, mtime, mtime)
		}
	}

	now := time.Now()
	write(".gitignore", "*.log\nignored_dir/\n", now)
	write("src/older.go", "package main\n", now.Add(-2*time.Hour))
	write("src/nested/newer.go", "package nested\n", now.Add(-1*time.Minute))
	write("debug.log", "ignored log\n", now)
	write("ignored_dir/skip.go", "package skip\n", now)
	write("node_modules/pkg/index.go", "package pkg\n", now)

	exe, cat := e.run(agent.ModeAsk, "glob_files", map[string]any{"pattern": "**/*.go"})
	if exe.Result.IsError {
		t.Fatalf("glob_files error: %s", exe.Result.Content)
	}
	if cat != tools.CategoryRead {
		t.Fatalf("expected CategoryRead, got %s", cat)
	}
	lines := strings.Split(strings.TrimSpace(exe.Result.Content), "\n")
	if len(lines) != 2 || lines[0] != "src/nested/newer.go" || lines[1] != "src/older.go" {
		t.Fatalf("unexpected glob results (newest first, ignored skipped): %v", lines)
	}

	// include_ignored surfaces ignored files when explicitly requested.
	exe, _ = e.run(agent.ModeSandbox, "glob_files", map[string]any{"pattern": "*.log", "include_ignored": true})
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "debug.log") {
		t.Fatalf("include_ignored failed: %+v", exe.Result)
	}

	// ModeHost expands absolute / tilde static prefixes in pattern when path is omitted.
	hostDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hostDir, "clash"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "clash", "config.yaml"), []byte("mixed-port: 7890\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe, _ = e.run(agent.ModeHost, "glob_files", map[string]any{"pattern": filepath.Join(hostDir, "*clash*/*.yaml")})
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "clash/config.yaml") {
		t.Fatalf("host absolute glob pattern failed: %+v", exe.Result)
	}
}

func TestGrepSearchRegexLiteralContextBinaryAndSymlinkSafety(t *testing.T) {
	e := setup(t, sandboxnone.Plugin)
	write := func(rel string, body []byte) {
		t.Helper()
		p := filepath.Join(e.ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("app.go", []byte("package app\n\nfunc HelloWorld() {\n\tprintln(\"Token(a+b)\")\n}\n"))
	write("readme.md", []byte("hello world guide\n"))
	write("bin.dat", []byte{0x00, 0x01, 'H', 'e', 'l', 'l', 'o', 'W', 'o', 'r', 'l', 'd'})

	// External file symlinked inside workspace must NOT be searched in sandbox/ask mode.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("HelloWorld external secret\n"), 0o600)
	_ = os.Symlink(outside, filepath.Join(e.ws, "leak.txt"))

	// Case-insensitive regex with glob filter & context.
	exe, _ := e.run(agent.ModeAsk, "grep_search", map[string]any{
		"pattern":     "helloworld",
		"ignore_case": true,
		"glob":        "*.go",
		"context":     1,
	})
	if exe.Result.IsError {
		t.Fatalf("grep_search failed: %s", exe.Result.Content)
	}
	if !strings.Contains(exe.Result.Content, "app.go:3: func HelloWorld() {") ||
		!strings.Contains(exe.Result.Content, "app.go:4-") {
		t.Fatalf("unexpected context output:\n%s", exe.Result.Content)
	}
	if strings.Contains(exe.Result.Content, "leak.txt") || strings.Contains(exe.Result.Content, "bin.dat") {
		t.Fatalf("binary or outside symlink leaked into grep:\n%s", exe.Result.Content)
	}

	// Fixed strings escapes regex metacharacters.
	exe, _ = e.run(agent.ModeSandbox, "grep_search", map[string]any{
		"pattern":       "Token(a+b)",
		"fixed_strings": true,
	})
	if exe.Result.IsError || !strings.Contains(exe.Result.Content, "app.go:4:") {
		t.Fatalf("fixed_strings failed:\n%s", exe.Result.Content)
	}

	// files_only returns matching filenames only (and skips outside symlink & binary).
	exe, _ = e.run(agent.ModeSandbox, "grep_search", map[string]any{
		"pattern":     "hello",
		"ignore_case": true,
		"files_only":  true,
	})
	if exe.Result.IsError {
		t.Fatalf("files_only failed: %s", exe.Result.Content)
	}
	if !strings.Contains(exe.Result.Content, "app.go") || !strings.Contains(exe.Result.Content, "readme.md") ||
		strings.Contains(exe.Result.Content, "leak.txt") || strings.Contains(exe.Result.Content, "bin.dat") {
		t.Fatalf("unexpected files_only output:\n%s", exe.Result.Content)
	}

	// B-01: direct glob_files and grep_search calls must confine root/target to workspace roots
	// even without runmode.Guard (e.g. traversal via x://../.. or outside absolute path).
	outsideDir := filepath.Dir(outside)
	outsideSecret := filepath.Join(outsideDir, "outside-secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET_OUTSIDE_CONTENT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{outsideDir, outsideSecret, "x://../../../../../../" + strings.TrimPrefix(outsideSecret, "/"), "leak.txt"} {
		exe, _ = e.run(agent.ModeSandbox, "grep_search", map[string]any{"pattern": "TOP_SECRET", "path": p})
		if !exe.Result.IsError || strings.Contains(exe.Result.Content, "TOP_SECRET") {
			t.Fatalf("grep_search must reject outside path %q: %+v", p, exe.Result)
		}
	}
	for _, p := range []string{outsideDir, "x://../../../../../../" + strings.TrimPrefix(outsideDir, "/")} {
		exe, _ = e.run(agent.ModeReadOnly, "glob_files", map[string]any{"pattern": "**/*", "path": p})
		if !exe.Result.IsError || strings.Contains(exe.Result.Content, "outside-secret.txt") {
			t.Fatalf("glob_files must reject outside path %q: %+v", p, exe.Result)
		}
	}
}
