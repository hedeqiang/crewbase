package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type codexPeer struct {
	info     AgentInfo
	cwd      string
	mode     string
	cmd      *exec.Cmd
	conn     *jsonrpc.Conn
	stderr   *ringBuffer
	exited   chan struct{}
	threadID string

	mu           sync.Mutex
	curCtx       context.Context
	curSink      *turnSink
	curTurnID    string
	curDone      chan codexTurnOutcome
	streamedText bool
	usage        llm.Usage
	lastAt       time.Time
}

type codexTurnOutcome struct {
	status string
	errMsg string
}

func codexPolicyForMode(mode string) (sandbox, approval string) {
	switch mode {
	case agent.ModeReadOnly:
		return "read-only", "never"
	case agent.ModeAsk:
		return "read-only", "on-request"
	case agent.ModeHost:
		return "danger-full-access", "on-request"
	default:
		return "workspace-write", "on-request"
	}
}

func startCodexPeer(ctx context.Context, info AgentInfo, cwd, mode, baseInstructions string, extraArgs []string, extraEnv map[string]string) (*codexPeer, error) {
	args := []string{"app-server"}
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
	p := &codexPeer{
		info:   info,
		cwd:    cwd,
		mode:   mode,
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
	if err := p.conn.Call(initCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "crewbase", "title": "Crewbase", "version": kernel.Version},
	}, &initRes); err != nil {
		p.close()
		return nil, formatProcessError(info, err, p.stderr.String())
	}
	_ = p.conn.Notify("initialized", map[string]any{})

	sb, ap := codexPolicyForMode(mode)
	threadParams := map[string]any{
		"cwd":               cwd,
		"sandbox":           sb,
		"approvalPolicy":    ap,
		"approvalsReviewer": "user",
		"ephemeral":         true,
	}
	if strings.TrimSpace(baseInstructions) != "" {
		threadParams["developerInstructions"] = strings.TrimSpace(baseInstructions)
	}
	var thrRes struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := p.conn.Call(initCtx, "thread/start", threadParams, &thrRes); err != nil {
		p.close()
		return nil, formatProcessError(info, err, p.stderr.String())
	}
	if thrRes.Thread.ID == "" {
		p.close()
		return nil, fmt.Errorf("%s 未返回有效的 threadId", info.Name)
	}
	p.threadID = thrRes.Thread.ID
	return p, nil
}

func (p *codexPeer) alive() bool {
	select {
	case <-p.conn.Done():
		return false
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *codexPeer) close() {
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

func (p *codexPeer) runTurn(ctx context.Context, sink *turnSink, promptText string) (agentloop.ExternalTurnResult, error) {
	doneCh := make(chan codexTurnOutcome, 1)
	p.mu.Lock()
	p.curCtx = ctx
	p.curSink = sink
	p.curTurnID = ""
	p.curDone = doneCh
	p.streamedText = false
	p.usage = llm.Usage{}
	p.lastAt = time.Now()
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.curCtx = nil
		p.curSink = nil
		p.curTurnID = ""
		p.curDone = nil
		p.lastAt = time.Now()
		p.mu.Unlock()
	}()

	var startRes struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := p.conn.Call(ctx, "turn/start", map[string]any{
		"threadId": p.threadID,
		"input": []map[string]any{
			{"type": "text", "text": promptText},
		},
	}, &startRes); err != nil {
		sink.closeOpenTools(ctx.Err() != nil)
		if ctx.Err() != nil {
			return agentloop.ExternalTurnResult{StopReason: "cancelled"}, ctx.Err()
		}
		return agentloop.ExternalTurnResult{}, formatProcessError(p.info, err, p.stderr.String())
	}

	p.mu.Lock()
	p.curTurnID = startRes.Turn.ID
	p.mu.Unlock()

	stopCancel := context.AfterFunc(ctx, func() {
		ictx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		params := map[string]any{"threadId": p.threadID}
		if startRes.Turn.ID != "" {
			params["turnId"] = startRes.Turn.ID
		}
		_ = p.conn.Call(ictx, "turn/interrupt", params, nil)
	})
	defer stopCancel()

	select {
	case out := <-doneCh:
		if out.status != "completed" && out.status != "interrupted" && out.status != "cancelled" {
			sink.closeOpenTools(false)
			return agentloop.ExternalTurnResult{}, formatProcessError(p.info, errors.New(out.errMsg), p.stderr.String())
		}
		if out.status == "interrupted" || out.status == "cancelled" || ctx.Err() != nil {
			sink.closeOpenTools(true)
			if ctx.Err() != nil {
				return agentloop.ExternalTurnResult{StopReason: "cancelled"}, ctx.Err()
			}
			return agentloop.ExternalTurnResult{StopReason: "cancelled"}, context.Canceled
		}
		return sink.finalize(ctx, "", "end_turn", p.getUsage())
	case <-ctx.Done():
		sink.closeOpenTools(true)
		return agentloop.ExternalTurnResult{StopReason: "cancelled"}, ctx.Err()
	case <-p.conn.Done():
		sink.closeOpenTools(false)
		return agentloop.ExternalTurnResult{}, formatProcessError(p.info, p.conn.Err(), p.stderr.String())
	}
}

func (p *codexPeer) getUsage() llm.Usage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.usage
}

