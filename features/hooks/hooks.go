// Package hooks provides declarative user-configured lifecycle hooks:
//   - PreToolUse:  runs before a tool executes; exit code 2 blocks the call and returns feedback to the model.
//   - PostToolUse: runs after a tool completes; exit code 0 is silent (ideal for formatters), exit code 2 appends feedback to the tool result.
//   - Stop:        runs asynchronously when an agent turn finishes.
//
// Hooks are persisted strictly in user-controlled storage (<dir>/hooks.json)
// and are never auto-loaded from untrusted project repositories.
package hooks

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
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/ids"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	ServiceKey = "hooks"
	FileName   = "hooks.json"

	EventPreToolUse  = "PreToolUse"
	EventPostToolUse = "PostToolUse"
	EventStop        = "Stop"

	defaultTimeoutSec = 15
	maxTimeoutSec     = 120
	maxOutputBytes    = 32 * 1024
	maxLastOutput     = 1000
	blockExitCode     = 2
)

// stopShutdownGrace bounds how long an already-running Stop hook may finish
// after the plugin context is cancelled before its process is terminated.
var stopShutdownGrace = 2 * time.Second

// Changed is emitted whenever hooks are created, updated, deleted, or executed.
var Changed = kernel.NewEmit[struct{}]("hooks/changed")

// ErrNotFound reports a missing hook ID.
var ErrNotFound = errors.New("hook not found")

// ValidationError reports invalid hook configuration input.
type ValidationError struct {
	Msg string
}

func (e *ValidationError) Error() string { return e.Msg }

// Hook is one declarative lifecycle hook configured by the user.
type Hook struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Event       string    `json:"event"`             // PreToolUse | PostToolUse | Stop
	Matcher     string    `json:"matcher,omitempty"` // regex or comma-separated tool names; empty/* = all tools
	Agent       string    `json:"agent,omitempty"`   // optional agent id scope; empty = all agents
	Command     string    `json:"command"`           // shell command run in agent workspace
	TimeoutSec  int       `json:"timeoutSec"`        // default 15, max 120
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	LastRun     *RunInfo  `json:"lastRun,omitempty"`
}

// HookInput is accepted by Save when creating or updating a hook.
type HookInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Event       *string `json:"event"`
	Matcher     *string `json:"matcher"`
	Agent       *string `json:"agent"`
	Command     *string `json:"command"`
	TimeoutSec  *int    `json:"timeoutSec"`
	Enabled     *bool   `json:"enabled"`
}

// RunInfo summarizes the latest execution of a hook.
type RunInfo struct {
	At         time.Time `json:"at"`
	ExitCode   int       `json:"exitCode"`
	Blocked    bool      `json:"blocked,omitempty"`
	DurationMs int64     `json:"durationMs"`
	Output     string    `json:"output,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// RunResult is the detailed output returned by Test.
type RunResult struct {
	ExitCode   int    `json:"exitCode"`
	Blocked    bool   `json:"blocked,omitempty"`
	DurationMs int64  `json:"durationMs"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Error      string `json:"error,omitempty"`
}

// TestInput configures a dry/manual test execution from Settings.
type TestInput struct {
	Agent    string `json:"agent,omitempty"`
	Tool     string `json:"tool,omitempty"`
	FilePath string `json:"filePath,omitempty"`
}

type hookPayload struct {
	Event         string          `json:"event"`
	HookID        string          `json:"hookId"`
	HookName      string          `json:"hookName"`
	Agent         string          `json:"agent,omitempty"`
	Session       string          `json:"session,omitempty"`
	Workspace     string          `json:"workspace,omitempty"`
	Tool          string          `json:"tool,omitempty"`
	Category      string          `json:"category,omitempty"`
	FilePath      string          `json:"filePath,omitempty"`
	Args          json.RawMessage `json:"args,omitempty"`
	IsError       bool            `json:"isError,omitempty"`
	ResultPreview string          `json:"resultPreview,omitempty"`
	Status        string          `json:"status,omitempty"`
	Steps         int             `json:"steps,omitempty"`
	TextPreview   string          `json:"textPreview,omitempty"`
}

type persisted struct {
	Version int    `json:"version"`
	Hooks   []Hook `json:"hooks"`
}

// Service manages declarative lifecycle hooks and executes them on tool/turn events.
type Service struct {
	c      *kernel.Context
	path   string
	agents func() *agent.Registry
	now    func() time.Time

	mu       sync.RWMutex
	hooks    []Hook
	compiled map[string]*compiledMatcher
}

