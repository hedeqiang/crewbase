package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

// turnSink collects streamed chunks, tool calls, permission checks and final
// messages from a local CLI driver and records them into the Crewbase session.
type turnSink struct {
	c        *kernel.Context
	disp     kernel.Dispatcher
	a        *agent.Agent
	ss       *session.Session
	in       agent.Input
	modelRef llm.ModelRef
	effMode  string
	ws       string

	mu           sync.Mutex
	parts        []llm.Part
	toolNames    map[string]string
	toolDone     map[string]bool
	steps        int
	streamCtx    context.Context
	streamCancel context.CancelFunc
}

func newTurnSink(c *kernel.Context, disp kernel.Dispatcher, a *agent.Agent, ss *session.Session, in agent.Input, localID string) *turnSink {
	return &turnSink{
		c:         c,
		disp:      disp,
		a:         a,
		ss:        ss,
		in:        in,
		modelRef:  llm.ModelRef{Provider: "local", Model: localID},
		effMode:   agent.Stricter(a.Mode(), in.Mode),
		ws:        a.Workspace(),
		toolNames: map[string]string{},
		toolDone:  map[string]bool{},
	}
}

func (t *turnSink) emit(c llm.Chunk) {
	if c.Type != "done" && c.Text != "" {
		agentloop.Stream.Emit(t.disp, agentloop.StreamEvent{Agent: t.a.ID(), Session: t.ss.ID(), Chunk: c})
	}
}

func (t *turnSink) ensureStreamCtx(ctx context.Context) context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.streamCtx == nil {
		t.streamCtx, t.streamCancel = context.WithCancel(ctx)
	}
	return t.streamCtx
}

func (t *turnSink) finishStream(emit bool) {
	t.mu.Lock()
	sctx, cancel := t.streamCtx, t.streamCancel
	t.streamCtx, t.streamCancel = nil, nil
	t.mu.Unlock()
	if sctx == nil {
		return
	}
	defer cancel()
	var flushFn llm.StreamFlushFunc
	if emit {
		flushFn = t.emit
	}
	fctx := llm.WithStreamFlush(sctx, flushFn)
	out, err := llm.StreamChunk.Run(t.disp, fctx, llm.Chunk{Type: "done"}, func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if emit && err == nil {
		t.emit(out)
	}
}

func (t *turnSink) emitChunk(ctx context.Context, typ, text string) {
	if text == "" || ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	if n := len(t.parts); n > 0 && t.parts[n-1].Type == typ {
		t.parts[n-1].Text += text
	} else {
		t.parts = append(t.parts, llm.Part{Type: typ, Text: text})
	}
	t.mu.Unlock()

	// Match the standard model path. StreamChunk owns streaming policy,
	// and Response processes the complete reply before it is recorded.
	ch := llm.Chunk{Type: typ, Text: text}
	sctx := llm.WithStreamFlush(t.ensureStreamCtx(ctx), t.emit)
	out, err := llm.StreamChunk.Run(t.disp, sctx, ch, func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if err != nil {
		return
	}
	t.emit(out)
}

func (t *turnSink) emitThinking(ctx context.Context, delta string) {
	t.emitChunk(ctx, "thinking", delta)
}

func (t *turnSink) emitText(ctx context.Context, delta string) {
	t.emitChunk(ctx, "text", delta)
}

func (t *turnSink) ensureToolCall(callID, name string, args any) string {
	if callID == "" {
		callID = session.NewID("tc")
	}
	if name == "" {
		name = "tool"
	}
	t.mu.Lock()
	if existing, ok := t.toolNames[callID]; ok {
		t.mu.Unlock()
		return existing
	}
	t.toolNames[callID] = name
	t.steps++
	t.mu.Unlock()

	// External tool calls and approvals go straight to the session, outside
	// the model and tools middleware. Apply the shared secret policy once.
	if summary, ok := args.(string); ok {
		args = map[string]string{"summary": summary}
	}
	raw := json.RawMessage("{}")
	if args != nil {
		if b, err := json.Marshal(args); err == nil {
			raw = redact.RedactJSON(b)
		}
	}
	_, _ = t.ss.Append(session.TypeToolCall, t.a.ID(), session.ToolCallData{
		Call: llm.ToolCall{ID: callID, Name: name, Args: raw},
	})
	return name
}

func (t *turnSink) finishTool(callID, fallbackName, content string, isErr, denied bool) {
	if callID == "" {
		return
	}
	t.mu.Lock()
	if t.toolDone[callID] {
		t.mu.Unlock()
		return
	}
	name := t.toolNames[callID]
	if name == "" {
		name = fallbackName
		if name == "" {
			name = "tool"
		}
		t.toolNames[callID] = name
		t.steps++
		t.mu.Unlock()
		_, _ = t.ss.Append(session.TypeToolCall, t.a.ID(), session.ToolCallData{
			Call: llm.ToolCall{ID: callID, Name: name, Args: json.RawMessage("{}")},
		})
		t.mu.Lock()
	}
	t.toolDone[callID] = true
	t.mu.Unlock()

	var scrubbed string
	if isErr || denied {
		scrubbed = scrubToolDiagnostic(content)
	} else {
		scrubbed = redact.Redact(content)
	}
	if r := []rune(scrubbed); len(r) > 4096 {
		scrubbed = string(r[:4096]) + "…"
	}
	_, _ = t.ss.Append(session.TypeToolResult, t.a.ID(), session.ToolResultData{
		ToolResult: llm.ToolResult{
			CallID:  callID,
			Name:    name,
			Content: scrubbed,
			IsError: isErr || denied,
		},
		Denied: denied, External: true,
	})
}

func (t *turnSink) closeOpenTools(cancelled bool) {
	t.finishStream(false)
	t.mu.Lock()
	var open []struct{ id, name string }
	for id, name := range t.toolNames {
		if !t.toolDone[id] {
			open = append(open, struct{ id, name string }{id, name})
		}
	}
	t.mu.Unlock()
	for _, item := range open {
		if cancelled {
			t.finishTool(item.id, item.name, "已取消", true, false)
		} else {
			t.finishTool(item.id, item.name, "未收到工具完成回执", true, false)
		}
	}
}

// Resolve authority from actual directory boundaries. Never fold the case of
// an allowed root (a differently cased sibling can exist on Linux), or
// follow an unverified link when creating missing nested directories.
func protectedPath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		switch strings.ToLower(part) {
		case ".git", ".gitmodules", ".ssh", ".gnupg", ".aws", ".config", ".claude.json", ".netrc", ".npmrc":
			return true
		}
		for _, name := range agent.CLIConfigNames {
			if strings.EqualFold(part, name) {
				return true
			}
		}
	}
	return false
}

