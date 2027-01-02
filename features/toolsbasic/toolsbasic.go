// Package toolsbasic is tools-basic: the model-facing consumers of the
// `shell` and `fs` capabilities — bash, read_file, write_file, edit_file,
// list_dir and delete_file. The tools know nothing about approval or rules;
// they map the call's run mode (Call.Mode) to a sandbox policy / fs access
// and resolve relative paths against Call.Workspace.
package toolsbasic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/fs"
	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/capabilities/shell"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Config is the plugin config.
type Config struct {
	DisableReadBatch bool `json:"disableReadBatch,omitempty"`
	// AllowHosts turns on the network allowlist in confined modes (empty =
	// no network in read-only mode, open network in sandbox mode).
	AllowHosts []string `json:"allowHosts,omitempty"`
	// DefaultTimeout / MaxTimeout bound bash (Go durations; 2m / 10m).
	DefaultTimeout string `json:"defaultTimeout,omitempty"`
	MaxTimeout     string `json:"maxTimeout,omitempty"`
	// MaxReadLines caps read_file output lines (default 2000).
	MaxReadLines int `json:"maxReadLines,omitempty"`
	// MaxResultBytes caps any tool result shown to the model (default 32KiB).
	MaxResultBytes int `json:"maxResultBytes,omitempty"`
}

type basic struct {
	c       *kernel.Context
	sh      shell.Shell
	fsys    fs.FS
	hosts   []string
	timeout time.Duration
	maxTime time.Duration
	lines   int
	maxRes  int
	jobs    *jobs
}

// EffectiveMode normalizes a call's run mode: "" is the default (sandbox);
// anything unknown fails closed to read-only.
func EffectiveMode(m string) string { return sandbox.EffectiveRunMode(m) }

// cacheEnv points package managers' caches at a temp directory the sandbox
// can write (the user's own ~/.npm, ~/Library/Caches, ~/go are read-only
// there), one per workspace so agents do not share a cache.
func cacheEnv(mode, workspace string) []string {
	if mode != agent.ModeSandbox || workspace == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(workspace))
	dir := filepath.Join("/tmp", "crewbase-cache", hex.EncodeToString(sum[:6]))
	return []string{
		"XDG_CACHE_HOME=" + dir,
		"npm_config_cache=" + filepath.Join(dir, "npm"),
		"PNPM_HOME=" + filepath.Join(dir, "pnpm"),
		"YARN_CACHE_FOLDER=" + filepath.Join(dir, "yarn"),
		"BUN_INSTALL_CACHE_DIR=" + filepath.Join(dir, "bun"),
		"PIP_CACHE_DIR=" + filepath.Join(dir, "pip"),
		"UV_CACHE_DIR=" + filepath.Join(dir, "uv"),
		"GOCACHE=" + filepath.Join(dir, "go-build"),
		"GOMODCACHE=" + filepath.Join(dir, "go-mod"),
		"CARGO_HOME=" + filepath.Join(dir, "cargo"),
	}
}

// PolicyFor maps a call to its sandbox policy.
func PolicyFor(call tools.Call, allowHosts []string) sandbox.Policy {
	p := sandbox.PolicyFor(EffectiveMode(call.Mode), call.Workspace, allowHosts)
	// the call's further roots (worktrees it holds) are writable like the
	// workspace, with their protected paths read-only
	if call.Offline {
		p.Network, p.AllowHosts = sandbox.NetworkNone, nil
	}
	if p.Mode == sandbox.ModeWorkspaceWrite && len(p.WritableRoots) > 0 {
		for _, r := range call.Roots {
			if filepath.IsAbs(r) && filepath.Clean(r) != "/" {
				p.WritableRoots = append(p.WritableRoots, r)
				p.ProtectedRoots = append(p.ProtectedRoots, agent.ProtectedPaths(r)...)
			}
		}
	}
	return p
}