func stringifyCodexCommand(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		return strings.Join(arr, " ")
	}
	return string(raw)
}

func (p *codexPeer) onNotification(method string, params json.RawMessage) {
	p.mu.Lock()
	turnCtx := p.curCtx
	sink := p.curSink
	doneCh := p.curDone
	activeID := p.curTurnID
	p.mu.Unlock()
	if sink == nil || turnCtx == nil || turnCtx.Err() != nil {
		return
	}

	if !p.matchesTurn(params, activeID) {
		return
	}
	switch method {
	case "item/agentMessage/delta":
		var d struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(params, &d) == nil && d.Delta != "" {
			p.mu.Lock()
			p.streamedText = true
			p.mu.Unlock()
			sink.emitText(turnCtx, d.Delta)
		}

	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		var d struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(params, &d) == nil && d.Delta != "" {
			sink.emitThinking(turnCtx, d.Delta)
		}

	case "item/started":
		var payload struct {
			Item struct {
				ID        string          `json:"id"`
				Type      string          `json:"type"`
				Command   json.RawMessage `json:"command,omitempty"`
				Tool      string          `json:"tool,omitempty"`
				Query     string          `json:"query,omitempty"`
				Arguments json.RawMessage `json:"arguments,omitempty"`
				Changes   []struct {
					Path string `json:"path"`
				} `json:"changes,omitempty"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &payload) != nil || payload.Item.ID == "" {
			return
		}
		it := payload.Item
		switch it.Type {
		case "commandExecution":
			cmdStr := stringifyCodexCommand(it.Command)
			sink.ensureToolCall(it.ID, "bash", map[string]string{"command": cmdStr})
		case "fileChange":
			var paths []string
			for _, ch := range it.Changes {
				if ch.Path != "" {
					paths = append(paths, ch.Path)
				}
			}
			args := map[string]any{}
			if len(paths) == 1 {
				args["path"] = paths[0]
			} else if len(paths) > 1 {
				args["paths"] = paths
			}
			sink.ensureToolCall(it.ID, "edit_file", args)
		case "mcpToolCall":
			name := it.Tool
			if name == "" {
				name = "mcp_tool"
			}
			sink.ensureToolCall(it.ID, name, it.Arguments)
		case "webSearch":
			sink.ensureToolCall(it.ID, "web_search", map[string]string{"query": it.Query})
		}

	case "item/completed":
		var payload struct {
			Item struct {
				ID               string          `json:"id"`
				Type             string          `json:"type"`
				Text             string          `json:"text,omitempty"`
				Status           string          `json:"status,omitempty"`
				Command          json.RawMessage `json:"command,omitempty"`
				AggregatedOutput string          `json:"aggregatedOutput,omitempty"`
				ExitCode         *int            `json:"exitCode,omitempty"`
				Tool             string          `json:"tool,omitempty"`
				Changes          []struct {
					Path string `json:"path"`
				} `json:"changes,omitempty"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &payload) != nil {
			return
		}
		it := payload.Item
		switch it.Type {
		case "agentMessage":
			p.mu.Lock()
			already := p.streamedText
			if !already && it.Text != "" {
				p.streamedText = true
			}
			p.mu.Unlock()
			if !already && it.Text != "" {
				sink.emitText(turnCtx, it.Text)
			}
		case "commandExecution":
			out := strings.TrimSpace(it.AggregatedOutput)
			isErr := it.Status == "failed" || it.Status == "declined" || (it.ExitCode != nil && *it.ExitCode != 0)
			if out == "" {
				out = stringifyCodexCommand(it.Command)
			}
			sink.finishTool(it.ID, "bash", out, isErr, it.Status == "declined")
		case "fileChange":
			var paths []string
			for _, ch := range it.Changes {
				if ch.Path != "" {
					paths = append(paths, ch.Path)
				}
			}
			summary := strings.Join(paths, ", ")
			if summary == "" {
				summary = "文件变更已完成"
			}
			sink.finishTool(it.ID, "edit_file", summary, it.Status == "failed" || it.Status == "declined", it.Status == "declined")
		case "mcpToolCall":
			name := it.Tool
			if name == "" {
				name = "mcp_tool"
			}
			sink.finishTool(it.ID, name, it.Status, it.Status == "failed", false)
		case "webSearch":
			sink.finishTool(it.ID, "web_search", "已完成搜索", it.Status == "failed", false)
		}

	case "thread/tokenUsage/updated":
		var u struct {
			TokenUsage struct {
				Last struct {
					InputTokens       int `json:"inputTokens"`
					OutputTokens      int `json:"outputTokens"`
					CachedInputTokens int `json:"cachedInputTokens"`
				} `json:"last"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(params, &u) == nil {
			p.mu.Lock()
			p.usage = llm.Usage{
				InputTokens:  u.TokenUsage.Last.InputTokens,
				OutputTokens: u.TokenUsage.Last.OutputTokens,
				CacheRead:    u.TokenUsage.Last.CachedInputTokens,
			}
			p.mu.Unlock()
		}

	case "turn/completed":
		var tc struct {
			Turn struct {
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error,omitempty"`
			} `json:"turn"`
		}
		out := codexTurnOutcome{status: "failed"}
		if json.Unmarshal(params, &tc) == nil {
			if tc.Turn.Status != "" {
				out.status = tc.Turn.Status
			}
			if tc.Turn.Error != nil {
				out.errMsg = tc.Turn.Error.Message
			}
		}
		if doneCh != nil {
			select {
			case doneCh <- out:
			default:
			}
		}
	}
}

// App-server can report activity from child threads and late events
// from earlier turns. Neither may drive the current approval or completion.
func (p *codexPeer) matchesTurn(params json.RawMessage, active string) bool {
	var envelope struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Turn     struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(params, &envelope) != nil {
		return false
	}
	if envelope.ThreadID != "" && envelope.ThreadID != p.threadID {
		return false
	}
	return active == "" || (envelope.TurnID == "" || envelope.TurnID == active) && (envelope.Turn.ID == "" || envelope.Turn.ID == active)
}

func (p *codexPeer) onRequest(reqCtx context.Context, method string, params json.RawMessage) (any, error) {
	p.mu.Lock()
	turnCtx := p.curCtx
	sink := p.curSink
	activeID := p.curTurnID
	p.mu.Unlock()
	if method == "item/permissions/requestApproval" {
		// A command approval does not authorize broader filesystem/network grants.
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}, nil
	}
	if sink == nil || !p.matchesTurn(params, activeID) {
		return codexDecisionPayload(method, false, false, false), nil
	}
	if turnCtx == nil {
		turnCtx = reqCtx
	}

	switch method {
	case "item/commandExecution/requestApproval", "execCommandApproval":
		var req struct {
			ItemID     string          `json:"itemId"`
			ApprovalID string          `json:"approvalId"`
			CallID     string          `json:"callId"`
			Command    json.RawMessage `json:"command"`
			Reason     string          `json:"reason,omitempty"`
		}
		_ = json.Unmarshal(params, &req)
		callID := req.ItemID
		if callID == "" {
			callID = req.ApprovalID
		}
		if callID == "" {
			callID = req.CallID
		}
		if callID == "" {
			callID = "codex-cmd-" + fmt.Sprint(time.Now().UnixNano())
		}
		cmdStr := stringifyCodexCommand(req.Command)
		cat := classifyShellCommand(cmdStr)
		summary := "run " + cmdStr
		if strings.TrimSpace(cmdStr) == "" {
			summary = "run shell command"
		}
		allow, remember := sink.askPermission(turnCtx, callID, "bash", cat, summary, req.Reason, nil, map[string]string{"command": cmdStr})
		return codexDecisionPayload(method, turnCtx.Err() != nil, allow, remember), nil

	case "item/fileChange/requestApproval", "applyPatchApproval":
		var req struct {
			ItemID      string         `json:"itemId"`
			ApprovalID  string         `json:"approvalId"`
			CallID      string         `json:"callId"`
			Reason      string         `json:"reason,omitempty"`
			GrantRoot   string         `json:"grantRoot,omitempty"`
			FileChanges map[string]any `json:"fileChanges,omitempty"`
		}
		_ = json.Unmarshal(params, &req)
		callID := req.ItemID
		if callID == "" {
			callID = req.ApprovalID
		}
		if callID == "" {
			callID = req.CallID
		}
		if callID == "" {
			callID = "codex-patch-" + fmt.Sprint(time.Now().UnixNano())
		}
		var paths []string
		for k := range req.FileChanges {
			paths = append(paths, k)
		}
		if req.GrantRoot != "" {
			paths = append(paths, req.GrantRoot)
		}
		summary := "write files"
		if len(paths) == 1 {
			summary = "write " + filepath.Base(paths[0])
		}
		allow, remember := sink.askPermission(turnCtx, callID, "edit_file", "write", summary, req.Reason, paths, params)
		return codexDecisionPayload(method, turnCtx.Err() != nil, allow, remember), nil

	}
	return map[string]any{"decision": "decline"}, nil
}

func codexDecisionPayload(method string, cancelled, allow, remember bool) map[string]any {
	legacy := method == "execCommandApproval" || method == "applyPatchApproval"
	if cancelled {
		if legacy {
			return map[string]any{"decision": "abort"}
		}
		return map[string]any{"decision": "cancel"}
	}
	if allow {
		if remember {
			if legacy {
				return map[string]any{"decision": "approved_for_session"}
			}
			return map[string]any{"decision": "acceptForSession"}
		}
		if legacy {
			return map[string]any{"decision": "approved"}
		}
		return map[string]any{"decision": "accept"}
	}
	if legacy {
		return map[string]any{"decision": "denied"}
	}
	return map[string]any{"decision": "decline"}
}