type compiledMatcher struct {
	raw   string
	exact map[string]struct{} // used for comma-separated plain tool names
	re    *regexp.Regexp
}

// NewService constructs a Service storing hooks in path ("" = memory only).
func NewService(c *kernel.Context, path string, agents func() *agent.Registry) (*Service, error) {
	s := &Service{
		c:        c,
		path:     path,
		agents:   agents,
		now:      time.Now,
		compiled: map[string]*compiledMatcher{},
	}
	if path != "" {
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Service) load() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hooks: read %s: %w", s.path, err)
	}
	var st persisted
	if err := json.Unmarshal(b, &st); err != nil {
		return fmt.Errorf("hooks: parse %s: %w", s.path, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = st.Hooks
	for _, h := range s.hooks {
		if cm, err := compileMatcher(h.Matcher); err == nil && cm != nil {
			s.compiled[h.ID] = cm
		}
	}
	return nil
}

func (s *Service) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	st := persisted{Version: 1, Hooks: s.hooks}
	if st.Hooks == nil {
		st.Hooks = []Hook{}
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.path, b, 0o600)
}

func (s *Service) emitChanged() {
	if s.c != nil {
		Changed.Emit(s.c, struct{}{})
	}
}

// List returns a copy of all hooks.
func (s *Service) List() []Hook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Hook, len(s.hooks))
	for i, h := range s.hooks {
		if h.LastRun != nil {
			lr := *h.LastRun
			h.LastRun = &lr
		}
		out[i] = h
	}
	return out
}

// Get returns a hook by ID.
func (s *Service) Get(id string) (Hook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.hooks {
		if h.ID == id {
			if h.LastRun != nil {
				lr := *h.LastRun
				h.LastRun = &lr
			}
			return h, true
		}
	}
	return Hook{}, false
}

// Save creates (id == "") or updates a hook.
func (s *Service) Save(id string, in HookInput) (Hook, error) {
	s.mu.Lock()
	now := s.now().UTC()
	var h Hook
	idx := -1
	if id != "" {
		for i := range s.hooks {
			if s.hooks[i].ID == id {
				idx = i
				h = s.hooks[i]
				break
			}
		}
		if idx < 0 {
			s.mu.Unlock()
			return Hook{}, ErrNotFound
		}
	} else {
		h = Hook{
			ID:         ids.New("hk_", 6),
			Event:      EventPostToolUse,
			TimeoutSec: defaultTimeoutSec,
			Enabled:    true,
			CreatedAt:  now,
		}
	}

	if in.Name != nil {
		h.Name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		h.Description = strings.TrimSpace(*in.Description)
	}
	if in.Event != nil {
		h.Event = strings.TrimSpace(*in.Event)
	}
	if in.Matcher != nil {
		h.Matcher = strings.TrimSpace(*in.Matcher)
	}
	if in.Agent != nil {
		h.Agent = strings.TrimSpace(*in.Agent)
	}
	if in.Command != nil {
		h.Command = strings.TrimSpace(*in.Command)
	}
	if in.TimeoutSec != nil {
		h.TimeoutSec = *in.TimeoutSec
	}
	if in.Enabled != nil {
		h.Enabled = *in.Enabled
	}

	if h.Name == "" {
		s.mu.Unlock()
		return Hook{}, &ValidationError{Msg: "hook name is required"}
	}
	if !isValidEvent(h.Event) {
		s.mu.Unlock()
		return Hook{}, &ValidationError{Msg: fmt.Sprintf("invalid hook event %q (want PreToolUse, PostToolUse, or Stop)", h.Event)}
	}
	if h.Command == "" {
		s.mu.Unlock()
		return Hook{}, &ValidationError{Msg: "hook command is required"}
	}
	if h.TimeoutSec <= 0 {
		h.TimeoutSec = defaultTimeoutSec
	}
	if h.TimeoutSec > maxTimeoutSec {
		h.TimeoutSec = maxTimeoutSec
	}
	if h.Event == EventStop {
		h.Matcher = ""
	}
	cm, err := compileMatcher(h.Matcher)
	if err != nil {
		s.mu.Unlock()
		return Hook{}, &ValidationError{Msg: fmt.Sprintf("invalid matcher regex: %v", err)}
	}
	h.UpdatedAt = now

	var prevHook Hook
	prevCM, hadCM := s.compiled[h.ID]
	if idx >= 0 {
		prevHook = s.hooks[idx]
		s.hooks[idx] = h
	} else {
		s.hooks = append(s.hooks, h)
	}
	if cm != nil {
		s.compiled[h.ID] = cm
	} else {
		delete(s.compiled, h.ID)
	}
	if err := s.saveLocked(); err != nil {
		if idx >= 0 {
			s.hooks[idx] = prevHook
		} else {
			s.hooks = s.hooks[:len(s.hooks)-1]
		}
		if hadCM {
			s.compiled[h.ID] = prevCM
		} else {
			delete(s.compiled, h.ID)
		}
		s.mu.Unlock()
		return Hook{}, err
	}
	s.mu.Unlock()
	s.emitChanged()
	return h, nil
}