// AccessFor maps a call to its fs access: host mode is unconfined, the
// other modes are confined to the workspace (read-only in read-only mode),
// with the coding CLIs' project config in it read-only.
func AccessFor(call tools.Call) (fs.Access, error) {
	a := fs.Access{Agent: call.Agent}
	switch EffectiveMode(call.Mode) {
	case agent.ModeHost:
		return a, nil
	case agent.ModeReadOnly:
		a.ReadOnly = true
	}
	if call.Workspace == "" || !filepath.IsAbs(call.Workspace) {
		return a, errors.New("no workspace is set for this agent; file access is not allowed in this mode")
	}
	a.Roots = []string{call.Workspace}
	a.Protected = agent.ProtectedPaths(call.Workspace)
	for _, r := range call.Roots {
		if filepath.IsAbs(r) {
			a.Roots = append(a.Roots, r)
			a.Protected = append(a.Protected, agent.ProtectedPaths(r)...)
		}
	}
	for _, r := range call.ReadRoots {
		if filepath.IsAbs(r) {
			a.Roots = append(a.Roots, r)
			a.Protected = append(a.Protected, r) // the whole folder: read only
		}
	}
	if sd := SpillDir(call); sd != "" {
		if fi, err := os.Lstat(sd); err == nil && fi.IsDir() {
			a.Roots = append(a.Roots, sd)
			a.Protected = append(a.Protected, sd) // spilled tool outputs: read only
		}
	}
	return a, nil
}

// ExpandHome expands a leading "~" or "~/..." to the current user's home
// directory. Used only in host mode so confined modes never escape their root.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			if p == "~" {
				return filepath.Clean(h)
			}
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