func (t *turnSink) allowedPath(path string, write bool) (root, rel string, ok bool) {
	if path == "" || t.ws == "" {
		return "", "", false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(t.ws, path)
	}
	path = filepath.Clean(path)
	if protectedPath(path) {
		return "", "", false
	}
	rw, ro := t.a.ExtraRoots()
	roots := append([]string{t.ws}, rw...)
	if !write {
		roots = append(roots, ro...)
	}
	for _, dir := range roots {
		if !filepath.IsAbs(dir) {
			continue
		}
		actual, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		name, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(name) {
			name, err = filepath.Rel(actual, path)
			if err != nil || !filepath.IsLocal(name) {
				continue
			}
		}
		if name != "." {
			cur := actual
			for _, part := range strings.Split(name, string(filepath.Separator)) {
				cur = filepath.Join(cur, part)
				st, err := os.Lstat(cur)
				if os.IsNotExist(err) {
					break
				}
				if err != nil || st.Mode()&os.ModeSymlink != 0 {
					return "", "", false
				}
			}
		}
		return actual, name, true
	}
	return "", "", false
}

// askPermission evaluates run-mode guards and routes interactive approvals
// through @crewbase/approval (fail-closed).
func (t *turnSink) askPermission(ctx context.Context, callID, toolName, category, summary, preview string, targetPaths []string, args any) (allow bool, remember bool) {
	if category == "" {
		category = "exec"
	}
	// Re-evaluate live run mode downgrade.
	mode := agent.Stricter(t.effMode, t.a.Mode())
	if mode == agent.ModeReadOnly && category != "read" {
		name := t.ensureToolCall(callID, toolName, args)
		t.finishTool(callID, name, "只读模式下禁止执行写入或命令操作", true, true)
		return false, false
	}
	if ctx.Err() != nil {
		return false, false
	}
	name := t.ensureToolCall(callID, toolName, args)
	if mode == agent.ModeHost {
		// Full access is intentionally unconfined. The user selected the host
		// preset, so do not add a second approval or protected-path gate here.
		return true, false
	}
	for _, p := range targetPaths {
		if protectedPath(p) {
			t.finishTool(callID, name, "禁止访问受保护的配置或凭据路径", true, true)
			return false, false
		}
	}

	// Run-mode presets (docs/06-security-model.md §2):
	// - read is allowed in all modes when within workspace;
	// - workspace writes (non-delete) inside allowed roots are auto-allowed in sandbox/host;
	// - host mode returns above with no additional approval or path gate.
	switch {
	case category == "pay" || category == "payment":
		t.finishTool(callID, name, "外部支付操作已被安全策略拦截", true, true)
		return false, false
	case category == "read" && len(targetPaths) > 0:
		allInside := true
		for _, p := range targetPaths {
			if _, _, ok := t.allowedPath(p, false); !ok {
				allInside = false
				break
			}
		}
		if allInside {
			return true, false
		}
	case (mode == agent.ModeSandbox || mode == agent.ModeHost) && category == "write" && len(targetPaths) > 0:
		allInside := true
		for _, p := range targetPaths {
			if _, _, ok := t.allowedPath(p, true); !ok {
				allInside = false
				break
			}
		}
		if allInside {
			return true, false
		}
	case mode == agent.ModeSandbox && category == "exec" && t.safeWorkspaceCommand(args, summary):
		// The sandbox is intended to let an agent work through ordinary local
		// development tasks. Keep approval for commands whose impact cannot be
		// inferred from a small, explicit allowlist.
		return true, false
	case mode == agent.ModeHost && (category == "exec" || category == "write" || category == "delete"):
		return true, false
	}

	apr, ok := kernel.Lookup[*approval.Service](t.c, approval.ServiceKey)
	if !ok || apr == nil {
		t.finishTool(callID, name, "审批服务不可用，操作已拒绝", true, true)
		return false, false
	}
	if summary == "" {
		summary = fmt.Sprintf("%s (%s)", name, category)
	}
	t.a.SetApprovalWaiting(t.ss.ID(), callID, true)
	dec := apr.Ask(ctx, t.ss, approval.Request{
		CallID:          callID,
		Session:         t.ss.ID(),
		Agent:           t.a.ID(),
		Tool:            name,
		Category:        category,
		Summary:         redact.Redact(summary),
		Preview:         redact.Redact(preview),
		Rememberable:    category != "pay",
		ConfirmRemember: category == "publish",
	})
	t.a.SetApprovalWaiting(t.ss.ID(), callID, false)
	if dec.Outcome != approval.OutcomeAllowedOnce || ctx.Err() != nil || agent.Stricter(mode, t.a.Mode()) != mode {
		msg := "操作未获批准"
		if dec.Message != "" {
			msg += "：" + dec.Message
		}
		t.finishTool(callID, name, msg, true, true)
		return false, false
	}
	return true, dec.Remember
}

