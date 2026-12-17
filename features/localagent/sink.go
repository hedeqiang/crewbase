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

	mu    sync.Mutex
	parts []llm.Part
	// Keep an incomplete ASCII word off the live stream. Email addresses,
	// URLs and tokens commonly span multiple CLI deltas.
	pending     string
	pendingType string
	toolNames   map[string]string
	toolDone    map[string]bool
	steps       int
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
	if t.pendingType == typ {
		text = t.pending + text
	}
	t.pendingType = typ
	cut := len(text)
	for cut > 0 && text[cut-1] > ' ' && text[cut-1] < 127 {
		cut--
	}
	t.pending = text[cut:]
	t.mu.Unlock()
	// The complete answer (including any pending suffix) is projected by
	// finalize after redacting the fully assembled parts.
	if cut == 0 {
		return
	}
	ch := llm.Chunk{Type: typ, Text: scrubSensitive(text[:cut])}
	out, err := llm.StreamChunk.Run(t.disp, ctx, ch, func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if err != nil {
		return
	}
	if out.Text != "" {
		agentloop.Stream.Emit(t.disp, agentloop.StreamEvent{Agent: t.a.ID(), Session: t.ss.ID(), Chunk: out})
	}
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

	var raw json.RawMessage
	switch v := args.(type) {
	case nil:
		raw = json.RawMessage("{}")
	case json.RawMessage:
		if len(v) > 0 {
			raw = json.RawMessage(scrubSensitive(string(v)))
		} else {
			raw = json.RawMessage("{}")
		}
	case string:
		b, _ := json.Marshal(map[string]string{"summary": scrubSensitive(v)})
		raw = b
	default:
		b, err := json.Marshal(v)
		if err != nil {
			raw = json.RawMessage("{}")
		} else {
			raw = json.RawMessage(scrubSensitive(string(b)))
		}
	}
	if !json.Valid(raw) {
		raw = json.RawMessage("{}")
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

	scrubbed := scrubSensitive(content)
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
		name, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(name) {
			continue
		}
		if actual, err := filepath.EvalSymlinks(dir); err != nil || actual != dir {
			return "", "", false
		}
		cur := dir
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
		return dir, name, true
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
	for _, p := range targetPaths {
		if protectedPath(p) {
			name := t.ensureToolCall(callID, toolName, args)
			t.finishTool(callID, name, "禁止访问受保护的配置或凭据路径", true, true)
			return false, false
		}
	}
	name := t.ensureToolCall(callID, toolName, args)

	// Run-mode presets (docs/06-security-model.md §2):
	// - read is allowed in all modes when within workspace;
	// - workspace writes (non-delete) inside allowed roots are auto-allowed in sandbox/host;
	// - host mode auto-allows local exec/write/delete, still asks for push/publish and blocks pay.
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
		Summary:         scrubSensitive(summary),
		Preview:         scrubSensitive(preview),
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

func (t *turnSink) finalize(ctx context.Context, fallbackText, stopReason string, usage llm.Usage) (agentloop.ExternalTurnResult, error) {
	if ctx.Err() != nil {
		t.closeOpenTools(true)
		return agentloop.ExternalTurnResult{}, ctx.Err()
	}
	t.closeOpenTools(false)

	t.mu.Lock()
	parts := make([]llm.Part, len(t.parts))
	for i, p := range t.parts {
		p.Text = scrubSensitive(p.Text)
		parts[i] = p
	}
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
		fb := strings.TrimSpace(scrubSensitive(fallbackText))
		if fb == "" {
			fb = "本轮未返回文字答复。"
		}
		parts = append(parts, llm.Part{Type: "text", Text: fb})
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
		return agentloop.ExternalTurnResult{Steps: steps}, errors.New("响应脱敏校验失败")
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