// ResolvePath resolves p against the call's workspace. Absolute paths are
// kept; in confined modes `~` is not expanded (it would escape the workspace
// silently), whereas in host mode `~` expands to the user's home directory
// and an unset workspace falls back to the home directory.
func ResolvePath(call tools.Call, p string) (string, error) {
	host := EffectiveMode(call.Mode) == agent.ModeHost
	if host && p != "" {
		p = ExpandHome(p)
	}
	if p == "" {
		p = "."
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	base := call.Workspace
	if base == "" && host {
		if h, err := os.UserHomeDir(); err == nil && filepath.IsAbs(h) {
			base = h
		}
	}
	if base == "" {
		return "", fmt.Errorf("relative path %q needs a workspace", p)
	}
	return filepath.Join(base, p), nil
}

func (b *basic) clipFor(ctx context.Context, call tools.Call, label, s string, extraSecrets ...string) (string, bool) {
	out, _, truncated := ClipOutputContext(ctx, call, label, s, b.maxRes, extraSecrets...)
	return out, truncated
}

// ---------------------------------------------------------------- bash

func (b *basic) bashTool() *tools.Tool {
	return &tools.Tool{
		Name: "bash",
		Description: "Run a shell command (/bin/sh -c) in the agent workspace and return its exit code and output. " +
			"Prefer read_file, edit_file, write_file, and list_dir over shell cat/sed/echo/ls; quote paths containing spaces and use cwd instead of chaining redundant `cd` commands. " +
			"In sandbox mode the command runs confined to the workspace with network access (installing dependencies and fetching work; package caches live in a private temp dir). " +
			"In read-only mode writes and network access are blocked. " +
			"If the result says the sandbox blocked the command, do not retry; ask the user for a wider run mode. " +
			"Git & safety: prefer new commits over amending, never skip hooks (--no-verify) or bypass signing unless explicitly requested, inspect git status before commands that could discard uncommitted work (checkout/restore/reset/clean, rm -rf), and confirm before destructive or force-push operations. " +
			"For anything long-running (builds, test suites, dev servers, downloads) pass background: true: it returns at once, " +
			"you keep working without sleep-polling, and you get notified when it ends (job_output / job_stop / job_list).",
		Params: tools.Schema(map[string]any{
			"command":         tools.Prop("string", "The command line to run."),
			"cwd":             tools.Prop("string", "Working directory (relative to the workspace). Default: the workspace."),
			"timeout_seconds": tools.Prop("number", "Timeout in seconds (default 120; background jobs 1800, at most 7200)."),
			"background":      tools.Prop("boolean", "Run in the background and return at once (default false)."),
			"secrets": map[string]any{
				"type":                 "object",
				"description":          "Optional map of environment variable name to user vault secret reference (e.g. {\"GITHUB_TOKEN\": \"vault:crewbase/github_token\"}). Resolved host-side into the command's environment so secret values never appear in the command text or model context.",
				"additionalProperties": map[string]any{"type": "string"},
			},
		}, "command"),
		Category: tools.CategoryExec,
		PathArgs: []string{"cwd"},
		Classify: func(call tools.Call) (string, string) {
			cmd := call.String("command")
			if EffectiveMode(call.Mode) == agent.ModeSandbox {
				return ClassifyCommandSandboxed(cmd), "bash: " + oneLine(cmd, 200)
			}
			return ClassifyCommand(cmd), "bash: " + oneLine(cmd, 200)
		},
		Execute: b.bash,
	}
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

func (b *basic) bash(ctx context.Context, call tools.Call) (tools.Result, error) {
	var args struct {
		Command    string            `json:"command"`
		Cwd        string            `json:"cwd"`
		Timeout    float64           `json:"timeout_seconds"`
		Background bool              `json:"background"`
		Secrets    map[string]string `json:"secrets"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	if strings.TrimSpace(args.Command) == "" {
		return tools.Errorf("command is empty"), nil
	}
	mode := EffectiveMode(call.Mode)
	cwd := args.Cwd
	if cwd == "" {
		cwd = call.Workspace
	}
	if cwd == "" && mode == agent.ModeHost {
		if h, err := os.UserHomeDir(); err == nil && filepath.IsAbs(h) {
			cwd = h
		}
	}
	if cwd == "" {
		return tools.Errorf("no workspace is set; pass an absolute cwd"), nil
	}
	cwd, err := ResolvePath(call, cwd)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	if mode != agent.ModeHost && call.Workspace == "" {
		return tools.Errorf("no workspace is set for this agent; commands are not allowed in %s mode", mode), nil
	}
	env := cacheEnv(mode, call.Workspace)
	var secretVals []string
	if len(args.Secrets) > 0 {
		secretEnv, err := b.resolveBashSecrets(ctx, args.Secrets)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		env = append(env, secretEnv...)
		for _, kv := range secretEnv {
			if _, v, ok := strings.Cut(kv, "="); ok && v != "" {
				secretVals = append(secretVals, v)
			}
		}
	}
	if args.Background {
		timeout := DefaultJobTimeout
		if args.Timeout > 0 {
			timeout = min(time.Duration(args.Timeout*float64(time.Second)), MaxJobTimeout)
		}
		return b.jobs.start(ctx, call, args.Command, shell.ExecRequest{
			Command: args.Command, Cwd: cwd, Timeout: timeout, Policy: PolicyFor(call, b.hosts), Env: env,
		}, secretVals)
	}
	timeout := b.timeout
	if args.Timeout > 0 {
		timeout = time.Duration(args.Timeout * float64(time.Second))
	}
	if timeout > b.maxTime {
		timeout = b.maxTime
	}
	res, err := b.sh.Exec(ctx, shell.ExecRequest{
		Command: args.Command, Cwd: cwd, Timeout: timeout,
		Policy: PolicyFor(call, b.hosts), Env: env,
	})
	if err != nil {
		if errors.Is(err, sandbox.ErrUnavailable) {
			return tools.Result{IsError: true, Content: fmt.Sprintf("%v\nThe command was NOT run. The sandbox backend is unavailable; tell the user (e.g. start Docker) instead of retrying.", err),
				Data: map[string]any{"code": sandbox.CodeUnavailable}}, nil
		}
		return tools.Errorf("command could not be run: %v", err), nil
	}
	return b.formatRun(ctx, call, res, secretVals), nil
}

func (b *basic) formatRun(ctx context.Context, call tools.Call, r shell.RunResult, secretVals []string) tools.Result {
	var s strings.Builder
	switch {
	case r.TimedOut:
		fmt.Fprintf(&s, "Command timed out after %s and was killed.\n", r.Duration.Round(time.Millisecond))
	case r.Cancelled:
		s.WriteString("Command was cancelled.\n")
	default:
		fmt.Fprintf(&s, "Exit code: %d\n", r.ExitCode)
	}
	if r.Stdout != "" {
		s.WriteString("<stdout>\n" + r.Stdout)
		if !strings.HasSuffix(r.Stdout, "\n") {
			s.WriteString("\n")
		}
		s.WriteString("</stdout>\n")
	}
	if r.Stderr != "" {
		s.WriteString("<stderr>\n" + r.Stderr)
		if !strings.HasSuffix(r.Stderr, "\n") {
			s.WriteString("\n")
		}
		s.WriteString("</stderr>\n")
	}
	if r.Truncated {
		s.WriteString("(output was truncated)\n")
	}
	if r.Blocked {
		s.WriteString("The sandbox blocked an operation of this command (it is not a bug in the command). Do not retry it as is; " +
			"stay inside the workspace (and without network in read-only mode), or ask the user to switch to a wider run mode.\n")
	}
	if r.Enforcement == sandbox.EnforcementPartial {
		s.WriteString("Note: sandbox enforcement is partial")
		if len(r.Limits) > 0 {
			s.WriteString(" (" + strings.Join(r.Limits, "; ") + ")")
		}
		s.WriteString(".\n")
	}
	out, _ := b.clipFor(ctx, call, "bash", s.String(), secretVals...)
	return tools.Result{Content: out, IsError: r.ExitCode != 0 || r.TimedOut || r.Cancelled || r.Blocked, Blocked: r.Blocked, Data: r}
}

// ---------------------------------------------------------------- files

func (b *basic) fileCtx(call tools.Call, p string) (fs.Access, string, error) {
	a, err := AccessFor(call)
	if err != nil {
		return a, "", err
	}
	abs, err := ResolvePath(call, p)
	return a, abs, err
}

func (b *basic) readTool() *tools.Tool {
	return &tools.Tool{
		Name: "read_file",
		Description: "Read a text file (use list_dir for directories). Returns numbered lines (`N<TAB>text`); do not include line-number prefixes in edit_file arguments. " +
			"Use offset/limit for large files. For the same literal across several files prefer read_batch when available. For full contents call read_file in parallel. A file must be read before it can be edited or overwritten.",
		Params: tools.Schema(map[string]any{
			"path":   tools.Prop("string", "File path, relative to the workspace or absolute."),
			"offset": tools.Prop("integer", "First line to return (1-based, default 1)."),
			"limit":  tools.Prop("integer", "Maximum number of lines (default 2000)."),
		}, "path"),
		Category:     tools.CategoryRead,
		PathArgs:     []string{"path"},
		AllowedRoots: []string{SpillBaseDir()},
		Classify:     func(call tools.Call) (string, string) { return tools.CategoryRead, "read " + call.String("path") },
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Path   string `json:"path"`
				Offset int    `json:"offset"`
				Limit  int    `json:"limit"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			a, p, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			f, err := b.fsys.Read(ctx, a, p)
			if err != nil {
				return tools.Errorf("read_file: %v", err), nil
			}
			head := f.Content
			if len(head) > 8192 {
				head = head[:8192]
			}
			if bytes.IndexByte(head, 0) >= 0 {
				return tools.Text(fmt.Sprintf("%s is a binary file (%d bytes); not shown.", args.Path, f.Size)), nil
			}
			return tools.Text(b.numbered(string(f.Content), args.Offset, args.Limit)), nil
		},
	}
}

func (b *basic) numbered(content string, offset, limit int) string {
	if content == "" {
		return "(empty file)"
	}
	if offset < 1 {
		offset = 1
	}
	if limit <= 0 || limit > b.lines {
		limit = b.lines
	}
	lines := strings.SplitAfter(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if offset > len(lines) {
		return fmt.Sprintf("(offset %d is past the end: the file has %d lines)", offset, len(lines))
	}
	end := min(offset-1+limit, len(lines))
	var s strings.Builder
	for i := offset - 1; i < end; i++ {
		fmt.Fprintf(&s, "%6d\t%s", i+1, strings.TrimRight(lines[i], "\r\n")+"\n")
		if s.Len() > b.maxRes {
			fmt.Fprintf(&s, "…[stopped at line %d: output limit; use offset to continue]\n", i+1)
			return s.String()
		}
	}
	if end < len(lines) {
		fmt.Fprintf(&s, "…[%d more lines; use offset=%d to continue]\n", len(lines)-end, end+1)
	}
	return s.String()
}

func (b *basic) writeTool() *tools.Tool {
	return &tools.Tool{
		Name: "write_file",
		Description: "Create a new file or overwrite an existing file with full content (parent directories are created). " +
			"Prefer edit_file for modifying existing files; use write_file only for new files or full rewrites. Overwriting an existing file requires reading it first. Do not create unsolicited documentation or README files unless asked.",
		Params: tools.Schema(map[string]any{
			"path":    tools.Prop("string", "File path, relative to the workspace or absolute."),
			"content": tools.Prop("string", "Full file content."),
		}, "path", "content"),
		Category: tools.CategoryWrite,
		PathArgs: []string{"path"},
		Classify: func(call tools.Call) (string, string) { return tools.CategoryWrite, "write " + call.String("path") },
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct{ Path, Content string }
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			a, p, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			r, err := b.fsys.Write(ctx, a, p, []byte(args.Content))
			if err != nil {
				return tools.Errorf("write_file: %v", err), nil
			}
			verb := "Updated"
			if r.Created {
				verb = "Created"
			}
			return tools.Result{Content: fmt.Sprintf("%s %s (%d bytes).", verb, args.Path, r.Bytes), FileDigest: r.Digest, Data: r}, nil
		},
	}
}

func (b *basic) editTool() *tools.Tool {
	return &tools.Tool{
		Name: "edit_file",
		Description: "Replace one exact occurrence of old_string with new_string in a file. " +
			"old_string must match the file content exactly (including tabs/spaces after the `N<TAB>` prefix from read_file — never include line numbers) and occur exactly once; include surrounding lines if needed for uniqueness. " +
			"Prefer editing existing files over creating new ones. The file must have been read since it last changed.",
		Params: tools.Schema(map[string]any{
			"path":       tools.Prop("string", "File path, relative to the workspace or absolute."),
			"old_string": tools.Prop("string", "Exact text to replace."),
			"new_string": tools.Prop("string", "Replacement text."),
		}, "path", "old_string", "new_string"),
		Category: tools.CategoryWrite,
		PathArgs: []string{"path"},
		Classify: func(call tools.Call) (string, string) { return tools.CategoryWrite, "edit " + call.String("path") },
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Path string `json:"path"`
				Old  string `json:"old_string"`
				New  string `json:"new_string"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			a, p, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			r, err := b.fsys.Edit(ctx, a, p, args.Old, args.New)
			if err != nil {
				return tools.Errorf("edit_file: %v", err), nil
			}
			return tools.Result{Content: fmt.Sprintf("Edited %s.", args.Path), FileDigest: r.Digest, Data: r}, nil
		},
	}
}

const maxListEntries = 1000

func (b *basic) listTool() *tools.Tool {
	return &tools.Tool{
		Name:        "list_dir",
		Description: "List a directory (not recursive). Directories end with '/'.",
		Params: tools.Schema(map[string]any{
			"path": tools.Prop("string", "Directory, relative to the workspace or absolute. Default: the workspace."),
		}),
		Category: tools.CategoryRead,
		PathArgs: []string{"path"},
		Classify: func(call tools.Call) (string, string) { return tools.CategoryRead, "list " + call.String("path") },
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct{ Path string }
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			a, p, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			ents, err := b.fsys.List(ctx, a, p)
			if err != nil {
				return tools.Errorf("list_dir: %v", err), nil
			}
			if len(ents) == 0 {
				return tools.Text("(empty directory)"), nil
			}
			var s strings.Builder
			for i, e := range ents {
				if i == maxListEntries {
					fmt.Fprintf(&s, "…[%d more entries]\n", len(ents)-i)
					break
				}
				switch {
				case e.IsDir:
					s.WriteString(e.Name + "/\n")
				case e.Symlink:
					s.WriteString(e.Name + "@\n")
				default:
					fmt.Fprintf(&s, "%s\t%d\n", e.Name, e.Size)
				}
			}
			out, _ := b.clipFor(ctx, call, "list_dir", s.String())
			return tools.Text(out), nil
		},
	}
}

func (b *basic) deleteTool() *tools.Tool {
	return &tools.Tool{
		Name:        "delete_file",
		Description: "Delete a file, or a directory when recursive is true. Inspect the target first; never delete unfamiliar files or user work without confirmation.",
		Params: tools.Schema(map[string]any{
			"path":      tools.Prop("string", "Path, relative to the workspace or absolute."),
			"recursive": tools.Prop("boolean", "Delete a directory and its contents."),
		}, "path"),
		Category: tools.CategoryDelete,
		PathArgs: []string{"path"},
		Classify: func(call tools.Call) (string, string) {
			if EffectiveMode(call.Mode) == agent.ModeSandbox {
				// confined to the workspace, where writing is already allowed
				return tools.CategoryWrite, "delete " + call.String("path")
			}
			return tools.CategoryDelete, "delete " + call.String("path")
		},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Path      string `json:"path"`
				Recursive bool   `json:"recursive"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			a, p, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			if err := b.fsys.Delete(ctx, a, p, args.Recursive); err != nil {
				return tools.Errorf("delete_file: %v", err), nil
			}
			return tools.Text("Deleted " + args.Path + "."), nil
		},
	}
}