// Delete removes a hook by ID.
func (s *Service) Delete(id string) error {
	s.mu.Lock()
	idx := -1
	for i := range s.hooks {
		if s.hooks[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return ErrNotFound
	}
	prevHooks := append([]Hook(nil), s.hooks...)
	prevCM, hadCM := s.compiled[id]
	s.hooks = append(s.hooks[:idx], s.hooks[idx+1:]...)
	delete(s.compiled, id)
	if err := s.saveLocked(); err != nil {
		s.hooks = prevHooks
		if hadCM {
			s.compiled[id] = prevCM
		}
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	s.emitChanged()
	return nil
}

// Test executes a single hook on demand with a synthetic payload.
func (s *Service) Test(ctx context.Context, id string, in TestInput) (RunResult, error) {
	h, ok := s.Get(id)
	if !ok {
		return RunResult{}, ErrNotFound
	}
	workdir := ""
	agentID := strings.TrimSpace(in.Agent)
	if agentID == "" {
		agentID = h.Agent
	}
	if s.agents != nil {
		if reg := s.agents(); reg != nil {
			if agentID != "" {
				if a, ok := reg.Get(agentID); ok {
					workdir = a.Workspace()
				}
			} else if all := reg.List(); len(all) > 0 {
				agentID = all[0].ID()
				workdir = all[0].Workspace()
			}
		}
	}
	if workdir == "" {
		workdir = os.TempDir()
	}
	toolName := strings.TrimSpace(in.Tool)
	if toolName == "" && h.Event != EventStop {
		toolName = "edit_file"
	}
	fp := strings.TrimSpace(in.FilePath)
	if fp == "" && h.Event != EventStop {
		fp = filepath.Join(workdir, "example.go")
	}
	argsRaw, _ := json.Marshal(map[string]any{"path": fp})
	p := hookPayload{
		Event:     h.Event,
		HookID:    h.ID,
		HookName:  h.Name,
		Agent:     agentID,
		Session:   "test-session",
		Workspace: workdir,
		Tool:      toolName,
		Category:  tools.CategoryWrite,
		FilePath:  fp,
		Args:      argsRaw,
		Status:    "completed",
		Steps:     1,
	}
	res := s.execHook(ctx, h, p, workdir, 0)
	s.recordRun(h.ID, toolName, res)
	return res, nil
}

// matching returns enabled hooks matching event, agentID and toolName.
func (s *Service) matching(event, agentID, toolName string) []Hook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Hook
	for _, h := range s.hooks {
		if !h.Enabled || h.Event != event || strings.TrimSpace(h.Command) == "" {
			continue
		}
		if h.Agent != "" && h.Agent != agentID {
			continue
		}
		if event != EventStop {
			if cm := s.compiled[h.ID]; cm != nil && !cm.match(toolName) {
				continue
			}
		}
		out = append(out, h)
	}
	return out
}

func (s *Service) recordRun(id, toolName string, res RunResult) {
	combined := strings.TrimSpace(res.Stderr)
	if combined == "" {
		combined = strings.TrimSpace(res.Stdout)
	}
	info := &RunInfo{
		At:         s.now().UTC(),
		ExitCode:   res.ExitCode,
		Blocked:    res.Blocked,
		DurationMs: res.DurationMs,
		Output:     trimRunes(combined, maxLastOutput),
		Tool:       toolName,
		Error:      trimRunes(res.Error, 300),
	}
	s.mu.Lock()
	changed := false
	for i := range s.hooks {
		if s.hooks[i].ID == id {
			s.hooks[i].LastRun = info
			changed = true
			break
		}
	}
	if changed {
		_ = s.saveLocked()
	}
	s.mu.Unlock()
	if changed {
		s.emitChanged()
	}
}

func (s *Service) runPreToolUse(ctx context.Context, d *tools.Decision) *tools.Decision {
	if d == nil || d.Call == nil || d.Verdict == tools.Deny {
		return d
	}
	list := s.matching(EventPreToolUse, d.Call.Agent, d.Call.Name)
	if len(list) == 0 {
		return d
	}
	fp := extractFilePath(d.Call.Args, d.Call.Workspace)
	sessID := ""
	if d.Call.Session != nil {
		sessID = d.Call.Session.ID()
	}
	for _, h := range list {
		p := hookPayload{
			Event:     EventPreToolUse,
			HookID:    h.ID,
			HookName:  h.Name,
			Agent:     d.Call.Agent,
			Session:   sessID,
			Workspace: d.Call.Workspace,
			Tool:      d.Call.Name,
			Category:  d.Category,
			FilePath:  fp,
			Args:      d.Call.Args,
		}
		res := s.execHook(ctx, h, p, d.Call.Workspace, 0)
		s.recordRun(h.ID, d.Call.Name, res)
		if res.ExitCode == blockExitCode {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = strings.TrimSpace(res.Stdout)
			}
			if msg == "" {
				msg = fmt.Sprintf("blocked by hook %q", h.Name)
			}
			return d.DenyWith(fmt.Sprintf("hook %q: %s", h.Name, trimRunes(msg, 600)))
		}
	}
	return d
}

