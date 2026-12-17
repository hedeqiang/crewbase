package localagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
)

// claudePeer drives an installed official `claude` binary over its bidirectional
// `--input-format stream-json --output-format stream-json --permission-prompt-tool stdio`
// control protocol.
type claudePeer struct {
	info   AgentInfo
	cwd    string
	mode   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *ringBuffer
	exited chan struct{}

	wmu              sync.Mutex
	mu               sync.Mutex
	curCtx           context.Context
	curSink          *turnSink
	curDone          chan claudeTurnOutcome
	streamedText     bool
	streamedThinking bool
	usage            llm.Usage
	lastAt           time.Time
}

type claudeTurnOutcome struct {
	resultText string
	isError    bool
}

func startClaudePeer(_ context.Context, info AgentInfo, cwd, mode, systemPrompt string, extraArgs []string, extraEnv map[string]string) (*claudePeer, error) {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--no-session-persistence",
		"--permission-prompt-tool", "stdio",
	}
	if mode == agent.ModeReadOnly {
		args = append(args, "--permission-mode", "plan", "--tools", "Read,Glob,Grep")
	} else {
		args = append(args, "--permission-mode", "default")
	}
	if strings.TrimSpace(systemPrompt) != "" {
		args = append(args, "--append-system-prompt", strings.TrimSpace(systemPrompt))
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
	p := &claudePeer{
		info:   info,
		cwd:    cwd,
		mode:   mode,
		cmd:    cmd,
		stdin:  stdin,
		stderr: newRingBuffer(16 << 10),
		exited: make(chan struct{}),
		lastAt: time.Now(),
	}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %s 失败：%w", info.Name, err)
	}
	afterStart(cmd)

	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	go func() {
		defer close(p.exited)
		p.readLoop(stdout)
		_ = stdin.Close()
		terminateTree(cmd)
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			killTree(cmd)
			<-waited
		}
		killTree(cmd)
	}()

	return p, nil
}

func (p *claudePeer) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *claudePeer) close() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	terminateTree(p.cmd)
	select {
	case <-p.exited:
	case <-time.After(3 * time.Second):
		killTree(p.cmd)
	}
}

func (p *claudePeer) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if !p.alive() {
		return io.ErrClosedPipe
	}
	_, err = p.stdin.Write(b)
	return err
}

func (p *claudePeer) runTurn(ctx context.Context, sink *turnSink, promptText string) (agentloop.ExternalTurnResult, error) {
	doneCh := make(chan claudeTurnOutcome, 1)
	p.mu.Lock()
	p.curCtx = ctx
	p.curSink = sink
	p.curDone = doneCh
	p.streamedText = false
	p.streamedThinking = false
	p.usage = llm.Usage{}
	p.lastAt = time.Now()
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.curCtx = nil
		p.curSink = nil
		p.curDone = nil
		p.lastAt = time.Now()
		p.mu.Unlock()
	}()

	userEnvelope := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": promptText,
		},
	}
	if err := p.writeJSON(userEnvelope); err != nil {
		sink.closeOpenTools(false)
		return agentloop.ExternalTurnResult{}, formatProcessError(p.info, err, p.stderr.String())
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = p.writeJSON(map[string]any{
			"type":       "control_request",
			"request_id": fmt.Sprintf("interrupt-%d", time.Now().UnixNano()),
			"request":    map[string]any{"subtype": "interrupt"},
		})
	})
	defer stopCancel()

	select {
	case out := <-doneCh:
		if out.isError {
			sink.closeOpenTools(false)
			return agentloop.ExternalTurnResult{}, formatProcessError(p.info, errors.New(out.resultText), p.stderr.String())
		}
		p.mu.Lock()
		usage := p.usage
		p.mu.Unlock()
		return sink.finalize(ctx, out.resultText, "end_turn", usage)
	case <-ctx.Done():
		sink.closeOpenTools(true)
		p.close()
		return agentloop.ExternalTurnResult{StopReason: "cancelled"}, ctx.Err()
	case <-p.exited:
		sink.closeOpenTools(false)
		return agentloop.ExternalTurnResult{}, formatProcessError(p.info, errors.New("进程已退出"), p.stderr.String())
	}
}

func mapClaudeTool(rawName string, input json.RawMessage) (toolName, category, summary string, paths []string) {
	var inMap map[string]any
	_ = json.Unmarshal(input, &inMap)
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := inMap[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	fp := strField("file_path", "path", "notebook_path")
	if fp != "" {
		paths = append(paths, fp)
	}
	cmd := strField("command")

	switch strings.ToLower(rawName) {
	case "read", "ls", "notebookread":
		return "read_file", "read", "read " + filepath.Base(fp), paths
	case "glob":
		return "glob_files", "read", "glob " + strField("pattern"), paths
	case "grep":
		return "grep_search", "read", "grep " + strField("pattern"), paths
	case "write", "notebookedit":
		return "write_file", "write", "write " + filepath.Base(fp), paths
	case "edit", "multiedit":
		return "edit_file", "write", "edit " + filepath.Base(fp), paths
	case "bash":
		cat := classifyShellCommand(cmd)
		sum := "run " + cmd
		if cmd == "" {
			sum = "run bash command"
		}
		return "bash", cat, sum, nil
	case "websearch":
		return "web_search", "read", "search " + strField("query"), nil
	case "webfetch":
		return "web_fetch", "read", "fetch " + strField("url"), nil
	default:
		name := strings.ToLower(rawName)
		if name == "" {
			name = "tool"
		}
		return name, "exec", name, paths
	}
}

func (p *claudePeer) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 32<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		p.handleLine(append([]byte(nil), line...))
	}
}