// Plugin registers the basic tools on the `tools` registry.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/tools-basic",
	Description: "bash, read_file, write_file, edit_file, list_dir, delete_file, glob_files, grep_search, request_secret, ask_user (consumers of shell + fs).",
	Inject:      []string{tools.ServiceKey, shell.ServiceKey, fs.ServiceKey},
	Optional:    []string{credentials.ServiceKey, approval.ServiceKey, agent.ServiceKey, llm.ServiceKey, session.ServiceKey},
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		b := &basic{
			c:       c,
			sh:      kernel.Use[shell.Shell](c, shell.ServiceKey),
			fsys:    kernel.Use[fs.FS](c, fs.ServiceKey),
			hosts:   cfg.AllowHosts,
			timeout: 2 * time.Minute, maxTime: 10 * time.Minute,
			lines: cfg.MaxReadLines, maxRes: cfg.MaxResultBytes,
		}
		if cfg.DefaultTimeout != "" {
			if b.timeout, err = time.ParseDuration(cfg.DefaultTimeout); err != nil {
				return fmt.Errorf("tools-basic: defaultTimeout: %w", err)
			}
		}
		if cfg.MaxTimeout != "" {
			if b.maxTime, err = time.ParseDuration(cfg.MaxTimeout); err != nil {
				return fmt.Errorf("tools-basic: maxTimeout: %w", err)
			}
		}
		if b.lines <= 0 {
			b.lines = 2000
		}
		if b.maxRes <= 0 {
			b.maxRes = DefaultMaxResultBytes
		}
		b.jobs = &jobs{b: b, c: c, all: map[string]*job{}}
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		read := b.readTool()
		for _, t := range []*tools.Tool{b.bashTool(), read, b.writeTool(), b.editTool(), b.listTool(), b.deleteTool(), b.globTool(), b.grepTool(), b.requestSecretTool(), b.askUserTool()} {
			reg.Register(c, t)
		}
		if !cfg.DisableReadBatch {
			reg.Register(c, b.batchTool(reg, read))
		}
		for _, t := range b.jobs.tools() {
			t.Load, t.Group = tools.LoadDeferred, "jobs"
			reg.Register(c, t)
		}
		tools.Guard.Listen(c, func(_ context.Context, d *tools.Decision) (string, bool) {
			if reason, denied := b.guardDaemonSecrets(d); denied {
				return reason, true
			}
			return b.guardSpillIsolation(d)
		})
		agent.Deleted.Listen(c, b.jobs.stopAll)
		if pa, ok := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey); ok {
			env := Environment(c)
			pa.Register(c, &prompt.Fragment{Name: "environment", Order: 12, Render: func(string) string { return env }})
			pa.Register(c, &prompt.Fragment{Name: "secrets", Order: 13, Render: func(string) string {
				if b.creds() == nil {
					return ""
				}
				return SecretGuidance
			}})
		}
		return nil
	},
})