func (s *Service) runPostToolUse(ctx context.Context, e tools.Execution, r tools.Result) tools.Result {
	if e.Denied || e.Parked {
		return r
	}
	list := s.matching(EventPostToolUse, e.Call.Agent, e.Call.Name)
	if len(list) == 0 {
		return r
	}
	fp := extractFilePath(e.Call.Args, e.Call.Workspace)
	sessID := ""
	if e.Call.Session != nil {
		sessID = e.Call.Session.ID()
	}
	var notes []string
	for _, h := range list {
		p := hookPayload{
			Event:         EventPostToolUse,
			HookID:        h.ID,
			HookName:      h.Name,
			Agent:         e.Call.Agent,
			Session:       sessID,
			Workspace:     e.Call.Workspace,
			Tool:          e.Call.Name,
			Category:      e.Category,
			FilePath:      fp,
			Args:          e.Call.Args,
			IsError:       r.IsError,
			ResultPreview: trimRunes(r.Content, 1000),
		}
		res := s.execHook(ctx, h, p, e.Call.Workspace, 15*time.Second)
		s.recordRun(h.ID, e.Call.Name, res)
		if res.ExitCode == blockExitCode {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = strings.TrimSpace(res.Stdout)
			}
			if msg != "" {
				notes = append(notes, fmt.Sprintf("[hook: %s]\n%s", h.Name, trimRunes(msg, 1200)))
			}
		}
	}
	if len(notes) > 0 {
		if r.Content != "" {
			r.Content += "\n\n"
		}
		r.Content += strings.Join(notes, "\n\n")
	}
	return r
}

func (s *Service) runStop(ev agentloop.TurnEndEvent) {
	list := s.matching(EventStop, ev.Agent, "")
	if len(list) == 0 {
		return
	}
	workdir := ""
	if s.agents != nil {
		if reg := s.agents(); reg != nil {
			if a, ok := reg.Get(ev.Agent); ok {
				workdir = a.Workspace()
			}
		}
	}
	run := func(lifeCtx context.Context) {
		if lifeCtx.Err() != nil {
			return
		}
		hookCtx, cancelHook := context.WithCancel(context.WithoutCancel(lifeCtx))
		defer cancelHook()
		stopWatch := context.AfterFunc(lifeCtx, func() {
			t := time.AfterFunc(stopShutdownGrace, cancelHook)
			context.AfterFunc(hookCtx, func() { t.Stop() })
		})
		defer stopWatch()

		for _, h := range list {
			if lifeCtx.Err() != nil {
				return
			}
			p := hookPayload{
				Event:       EventStop,
				HookID:      h.ID,
				HookName:    h.Name,
				Agent:       ev.Agent,
				Session:     ev.Session,
				Workspace:   workdir,
				Status:      ev.Status,
				Steps:       ev.Steps,
				TextPreview: trimRunes(ev.Text, 1000),
			}
			res := s.execHook(hookCtx, h, p, workdir, 0)
			if lifeCtx.Err() != nil {
				return
			}
			s.recordRun(h.ID, "", res)
		}
	}
	if s.c != nil {
		s.c.Go(run)
		return
	}
	run(context.Background())
}