func (p *claudePeer) handleLine(line []byte) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}

	p.mu.Lock()
	turnCtx := p.curCtx
	sink := p.curSink
	doneCh := p.curDone
	p.mu.Unlock()

	switch head.Type {
	case "stream_event":
		if sink == nil || turnCtx == nil {
			return
		}
		var ev struct {
			Event struct {
				Type  string `json:"type"`
				Delta struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"delta"`
			} `json:"event"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Event.Type != "content_block_delta" {
			return
		}
		switch ev.Event.Delta.Type {
		case "thinking_delta":
			if ev.Event.Delta.Thinking != "" {
				p.mu.Lock()
				p.streamedThinking = true
				p.mu.Unlock()
				sink.emitThinking(turnCtx, ev.Event.Delta.Thinking)
			}
		case "text_delta":
			if ev.Event.Delta.Text != "" {
				p.mu.Lock()
				p.streamedText = true
				p.mu.Unlock()
				sink.emitText(turnCtx, ev.Event.Delta.Text)
			}
		}

	case "assistant":
		if sink == nil || turnCtx == nil {
			return
		}
		var msg struct {
			Message struct {
				Content []struct {
					Type     string          `json:"type"`
					Text     string          `json:"text"`
					Thinking string          `json:"thinking"`
					ID       string          `json:"id"`
					Name     string          `json:"name"`
					Input    json.RawMessage `json:"input"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		p.mu.Lock()
		gotText := p.streamedText
		gotThinking := p.streamedThinking
		p.mu.Unlock()
		for _, blk := range msg.Message.Content {
			switch blk.Type {
			case "thinking":
				if !gotThinking && blk.Thinking != "" {
					sink.emitThinking(turnCtx, blk.Thinking)
				}
			case "text":
				if !gotText && blk.Text != "" {
					sink.emitText(turnCtx, blk.Text)
				}
			case "tool_use":
				mappedName, _, _, _ := mapClaudeTool(blk.Name, blk.Input)
				sink.ensureToolCall(blk.ID, mappedName, blk.Input)
			}
		}

	case "user":
		if sink == nil {
			return
		}
		var msg struct {
			Message struct {
				Content []struct {
					Type      string          `json:"type"`
					ToolUseID string          `json:"tool_use_id"`
					IsError   bool            `json:"is_error"`
					Content   json.RawMessage `json:"content"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		for _, blk := range msg.Message.Content {
			if blk.Type == "tool_result" && blk.ToolUseID != "" {
				txt := extractClaudeResultText(blk.Content)
				sink.finishTool(blk.ToolUseID, "", txt, blk.IsError, false)
			}
		}

	case "control_request":
		var cr struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype   string          `json:"subtype"`
				ToolName  string          `json:"tool_name"`
				ToolUseID string          `json:"tool_use_id"`
				Input     json.RawMessage `json:"input"`
			} `json:"request"`
		}
		if json.Unmarshal(line, &cr) != nil || cr.RequestID == "" {
			return
		}
		go p.handleControlRequest(turnCtx, sink, cr.RequestID, cr.Request.Subtype, cr.Request.ToolName, cr.Request.ToolUseID, cr.Request.Input)

	case "result":
		var res struct {
			Subtype string `json:"subtype"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
			Usage   struct {
				InputTokens              int `json:"input_tokens"`
				OutputTokens             int `json:"output_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &res) != nil {
			return
		}
		p.mu.Lock()
		p.usage = llm.Usage{
			InputTokens:  res.Usage.InputTokens,
			OutputTokens: res.Usage.OutputTokens,
			CacheRead:    res.Usage.CacheReadInputTokens,
			CacheWrite:   res.Usage.CacheCreationInputTokens,
		}
		p.mu.Unlock()
		if doneCh != nil {
			select {
			case doneCh <- claudeTurnOutcome{resultText: res.Result, isError: res.IsError || strings.HasPrefix(res.Subtype, "error")}:
			default:
			}
		}
	}
}

func extractClaudeResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &arr) == nil {
		var parts []string
		for _, it := range arr {
			if it.Text != "" {
				parts = append(parts, it.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}

func (p *claudePeer) handleControlRequest(turnCtx context.Context, sink *turnSink, reqID, subtype, rawToolName, toolUseID string, input json.RawMessage) {
	if subtype != "can_use_tool" && subtype != "can_user_tool" {
		_ = p.writeJSON(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "error",
				"request_id": reqID,
				"error":      "unsupported control request subtype",
			},
		})
		return
	}
	if sink == nil || turnCtx == nil {
		_ = p.writeJSON(claudeDenyEnvelope(reqID, "no active turn"))
		return
	}
	callID := toolUseID
	if callID == "" {
		callID = "claude-" + reqID
	}
	mappedName, cat, summary, paths := mapClaudeTool(rawToolName, input)
	allow, _ := sink.askPermission(turnCtx, callID, mappedName, cat, summary, "", paths, input)
	if !allow || turnCtx.Err() != nil {
		_ = p.writeJSON(claudeDenyEnvelope(reqID, "操作未获批准"))
		return
	}
	var updated any = map[string]any{}
	if len(input) > 0 && json.Valid(input) && string(input) != "null" {
		updated = input
	}
	_ = p.writeJSON(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": reqID,
			"response": map[string]any{
				"behavior":     "allow",
				"updatedInput": updated,
			},
		},
	})
}

func claudeDenyEnvelope(reqID, msg string) map[string]any {
	return map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": reqID,
			"response": map[string]any{
				"behavior": "deny",
				"message":  msg,
			},
		},
	}
}