// Environment tells the model where its commands run, so it uses the
// right tools the first time (BSD `stat -f` on macOS, not GNU `stat -c`).
func Environment(c *kernel.Context) string {
	host := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[runtime.GOOS]
	if host == "" {
		host = runtime.GOOS
	}
	userland := ""
	switch runtime.GOOS {
	case "darwin":
		userland = " with BSD userland (e.g. `stat -f`, `md5`, `sed -i ''`; no GNU coreutils unless installed)"
	case "linux":
		userland = " with GNU userland"
	}
	s := fmt.Sprintf("Commands (bash) run with /bin/sh on %s %s%s.", host, runtime.GOARCH, userland)
	if sb, ok := kernel.Lookup[sandbox.Sandbox](c, sandbox.ServiceKey); ok && sb.Name() == "docker" {
		s = fmt.Sprintf("In read-only and sandbox modes commands (bash) run with /bin/sh inside a Linux container with the workspace mounted; in host mode they run on %s %s%s.", host, runtime.GOARCH, userland)
	}
	return s
}

func (b *basic) guardDaemonSecrets(d *tools.Decision) (string, bool) {
	if d == nil || d.Call == nil || d.Tool == nil || len(d.Tool.PathArgs) == 0 {
		return "", false
	}
	var roots []string
	if ag, ok := kernel.Lookup[*agent.Registry](b.c, agent.ServiceKey); ok && ag.Root() != "" {
		roots = append(roots, ag.Root())
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		roots = append(roots, filepath.Join(h, ".crewbase"))
	}
	if envHome := os.Getenv("CREWBASE_HOME"); envHome != "" {
		roots = append(roots, envHome)
	}
	if len(roots) == 0 {
		return "", false
	}
	var protected []string
	for _, r := range roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		base := resolveReal(abs)
		for _, secret := range []string{"vault", "token", "relay-key.pem"} {
			protected = append(protected, filepath.Join(base, secret))
		}
	}
	for _, val := range extractPathArgs(d.Call, d.Tool.PathArgs) {
		resolved, err := ResolvePath(*d.Call, val)
		if err != nil {
			continue
		}
		real := resolveReal(resolved)
		for _, p := range protected {
			if agent.UnderFold(real, p) {
				return fmt.Sprintf("path %q is inside Crewbase's encrypted secret storage; use request_secret or crew_* control tools instead of direct file access", val), true
			}
		}
	}
	return "", false
}

