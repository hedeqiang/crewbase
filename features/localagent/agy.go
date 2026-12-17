package localagent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/bridge/jsonrpc"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
)

const acpProtocolVersion = 1

type agyPeer struct {
	info      AgentInfo
	cwd       string
	cmd       *exec.Cmd
	conn      *jsonrpc.Conn
	stderr    *ringBuffer
	exited    chan struct{}
	sessionID string

	mu      sync.Mutex
	curCtx  context.Context
	curSink *turnSink
	curUsed int
	lastAt  time.Time
}

type acpInitParams struct {
	ProtocolVersion    int            `json:"protocolVersion"`
	ClientCapabilities map[string]any `json:"clientCapabilities"`
	ClientInfo         map[string]any `json:"clientInfo"`
}

type acpNewSessionParams struct {
	Cwd        string `json:"cwd"`
	MCPServers []any  `json:"mcpServers"`
}

type acpNewSessionResult struct {
	SessionID string `json:"sessionId"`
}

type acpContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type acpPromptParams struct {
	SessionID string            `json:"sessionId"`
	Prompt    []acpContentBlock `json:"prompt"`
}

type acpPromptResult struct {
	StopReason string `json:"stopReason"`
}

type acpSessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type acpSessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content,omitempty"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Title         string          `json:"title,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Status        string          `json:"status,omitempty"`
	Entries       []struct {
		Content string `json:"content"`
		Status  string `json:"status,omitempty"`
	} `json:"entries,omitempty"`
	Locations []struct {
		Path string `json:"path"`
		Line int    `json:"line,omitempty"`
	} `json:"locations,omitempty"`
	RawInput json.RawMessage `json:"rawInput,omitempty"`
	Used     int             `json:"used,omitempty"`
}

type acpPermOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

type acpPermParams struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title,omitempty"`
		Kind       string `json:"kind,omitempty"`
		Locations  []struct {
			Path string `json:"path"`
		} `json:"locations,omitempty"`
		RawInput json.RawMessage `json:"rawInput,omitempty"`
	} `json:"toolCall"`
	Options []acpPermOption `json:"options"`
}

type acpReadParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      int    `json:"line,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type acpWriteParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

func startAgyPeer(ctx context.Context, info AgentInfo, cwd, mode string, extraArgs []string, extraEnv map[string]string) (*agyPeer, error) {
	args := []string{"acp"}
	if mode != agent.ModeHost {
		args = append(args, "--sandbox")
	}
	if len(extraArgs) > 0 {
		args = append([]string(nil), extraArgs...)
	}
	cmd := exec.Command(info.Path, args...)
	cmd.Dir = cwd
	cmd.Env = cleanEnv(extraEnv)
	setProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &agyPeer{
		info:   info,
		cwd:    cwd,
		cmd:    cmd,
		stderr: newRingBuffer(16 << 10),
		exited: make(chan struct{}),
		lastAt: time.Now(),
	}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %s 失败：%w", info.Name, err)
	}
	afterStart(cmd)

	p.conn = jsonrpc.NewConn(stdout, stdin, jsonrpc.Options{
		OnRequest:      p.onRequest,
		OnNotification: p.onNotification,
	})
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	go func() {
		defer close(p.exited)
		_ = p.conn.Serve(context.Background())
		terminateTree(cmd)
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			killTree(cmd)
			<-waited
		}
		killTree(cmd)
	}()

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var initRes map[string]any
	if err := p.conn.Call(initCtx, "initialize", acpInitParams{
		ProtocolVersion: acpProtocolVersion,
		ClientCapabilities: map[string]any{
			"fs":       map[string]bool{"readTextFile": true, "writeTextFile": true},
			"terminal": false,
		},
		ClientInfo: map[string]any{"name": "crewbase", "title": "Crewbase", "version": kernel.Version},
	}, &initRes); err != nil {
		p.close()
		return nil, formatProcessError(info, err, p.stderr.String())
	}

	var sessRes acpNewSessionResult
	if err := p.conn.Call(initCtx, "session/new", acpNewSessionParams{
		Cwd:        cwd,
		MCPServers: []any{},
	}, &sessRes); err != nil {
		p.close()
		return nil, formatProcessError(info, err, p.stderr.String())
	}
	if sessRes.SessionID == "" {
		p.close()
		return nil, fmt.Errorf("%s 未返回有效的 ACP sessionId", info.Name)
	}
	p.sessionID = sessRes.SessionID
	// Pin a mode instead of inheriting auto/accept-edits from another UI.
	acpMode := "default"
	if mode == agent.ModeReadOnly {
		acpMode = "plan"
	}
	if err := p.conn.Call(initCtx, "session/set_mode", map[string]string{"sessionId": p.sessionID, "modeId": acpMode}, nil); err != nil {
		p.close()
		return nil, formatProcessError(info, err, p.stderr.String())
	}
	return p, nil
}

func (p *agyPeer) alive() bool {
	select {
	case <-p.conn.Done():
		return false
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *agyPeer) close() {
	if p.conn != nil {
		_ = p.conn.Close()
	}
	terminateTree(p.cmd)
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		killTree(p.cmd)
	}
}

func (p *agyPeer) activeTurn() (context.Context, *turnSink) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.curCtx, p.curSink
}

func (p *agyPeer) runTurn(ctx context.Context, sink *turnSink, promptText string) (agentloop.ExternalTurnResult, error) {
	p.mu.Lock()
	p.curCtx = ctx
	p.curSink = sink
	p.curUsed = 0
	p.lastAt = time.Now()
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.curCtx = nil
		p.curSink = nil
		p.lastAt = time.Now()
		p.mu.Unlock()
	}()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = p.conn.Notify("session/cancel", map[string]string{"sessionId": p.sessionID})
	})
	defer stopCancel()

	var res acpPromptResult
	err := p.conn.Call(ctx, "session/prompt", acpPromptParams{
		SessionID: p.sessionID,
		Prompt:    []acpContentBlock{{Type: "text", Text: promptText}},
	}, &res)
	if err != nil {
		sink.closeOpenTools(ctx.Err() != nil)
		if ctx.Err() != nil {
			return agentloop.ExternalTurnResult{StopReason: "cancelled"}, ctx.Err()
		}
		return agentloop.ExternalTurnResult{}, formatProcessError(p.info, err, p.stderr.String())
	}

	p.mu.Lock()
	used := p.curUsed
	p.mu.Unlock()
	stop := res.StopReason
	if stop != "end_turn" {
		sink.closeOpenTools(true)
		if stop == "cancelled" {
			return agentloop.ExternalTurnResult{StopReason: "cancelled"}, context.Canceled
		}
		return agentloop.ExternalTurnResult{}, fmt.Errorf("Antigravity 未完成本轮任务")
	}
	return sink.finalize(ctx, "", stop, llm.Usage{InputTokens: used})
}

func acpBlockText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		URI      string          `json:"uri"`
		Content  json.RawMessage `json:"content"`
		Resource *struct {
			Text string `json:"text"`
		} `json:"resource"`
	}
	if json.Unmarshal(raw, &single) == nil && single.Type != "" {
		switch single.Type {
		case "text":
			return single.Text
		case "content":
			return acpBlockText(single.Content)
		case "resource":
			if single.Resource != nil {
				return single.Resource.Text
			}
		case "resource_link":
			return single.URI
		}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var parts []string
		for _, item := range list {
			if t := strings.TrimSpace(acpBlockText(item)); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func mapACPTool(kind, title string) (toolName, category string) {
	tl := strings.ToLower(title)
	switch kind {
	case "read":
		return "read_file", "read"
	case "search":
		return "grep_search", "read"
	case "edit":
		return "edit_file", "write"
	case "delete":
		return "delete_file", "delete"
	case "move":
		return "edit_file", "delete"
	case "execute":
		cat := classifyShellCommand(tl)
		return "bash", cat
	}
	// Titles are untrusted display text, not a permission classification.
	return "unknown", "unknown"
}

func classifyShellCommand(cmd string) string {
	c := strings.ToLower(strings.TrimSpace(cmd))
	switch {
	case strings.Contains(c, "git push") || strings.Contains(c, "gh pr merge") || strings.Contains(c, "gh pr create"):
		return "push"
	case strings.HasPrefix(c, "rm ") || strings.Contains(c, " rm ") || strings.Contains(c, "git clean"):
		return "delete"
	default:
		return "exec"
	}
}

func (p *agyPeer) onNotification(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	turnCtx, sink := p.activeTurn()
	if sink == nil || turnCtx == nil {
		return
	}
	var notif acpSessionNotification
	if json.Unmarshal(params, &notif) != nil || notif.SessionID != p.sessionID || turnCtx.Err() != nil {
		return
	}
	var u acpSessionUpdate
	if json.Unmarshal(notif.Update, &u) != nil {
		return
	}
	switch u.SessionUpdate {
	case "agent_thought_chunk":
		sink.emitThinking(turnCtx, acpBlockText(u.Content))
	case "agent_message_chunk":
		sink.emitText(turnCtx, acpBlockText(u.Content))
	case "plan":
		if len(u.Entries) > 0 {
			var b strings.Builder
			b.WriteString("执行计划：\n")
			for _, e := range u.Entries {
				fmt.Fprintf(&b, "- [%s] %s\n", e.Status, e.Content)
			}
			sink.emitThinking(turnCtx, b.String())
		}
	case "tool_call":
		toolName, _ := mapACPTool(u.Kind, u.Title)
		args := map[string]any{}
		if u.Title != "" {
			args["summary"] = u.Title
		}
		if len(u.Locations) > 0 {
			args["path"] = u.Locations[0].Path
		}
		if len(u.RawInput) > 0 && string(u.RawInput) != "null" && string(u.RawInput) != "{}" {
			var rawMap map[string]any
			if json.Unmarshal(u.RawInput, &rawMap) == nil && len(rawMap) > 0 {
				args = rawMap
			}
		}
		sink.ensureToolCall(u.ToolCallID, toolName, args)
	case "tool_call_update":
		if u.Status == "completed" || u.Status == "failed" {
			toolName, _ := mapACPTool(u.Kind, u.Title)
			txt := acpBlockText(u.Content)
			if txt == "" {
				if u.Title != "" {
					txt = u.Title
				} else if u.Status == "completed" {
					txt = "已完成"
				} else {
					txt = "执行失败"
				}
			}
			sink.finishTool(u.ToolCallID, toolName, txt, u.Status == "failed", false)
		}
	case "usage_update":
		if u.Used > 0 {
			p.mu.Lock()
			p.curUsed = u.Used
			p.mu.Unlock()
		}
	}
}

func pickACPOption(opts []acpPermOption, wantKinds ...string) string {
	for _, want := range wantKinds {
		for _, o := range opts {
			if o.Kind == want {
				return o.OptionID
			}
		}
	}

	return ""
}

func (p *agyPeer) onRequest(reqCtx context.Context, method string, params json.RawMessage) (any, error) {
	turnCtx, sink := p.activeTurn()
	if sink == nil {
		return nil, jsonrpc.NewError(jsonrpc.CodeInternalError, "no active turn", nil)
	}
	if turnCtx == nil {
		turnCtx = reqCtx
	}
	var scope struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(params, &scope) != nil || scope.SessionID != p.sessionID || turnCtx.Err() != nil {
		return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, "inactive session", nil)
	}
	switch method {
	case "session/request_permission":
		var pm acpPermParams
		if err := json.Unmarshal(params, &pm); err != nil {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, err.Error(), nil)
		}
		toolName, cat := mapACPTool(pm.ToolCall.Kind, pm.ToolCall.Title)
		var paths []string
		for _, loc := range pm.ToolCall.Locations {
			if loc.Path != "" {
				paths = append(paths, loc.Path)
			}
		}
		summary := pm.ToolCall.Title
		if summary == "" && len(paths) > 0 {
			summary = fmt.Sprintf("%s %s", toolName, filepath.Base(paths[0]))
		}
		var args any = pm.ToolCall.RawInput
		if len(pm.ToolCall.RawInput) == 0 || string(pm.ToolCall.RawInput) == "null" {
			m := map[string]any{}
			if summary != "" {
				m["summary"] = summary
			}
			if len(paths) > 0 {
				m["path"] = paths[0]
			}
			args = m
		}
		callID := pm.ToolCall.ToolCallID
		if callID == "" {
			callID = "acp-" + fmt.Sprint(time.Now().UnixNano())
		}
		allow, remember := sink.askPermission(turnCtx, callID, toolName, cat, summary, "", paths, args)
		if turnCtx.Err() != nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		var optID string
		if allow {
			if remember {
				optID = pickACPOption(pm.Options, "allow_always", "allow_once")
			} else {
				optID = pickACPOption(pm.Options, "allow_once")
			}
		} else {
			optID = pickACPOption(pm.Options, "reject_once")
		}
		if optID == "" {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return map[string]any{
			"outcome": map[string]any{
				"outcome":  "selected",
				"optionId": optID,
			},
		}, nil

	case "fs/read_text_file":
		var rp acpReadParams
		if err := json.Unmarshal(params, &rp); err != nil {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, err.Error(), nil)
		}
		dir, rel, ok := sink.allowedPath(rp.Path, false)
		if !ok {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, "path outside workspace", nil)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		st, err := root.Stat(rel)
		const maxRead = 4 << 20
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxRead {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, "invalid or oversized file", nil)
		}
		file, err := root.Open(rel)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxRead+1))
		if len(data) > maxRead {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, "oversized file", nil)
		}
		if err != nil {
			return nil, jsonrpc.NewError(jsonrpc.CodeInternalError, err.Error(), nil)
		}
		content := string(data)
		if rp.Line > 1 || rp.Limit > 0 {
			lines := strings.Split(content, "\n")
			start := max(1, rp.Line) - 1
			if start >= len(lines) {
				content = ""
			} else {
				end := len(lines)
				if rp.Limit > 0 && rp.Limit < end-start {
					end = start + rp.Limit
				}
				content = strings.Join(lines[start:end], "\n")
			}
		}
		return map[string]string{"content": content}, nil

	case "fs/write_text_file":
		var wp acpWriteParams
		if err := json.Unmarshal(params, &wp); err != nil {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, err.Error(), nil)
		}
		dir, rel, ok := sink.allowedPath(wp.Path, true)
		abs := filepath.Join(dir, rel)
		if !ok {
			return nil, jsonrpc.NewError(jsonrpc.CodeInvalidParams, "write path denied by workspace guard", nil)
		}
		callID := "acp-fs-write-" + fmt.Sprint(time.Now().UnixNano())
		allow, _ := sink.askPermission(turnCtx, callID, "write_file", "write", "write "+filepath.Base(abs), "", []string{abs}, map[string]string{"path": wp.Path})
		if !allow {
			return nil, jsonrpc.NewError(jsonrpc.CodeInternalError, "write rejected by user or run mode", nil)
		}
		if err := sink.writeFile(turnCtx, dir, rel, wp.Content); err != nil {
			sink.finishTool(callID, "write_file", "写入失败", true, false)
			return nil, jsonrpc.NewError(jsonrpc.CodeInternalError, "write failed", nil)
		}
		sink.finishTool(callID, "write_file", wp.Path, false, false)
		return map[string]any{}, nil
	}
	return nil, jsonrpc.ErrMethodNotFound
}

func (t *turnSink) writeFile(ctx context.Context, dir, rel, content string) error {
	// Recheck after approval and use a rooted handle even if a directory
	// changes between validation and the filesystem operation.
	if _, _, ok := t.allowedPath(filepath.Join(dir, rel), true); !ok || ctx.Err() != nil || t.a.Mode() == agent.ModeReadOnly {
		return os.ErrPermission
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
		return err
	}
	mode := os.FileMode(0644)
	if st, err := root.Lstat(rel); err == nil {
		if !st.Mode().IsRegular() {
			return os.ErrPermission
		}
		mode = st.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	// Rename a fresh inode so a pre-existing hard link cannot redirect writes.
	tmp := filepath.Join(filepath.Dir(rel), fmt.Sprintf(".crewbase-%d.tmp", time.Now().UnixNano()))
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, werr := io.WriteString(f, content)
	if err = f.Close(); err != nil {
		return err
	}
	if werr != nil {
		return werr
	}
	if ctx.Err() != nil || t.a.Mode() == agent.ModeReadOnly {
		return os.ErrPermission
	}
	return root.Rename(tmp, rel)
}