// safeWorkspaceCommand covers read-only inspection and common local
// development commands. Shell composition, environment variable prefixes,
// dangerous flags, protected paths, and paths outside the workspace stay
// interactive so they require explicit approval.
func (t *turnSink) safeWorkspaceCommand(args any, summary string) bool {
	return checkSafeWorkspaceCommand(t, args, summary)
}

func safeWorkspaceCommand(args any, summary string) bool {
	return checkSafeWorkspaceCommand(nil, args, summary)
}

func checkSafeWorkspaceCommand(t *turnSink, args any, summary string) bool {
	command := ""
	switch v := args.(type) {
	case map[string]string:
		command = v["command"]
	case map[string]any:
		if s, ok := v["command"].(string); ok {
			command = s
		}
	case json.RawMessage:
		var m map[string]any
		if json.Unmarshal(v, &m) == nil {
			if s, ok := m["command"].(string); ok {
				command = s
			}
		}
	}
	if strings.TrimSpace(command) == "" {
		command = strings.TrimSpace(summary)
		command = strings.TrimPrefix(command, "run ")
	}
	// Reject shell metacharacters, command/variable expansion, quotes/escapes
	// that could hide path traversal, and tilde home-directory expansion.
	if command == "" || strings.ContainsAny(command, ";&|><`\n\r$()~\"'\\") {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	// Reject KEY=VAL environment variable prefixes (e.g. LD_PRELOAD=..., NODE_OPTIONS=...).
	if strings.Contains(fields[0], "=") {
		return false
	}
	// Reject path-qualified binaries outside standard names (e.g. ./evil, /tmp/ls).
	if strings.Contains(fields[0], "/") {
		return false
	}
	base := fields[0]
	safe := map[string]bool{
		"pwd": true, "ls": true, "find": true, "rg": true, "grep": true,
		"cat": true, "head": true, "tail": true,
		"sort": true, "uniq": true, "wc": true, "file": true, "which": true,
		"gofmt": true, "go": true, "cargo": true, "pytest": true, "ruff": true,
		"make": true, "npm": true, "pnpm": true, "yarn": true, "bun": true,
		"tsc": true, "eslint": true, "prettier": true, "vitest": true, "jest": true,
		"git": true,
	}
	if !safe[base] {
		return false
	}

	rest := fields[1:]
	isWriteCmd := base == "gofmt"

	// Command-specific dangerous flag & subcommand checks.
	switch base {
	case "find":
		for _, f := range rest {
			switch strings.ToLower(f) {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fls", "-fprint", "-fprint0", "-fprintf":
				return false
			}
		}
	case "rg":
		for _, f := range rest {
			if f == "--pre" || strings.HasPrefix(f, "--pre=") || f == "--pre-glob" || strings.HasPrefix(f, "--pre-glob=") {
				return false
			}
		}
	case "go":
		sub := ""
		for _, f := range rest {
			if strings.HasPrefix(f, "-") {
				if strings.HasPrefix(f, "-exec") || strings.HasPrefix(f, "-toolexec") || strings.HasPrefix(f, "-overlay") {
					return false
				}
				continue
			}
			sub = f
			break
		}
		switch sub {
		case "test", "vet", "build", "fmt", "list", "version":
		default:
			return false
		}
		for _, f := range rest {
			if f == "-exec" || strings.HasPrefix(f, "-exec=") || f == "-toolexec" || strings.HasPrefix(f, "-toolexec=") || f == "-overlay" || strings.HasPrefix(f, "-overlay=") {
				return false
			}
		}
	case "git":
		sub := ""
		for i, f := range rest {
			if f == "-c" || strings.HasPrefix(f, "-c=") ||
				f == "-C" || strings.HasPrefix(f, "-C") && len(f) > 2 ||
				f == "--config-env" || strings.HasPrefix(f, "--config-env=") ||
				f == "--git-dir" || strings.HasPrefix(f, "--git-dir=") ||
				f == "--work-tree" || strings.HasPrefix(f, "--work-tree=") ||
				f == "--exec-path" || strings.HasPrefix(f, "--exec-path=") ||
				f == "--upload-pack" || strings.HasPrefix(f, "--upload-pack=") ||
				f == "--receive-pack" || strings.HasPrefix(f, "--receive-pack=") ||
				f == "--ext-diff" || f == "--textconv" ||
				f == "--amend" || f == "--no-verify" || f == "--force" || f == "-f" {
				return false
			}
			if sub == "" && !strings.HasPrefix(f, "-") {
				sub = f
				// Flags before subcommand must not take arbitrary path/config values.
				if i > 0 {
					for _, pf := range rest[:i] {
						if !strings.HasPrefix(pf, "-") {
							return false
						}
					}
				}
			}
		}
		switch sub {
		case "status", "diff", "log", "show", "branch", "blame":
		case "add", "commit":
			isWriteCmd = true
		default:
			return false
		}
	}

	// Validate path arguments against workspace boundaries and protectedPath.
	checkArgPath := func(arg string, write bool) bool {
		p := arg
		if p == "./..." {
			p = "."
		} else if strings.HasSuffix(p, "/...") {
			p = strings.TrimSuffix(p, "/...")
		}
		if p == "" {
			return true
		}
		if strings.HasPrefix(p, "~") || protectedPath(p) {
			return false
		}
		if t != nil && t.ws != "" {
			_, _, ok := t.allowedPath(p, write)
			return ok
		}
		// Without a turnSink workspace, still reject absolute paths and parent traversal.
		if filepath.IsAbs(p) {
			return false
		}
		clean := filepath.Clean(p)
		return clean == "." || filepath.IsLocal(clean)
	}

	// File-reading/listing commands treat positional args as paths; for rg/grep
	// the first positional arg is the pattern and subsequent args are paths.
	filePosStart := -1
	switch base {
	case "ls", "find", "cat", "head", "tail", "sort", "uniq", "wc", "file", "gofmt":
		filePosStart = 0
	case "rg", "grep":
		filePosStart = 1
	}

	posIdx := 0
	nextArgIsPath := false
	nextArgIsWrite := false
	for _, f := range rest {
		if nextArgIsPath {
			write := isWriteCmd || nextArgIsWrite
			nextArgIsPath, nextArgIsWrite = false, false
			if !checkArgPath(f, write) {
				return false
			}
			continue
		}
		if strings.HasPrefix(f, "-") {
			// Check --flag=value where flag changes directory or value looks like a path / protected path.
			if key, val, ok := strings.Cut(f, "="); ok {
				switch key {
				case "-C", "--prefix", "--cwd", "--manifest-path", "--directory":
					return false
				case "-f", "--file", "-o", "--output":
					if val == "" || !checkArgPath(val, isWriteCmd || key == "-o" || key == "--output") {
						return false
					}
					continue
				}
				if val != "" && (looksLikePath(val) || protectedPath(val)) {
					if !checkArgPath(val, isWriteCmd) {
						return false
					}
				}
				continue
			}
			// Reject directory-changing flags (both separate and sticky short -C<dir>).
			if f == "-C" || (strings.HasPrefix(f, "-C") && len(f) > 2) ||
				f == "--prefix" || f == "--cwd" || f == "--manifest-path" || f == "--directory" {
				return false
			}
			// Validate sticky short path flags (-f<path>, -o<path>).
			if strings.HasPrefix(f, "-f") && len(f) > 2 {
				if !checkArgPath(f[2:], isWriteCmd) {
					return false
				}
				continue
			}
			if strings.HasPrefix(f, "-o") && len(f) > 2 {
				if !checkArgPath(f[2:], true) {
					return false
				}
				continue
			}
			if f == "-f" || f == "--file" {
				nextArgIsPath = true
				continue
			}
			if f == "-o" || f == "--output" {
				nextArgIsPath = true
				nextArgIsWrite = true
				continue
			}
			continue
		}
		if filePosStart >= 0 && posIdx >= filePosStart {
			if !checkArgPath(f, isWriteCmd) {
				return false
			}
		} else if looksLikePath(f) || protectedPath(f) {
			if !checkArgPath(f, isWriteCmd) {
				return false
			}
		}
		posIdx++
	}
	return true
}

func looksLikePath(s string) bool {
	if s == "" || s == "." || s == ".." {
		return s == "." || s == ".."
	}
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") ||
		strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") ||
		strings.Contains(s, "/")
}

func (t *turnSink) finalize(ctx context.Context, fallbackText, stopReason string, usage llm.Usage) (agentloop.ExternalTurnResult, error) {
	if ctx.Err() != nil {
		t.closeOpenTools(true)
		return agentloop.ExternalTurnResult{}, ctx.Err()
	}
	t.finishStream(true)
	t.closeOpenTools(false)

	t.mu.Lock()
	parts := append([]llm.Part(nil), t.parts...)
	steps := max(1, t.steps)
	t.mu.Unlock()

	hasText := false
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			hasText = true
			break
		}
	}
	if !hasText {
		if strings.TrimSpace(fallbackText) == "" {
			fallbackText = "本轮未返回文字答复。"
		}
		parts = append(parts, llm.Part{Type: "text", Text: fallbackText})
	}
	if stopReason == "" {
		stopReason = "end_turn"
	}
	resp := llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Parts: parts},
		Usage:      usage,
		StopReason: stopReason,
	}
	out, err := agentloop.Response.Run(t.disp, ctx, resp, func(_ context.Context, r llm.Response) (llm.Response, error) { return r, nil })
	if err != nil {
		return agentloop.ExternalTurnResult{Steps: steps}, errors.New("回复处理失败")
	}
	_, _ = t.ss.Append(session.TypeStepStart, t.a.ID(), agentloop.StepStart{Step: 1, Model: t.modelRef})
	if _, err := t.ss.Append(session.TypeAssistantMessage, t.a.ID(), session.AssistantMessage{
		Message: out.Message,
		Model:   t.modelRef,
		Usage:   out.Usage,
		Stop:    out.StopReason,
	}); err != nil {
		return agentloop.ExternalTurnResult{Steps: steps}, err
	}
	_, _ = t.ss.Append(session.TypeStepEnd, t.a.ID(), map[string]int{"step": 1})
	return agentloop.ExternalTurnResult{
		Answer:     out.Message.Text(),
		StopReason: out.StopReason,
		Steps:      steps,
	}, nil
}