func (b *basic) guardSpillIsolation(d *tools.Decision) (string, bool) {
	if d == nil || d.Call == nil || d.Tool == nil || len(d.Tool.PathArgs) == 0 {
		return "", false
	}
	if EffectiveMode(d.Call.Mode) == agent.ModeHost {
		return "", false
	}
	baseReal := resolveReal(SpillBaseDir())
	if baseReal == "" || baseReal == "/" {
		return "", false
	}
	legacyBase := resolveReal(filepath.Join(os.TempDir(), spillRootName))
	if legacyBase == baseReal || legacyBase == "/" {
		legacyBase = ""
	}
	ownDir := ""
	if sd := SpillDir(*d.Call); sd != "" {
		ownDir = resolveReal(sd)
	}
	for _, val := range extractPathArgs(d.Call, d.Tool.PathArgs) {
		resolved, err := ResolvePath(*d.Call, val)
		if err != nil {
			continue
		}
		real := resolveReal(resolved)
		inSpillBase := agent.UnderFold(real, baseReal) || (legacyBase != "" && agent.UnderFold(real, legacyBase))
		if inSpillBase {
			if d.Category != tools.CategoryRead {
				return fmt.Sprintf("path %q is inside read-only spilled tool output storage", val), true
			}
			if ownDir == "" || !agent.UnderFold(real, ownDir) {
				return fmt.Sprintf("path %q belongs to another session's spilled tool output", val), true
			}
		}
	}
	return "", false
}

func extractPathArgs(call *tools.Call, keys []string) []string {
	var raw map[string]any
	if call.Decode(&raw) != nil {
		return nil
	}
	var out []string
	for mk, mv := range raw {
		matched := false
		for _, k := range keys {
			if strings.EqualFold(mk, k) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		switch v := mv.(type) {
		case string:
			if v != "" {
				out = append(out, v)
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func resolveReal(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(resolveReal(parent), filepath.Base(p))
}
