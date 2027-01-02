// Package diagnostics provides on-demand language diagnostics (the `diagnostics`
// tool) and automatic, fast post-edit error feedback on `write_file` and
// `edit_file` tool calls.
//
// Supported toolchains (auto-detected from file extension or project markers
// inside the agent workspace; gracefully skipped when not installed):
//   - Go:         go vet
//   - TypeScript: tsc --noEmit --pretty false
//   - Python:     ruff check (fallback: python3 -m py_compile)
//   - Rust:       cargo check --message-format=short
package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	ServiceKey = "diagnostics"

	explicitTimeout = 12 * time.Second
	postEditTimeout = 4 * time.Second
	maxItems        = 20
	maxOutputBytes  = 64 * 1024
)

// Item is one structured compiler, typechecker, or linter diagnostic.
type Item struct {
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Col      int    `json:"col,omitempty"`
	Severity string `json:"severity"` // error | warning
	Message  string `json:"message"`
	Source   string `json:"source"`
}

// Report summarizes a diagnostics run.
type Report struct {
	Toolchain  string `json:"toolchain,omitempty"`
	Root       string `json:"root,omitempty"`
	Items      []Item `json:"items,omitempty"`
	Total      int    `json:"total"`
	DurationMs int64  `json:"durationMs"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skipReason,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Check runs diagnostics for targetPath (relative to workspace, or "" for workspace root).
func Check(ctx context.Context, workspace, targetPath string, postEdit bool) Report {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return Report{Skipped: true, SkipReason: "no workspace configured"}
	}
	absWS, err := filepath.Abs(ws)
	if err != nil {
		return Report{Skipped: true, SkipReason: err.Error()}
	}
	if realWS, err := filepath.EvalSymlinks(absWS); err == nil {
		absWS = realWS
	}

	target := absWS
	if tp := strings.TrimSpace(targetPath); tp != "" {
		if filepath.IsAbs(tp) {
			target = filepath.Clean(tp)
		} else {
			target = filepath.Clean(filepath.Join(absWS, tp))
		}
		if realTarget, err := filepath.EvalSymlinks(target); err == nil {
			target = realTarget
		}
		if !withinRoot(absWS, target) {
			return Report{Skipped: true, SkipReason: "target path is outside workspace"}
		}
	}

	st, statErr := os.Stat(target)
	isFile := statErr == nil && !st.IsDir()
	ext := ""
	startDir := target
	if isFile {
		ext = strings.ToLower(filepath.Ext(target))
		startDir = filepath.Dir(target)
	}

	if postEdit {
		switch ext {
		case ".go", ".ts", ".tsx", ".mts", ".cts", ".py", ".rs":
		default:
			return Report{Skipped: true, SkipReason: "unsupported file extension for post-edit check"}
		}
	}

	timeout := explicitTimeout
	if postEdit {
		timeout = postEditTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Dispatch by explicit file extension first, then project markers.
	if ext == ".go" || (!isFile && findUp(startDir, absWS, "go.mod") != "") {
		return runGo(runCtx, absWS, startDir, target, isFile)
	}
	if ext == ".ts" || ext == ".tsx" || ext == ".mts" || ext == ".cts" || (!isFile && findUp(startDir, absWS, "tsconfig.json") != "") {
		return runTS(runCtx, absWS, startDir, target, isFile && postEdit)
	}
	if ext == ".py" || (!isFile && (findUp(startDir, absWS, "pyproject.toml") != "" || findUp(startDir, absWS, "requirements.txt") != "")) {
		return runPython(runCtx, absWS, startDir, target, isFile)
	}
	if ext == ".rs" || (!isFile && findUp(startDir, absWS, "Cargo.toml") != "") {
		return runRust(runCtx, absWS, startDir)
	}

	return Report{Skipped: true, SkipReason: "no supported language toolchain detected in workspace"}
}

func runGo(ctx context.Context, ws, startDir, target string, isFile bool) Report {
	bin, err := exec.LookPath("go")
	if err != nil {
		return Report{Skipped: true, SkipReason: "go binary not installed"}
	}
	modRoot := findUp(startDir, ws, "go.mod")
	if modRoot == "" {
		// Without go.mod, only check single-file directory if it contains .go files.
		if !isFile {
			return Report{Skipped: true, SkipReason: "no go.mod found"}
		}
		modRoot = startDir
	}
	pkgArg := "./..."
	if isFile {
		if rel, err := filepath.Rel(modRoot, startDir); err == nil {
			rel = filepath.ToSlash(rel)
			if rel == "." || rel == "" {
				pkgArg = "."
			} else {
				pkgArg = "./" + rel
			}
		}
	} else if startDir != modRoot {
		if rel, err := filepath.Rel(modRoot, startDir); err == nil && !strings.HasPrefix(rel, "..") {
			pkgArg = "./" + filepath.ToSlash(rel) + "/..."
		}
	}

	start := time.Now()
	out, _, runErr := runCmd(ctx, modRoot, bin, "vet", pkgArg)
	dur := time.Since(start).Milliseconds()
	if runErr != nil {
		return errorReport("go vet", relPath(ws, modRoot), dur, runErr)
	}

	items := parseGoOutput(out, ws, modRoot)
	return finalizeReport("go vet", relPath(ws, modRoot), items, dur)
}

func runTS(ctx context.Context, ws, startDir, target string, filterToFile bool) Report {
	tsRoot := findUp(startDir, ws, "tsconfig.json")
	if tsRoot == "" {
		return Report{Skipped: true, SkipReason: "no tsconfig.json found"}
	}
	bin := ""
	localNames := []string{"tsc"}
	if runtime.GOOS == "windows" {
		localNames = []string{"tsc.cmd", "tsc"}
	}
	for _, name := range localNames {
		localTsc := filepath.Join(tsRoot, "node_modules", ".bin", name)
		if st, err := os.Stat(localTsc); err == nil && !st.IsDir() {
			bin = localTsc
			break
		}
	}
	if bin == "" {
		if p, err := exec.LookPath("tsc"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		return Report{Skipped: true, SkipReason: "tsc binary not installed"}
	}

	start := time.Now()
	out, _, runErr := runCmd(ctx, tsRoot, bin, "--noEmit", "--pretty", "false")
	dur := time.Since(start).Milliseconds()
	if runErr != nil {
		return errorReport("tsc", relPath(ws, tsRoot), dur, runErr)
	}

	items := parseTSOutput(out, ws, tsRoot)
	if filterToFile {
		want := relPath(ws, target)
		filtered := items[:0]
		for _, it := range items {
			if it.File == want {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	return finalizeReport("tsc", relPath(ws, tsRoot), items, dur)
}

func runPython(ctx context.Context, ws, startDir, target string, isFile bool) Report {
	if ruff, err := exec.LookPath("ruff"); err == nil {
		arg := "."
		workDir := startDir
		if isFile {
			arg = target
			workDir = ws
		}
		start := time.Now()
		out, _, runErr := runCmd(ctx, workDir, ruff, "check", "--output-format", "concise", "--no-fix", arg)
		dur := time.Since(start).Milliseconds()
		if runErr != nil {
			return errorReport("ruff", relPath(ws, workDir), dur, runErr)
		}
		items := parseColonOutput(out, ws, workDir, "ruff")
		return finalizeReport("ruff", relPath(ws, workDir), items, dur)
	}
	if isFile {
		if py, err := exec.LookPath("python3"); err == nil {
			start := time.Now()
			out, exitCode, runErr := runCmd(ctx, ws, py, "-m", "py_compile", target)
			dur := time.Since(start).Milliseconds()
			if runErr != nil {
				return errorReport("python3 py_compile", relPath(ws, ws), dur, runErr)
			}
			var items []Item
			if exitCode != 0 && strings.TrimSpace(out) != "" {
				items = parsePyCompileOutput(out, relPath(ws, target))
			}
			return finalizeReport("python3 py_compile", relPath(ws, ws), items, dur)
		}
	}
	return Report{Skipped: true, SkipReason: "neither ruff nor python3 found"}
}

func runRust(ctx context.Context, ws, startDir string) Report {
	cargoRoot := findUp(startDir, ws, "Cargo.toml")
	if cargoRoot == "" {
		return Report{Skipped: true, SkipReason: "no Cargo.toml found"}
	}
	bin, err := exec.LookPath("cargo")
	if err != nil {
		return Report{Skipped: true, SkipReason: "cargo binary not installed"}
	}
	start := time.Now()
	out, _, runErr := runCmd(ctx, cargoRoot, bin, "check", "--message-format=short", "--quiet")
	dur := time.Since(start).Milliseconds()
	if runErr != nil {
		return errorReport("cargo check", relPath(ws, cargoRoot), dur, runErr)
	}
	items := parseColonOutput(out, ws, cargoRoot, "cargo")
	return finalizeReport("cargo check", relPath(ws, cargoRoot), items, dur)
}

func runCmd(ctx context.Context, dir, bin string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var buf cappedBuf
	buf.limit = maxOutputBytes
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if ctx.Err() != nil {
		return buf.String(), -1, ctx.Err()
	}
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			return buf.String(), -1, err
		}
	}
	return buf.String(), code, nil
}

func errorReport(toolchain, root string, durMs int64, err error) Report {
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		msg = fmt.Sprintf("timed out after %dms", durMs)
	}
	return Report{
		Toolchain:  toolchain,
		Root:       root,
		DurationMs: durMs,
		Error:      msg,
	}
}

var (
	// Matches: path/file.go:12:5: message  OR  C:\path\file.go:12: message
	colonDiagRe = regexp.MustCompile(`^((?:[A-Za-z]:)?[^:\s][^:]*):(\d+):(?:(\d+):)?\s*(.+)$`)
	// Matches: src/foo.ts(12,5): error TS2304: Cannot find name 'x'.
	tsDiagRe = regexp.MustCompile(`^(.+?)\((\d+),(\d+)\):\s*(error|warning)\s+(.+)$`)
	// Matches: File "foo.py", line 12
	pyLineRe = regexp.MustCompile(`line\s+(\d+)`)
)

func parseGoOutput(out, ws, root string) []Item {
	var items []Item
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "vet:") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "vet:"))
			if line == "" || strings.HasPrefix(line, "# ") {
				continue
			}
		}
		m := colonDiagRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		file := normalizeFile(m[1], ws, root)
		ln, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		msg := strings.TrimSpace(m[4])
		if msg == "" {
			continue
		}
		items = append(items, Item{
			File:     file,
			Line:     ln,
			Col:      col,
			Severity: "error",
			Message:  msg,
			Source:   "go",
		})
	}
	return items
}

func parseTSOutput(out, ws, root string) []Item {
	var items []Item
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		m := tsDiagRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ln, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		items = append(items, Item{
			File:     normalizeFile(m[1], ws, root),
			Line:     ln,
			Col:      col,
			Severity: m[4],
			Message:  strings.TrimSpace(m[5]),
			Source:   "tsc",
		})
	}
	return items
}

func parseColonOutput(out, ws, root, source string) []Item {
	var items []Item
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "Found ") || strings.HasPrefix(line, "[*]") {
			continue
		}
		m := colonDiagRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ln, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		msg := strings.TrimSpace(m[4])
		sev := "error"
		if strings.HasPrefix(strings.ToLower(msg), "warning") {
			sev = "warning"
		}
		items = append(items, Item{
			File:     normalizeFile(m[1], ws, root),
			Line:     ln,
			Col:      col,
			Severity: sev,
			Message:  msg,
			Source:   source,
		})
	}
	return items
}

func parsePyCompileOutput(out, relFile string) []Item {
	ln := 0
	if m := pyLineRe.FindStringSubmatch(out); m != nil {
		ln, _ = strconv.Atoi(m[1])
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	msg := strings.TrimSpace(lines[len(lines)-1])
	if msg == "" {
		msg = strings.TrimSpace(out)
	}
	return []Item{{
		File:     relFile,
		Line:     ln,
		Severity: "error",
		Message:  msg,
		Source:   "python",
	}}
}

func finalizeReport(toolchain, root string, items []Item, durMs int64) Report {
	total := len(items)
	if len(items) > maxItems {
		items = items[:maxItems]
	}
	return Report{
		Toolchain:  toolchain,
		Root:       root,
		Items:      items,
		Total:      total,
		DurationMs: durMs,
	}
}

// FormatSummary formats a report into concise human/LLM-readable lines.
func FormatSummary(r Report) string {
	if r.Skipped {
		return fmt.Sprintf("Diagnostics skipped: %s.", r.SkipReason)
	}
	if r.Error != "" {
		return fmt.Sprintf("Diagnostics error (%s): %s.", r.Toolchain, r.Error)
	}
	if r.Total == 0 {
		return fmt.Sprintf("No diagnostics reported by %s (%dms).", r.Toolchain, r.DurationMs)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[diagnostics (%s) — %d issue(s)]:\n", r.Toolchain, r.Total)
	for _, it := range r.Items {
		loc := it.File
		if it.Line > 0 {
			if it.Col > 0 {
				loc = fmt.Sprintf("%s:%d:%d", it.File, it.Line, it.Col)
			} else {
				loc = fmt.Sprintf("%s:%d", it.File, it.Line)
			}
		}
		fmt.Fprintf(&sb, "- %s: %s\n", loc, it.Message)
	}
	if r.Total > len(r.Items) {
		fmt.Fprintf(&sb, "... and %d more issue(s)", r.Total-len(r.Items))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func findUp(startDir, stopRoot, marker string) string {
	cur := filepath.Clean(startDir)
	stop := filepath.Clean(stopRoot)
	for {
		if st, err := os.Stat(filepath.Join(cur, marker)); err == nil && !st.IsDir() {
			return cur
		}
		if cur == stop {
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur || !withinRoot(stop, parent) {
			return ""
		}
		cur = parent
	}
}

func withinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func normalizeFile(f, ws, root string) string {
	f = strings.TrimSpace(f)
	if !filepath.IsAbs(f) {
		f = filepath.Join(root, f)
	}
	return relPath(ws, f)
}

func relPath(ws, p string) string {
	if rel, err := filepath.Rel(ws, p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p)
}

type cappedBuf struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuf) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		return len(p), nil
	}
	if len(p) > rem {
		b.buf.Write(p[:rem])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuf) String() string { return b.buf.String() }

func extractPathArg(args json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return ""
	}
	for _, k := range []string{"path", "file_path", "file"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// Plugin registers the `diagnostics` tool and post-edit diagnostics middleware.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/diagnostics",
	Inject:      []string{tools.ServiceKey},
	Description: "Language diagnostics tool and automatic post-edit error feedback.",
	Apply: func(c *kernel.Context) error {
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		reg.Register(c, &tools.Tool{
			Name:     "diagnostics",
			Load:     tools.LoadDeferred,
			Group:    "diagnostics",
			Category: tools.CategoryRead,
			PathArgs: []string{"path"},
			Description: "Run fast language diagnostics (compiler, typechecker, or linter) on a file or directory in the workspace and return structured file:line:col errors and warnings. " +
				"Auto-detects Go (go vet), TypeScript (tsc), Python (ruff/py_compile), and Rust (cargo check).",
			Params: tools.Schema(map[string]any{
				"path": tools.Prop("string", "Optional workspace-relative file or directory path to check (defaults to workspace root)."),
			}),
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				rep := Check(ctx, call.Workspace, call.String("path"), false)
				return tools.Result{
					Content: FormatSummary(rep),
					IsError: rep.Error != "",
					Data:    rep,
				}, nil
			},
		})

		tools.PostExecute.Use(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			res, err := next(ctx, e)
			if err != nil {
				return res, err
			}
			if e.Denied || e.Parked || res.IsError {
				return res, nil
			}
			if e.Call.Name != "edit_file" && e.Call.Name != "write_file" {
				return res, nil
			}
			p := extractPathArg(e.Call.Args)
			if p == "" {
				return res, nil
			}
			rep := Check(ctx, e.Call.Workspace, p, true)
			if !rep.Skipped && rep.Total > 0 {
				if res.Content != "" {
					res.Content += "\n\n"
				}
				res.Content += FormatSummary(rep)
			}
			return res, nil
		})

		return nil
	},
})