func (s *Service) execHook(ctx context.Context, h Hook, p hookPayload, workdir string, capTimeout time.Duration) RunResult {
	timeout := time.Duration(h.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeoutSec * time.Second
	}
	if capTimeout > 0 && timeout > capTimeout {
		timeout = capTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "cmd", "/C", h.Command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", h.Command)
	}
	cmd.WaitDelay = 500 * time.Millisecond
	if workdir != "" {
		if st, err := os.Stat(workdir); err == nil && st.IsDir() {
			cmd.Dir = workdir
		}
	}

	payloadBytes, _ := json.Marshal(p)
	cmd.Stdin = bytes.NewReader(payloadBytes)
	cmd.Env = append(os.Environ(),
		"CREWBASE_HOOK_EVENT="+p.Event,
		"CREWBASE_HOOK_ID="+h.ID,
		"CREWBASE_HOOK_NAME="+h.Name,
		"CREWBASE_AGENT="+p.Agent,
		"CREWBASE_SESSION="+p.Session,
		"CREWBASE_WORKSPACE="+p.Workspace,
		"CREWBASE_TOOL_NAME="+p.Tool,
		"CREWBASE_TOOL_CATEGORY="+p.Category,
		"CREWBASE_FILE_PATH="+p.FilePath,
	)

	var stdout, stderr cappedBuffer
	stdout.limit = maxOutputBytes
	stderr.limit = maxOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	durMs := time.Since(start).Milliseconds()

	res := RunResult{
		DurationMs: durMs,
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.ExitCode = -1
			res.Error = fmt.Sprintf("hook timed out after %ds", int(timeout.Seconds()))
		} else if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			if res.ExitCode == blockExitCode {
				res.Blocked = true
			}
		} else {
			res.ExitCode = -1
			res.Error = err.Error()
		}
	}
	return res
}

type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		b.buf.Write(p[:rem])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) String() string {
	s := b.buf.String()
	if b.truncated {
		s += "\n…(truncated)"
	}
	return s
}

func isValidEvent(ev string) bool {
	return ev == EventPreToolUse || ev == EventPostToolUse || ev == EventStop
}

func compileMatcher(raw string) (*compiledMatcher, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return nil, nil
	}
	// Comma-separated plain tool names like "edit_file, write_file"
	if strings.Contains(raw, ",") && !strings.ContainsAny(raw, `^$*+?[](){}|\`) {
		set := map[string]struct{}{}
		for _, part := range strings.Split(raw, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p != "" {
				set[p] = struct{}{}
			}
		}
		if len(set) == 0 {
			return nil, nil
		}
		return &compiledMatcher{raw: raw, exact: set}, nil
	}
	re, err := regexp.Compile(raw)
	if err != nil {
		return nil, err
	}
	return &compiledMatcher{raw: raw, re: re}, nil
}

func (m *compiledMatcher) match(toolName string) bool {
	if m == nil {
		return true
	}
	if m.exact != nil {
		_, ok := m.exact[strings.ToLower(toolName)]
		return ok
	}
	if m.re != nil {
		return m.re.MatchString(toolName)
	}
	return true
}

func extractFilePath(args json.RawMessage, workspace string) string {
	if len(args) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return ""
	}
	for _, key := range []string{"path", "file_path", "filePath", "file"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			v = strings.TrimSpace(v)
			if !filepath.IsAbs(v) && workspace != "" {
				return filepath.Join(workspace, v)
			}
			return v
		}
	}
	return ""
}

func trimRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// Plugin registers @crewbase/hooks, wiring PreToolUse, PostToolUse and Stop.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/hooks",
	Optional:    []string{agent.ServiceKey},
	Description: "Declarative lifecycle hooks (PreToolUse, PostToolUse, Stop).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir string `json:"dir"`
		}](c)
		if err != nil {
			return err
		}
		path := ""
		if strings.TrimSpace(cfg.Dir) != "" {
			path = filepath.Join(cfg.Dir, FileName)
		}
		agents := func() *agent.Registry {
			reg, _ := kernel.Lookup[*agent.Registry](c, agent.ServiceKey)
			return reg
		}
		svc, err := NewService(c, path, agents)
		if err != nil {
			return err
		}
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}

		tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
			d = svc.runPreToolUse(ctx, d)
			if d.Verdict == tools.Deny {
				return d, nil
			}
			return next(ctx, d)
		})

		tools.PostExecute.Use(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			r, err := next(ctx, e)
			if err != nil {
				return r, err
			}
			return svc.runPostToolUse(ctx, e, r), nil
		})

		agentloop.TurnEnded.Listen(c, func(ev agentloop.TurnEndEvent) {
			svc.runStop(ev)
		})

		return nil
	},
})
