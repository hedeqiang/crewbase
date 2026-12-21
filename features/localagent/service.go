package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

const defaultIdleTimeout = 10 * time.Minute

// Config configures @crewbase/local-agent.
type Config struct {
	Dir            string `json:"dir"`
	IdleTimeoutSec int    `json:"idleTimeoutSec,omitempty"`
}

type livePeer interface {
	alive() bool
	close()
	runTurn(ctx context.Context, sink *turnSink, promptText string) (agentloop.ExternalTurnResult, error)
}

type peerEntry struct {
	cancel       context.CancelFunc
	instructions string
	agentID      string
	sessID       string
	thread       int64
	localID      string
	binPath      string
	cwd          string
	mode         string
	peer         livePeer
	lastSeq      int64
	lastUsed     time.Time
	inUse        bool
}

// Service manages local CLI detection, configuration and live stdio peers.
type Service struct {
	c           *kernel.Context
	cfg         *configStore
	idleTimeout time.Duration

	mu    sync.Mutex
	peers map[string]*peerEntry

	// Hooks strictly for unit tests (nil in production).
	testExtraArgs map[string][]string
	testExtraEnv  map[string]string
}

// NewService constructs a Service storing settings in dir/local-agents.json.
func NewService(c *kernel.Context, dir string, idleTimeout time.Duration) *Service {
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}
	return &Service{
		c:           c,
		cfg:         newConfigStore(dir),
		idleTimeout: idleTimeout,
		peers:       map[string]*peerEntry{},
	}
}

// List returns all supported local CLI agents and their passive install status.
func (s *Service) List() []AgentInfo {
	return s.cfg.list()
}

// Get returns one local CLI agent's status.
func (s *Service) Get(id string) (AgentInfo, bool) {
	return s.cfg.get(id)
}

// Update changes customPath and/or enabled for a local CLI agent and restarts
// any idle/cached peer of that CLI so the change applies immediately.
func (s *Service) Update(id string, customPath *string, enabled *bool) (AgentInfo, error) {
	info, err := s.cfg.update(id, customPath, enabled)
	if err != nil {
		return AgentInfo{}, err
	}
	s.closeByLocalID(id)
	return info, nil
}

func (s *Service) closeByLocalID(id string) {
	s.retire(func(e *peerEntry) bool { return e.localID == id })
}

func (s *Service) closeByAgent(id string) {
	s.retire(func(e *peerEntry) bool { return e.agentID == id })
}

func (s *Service) CloseAll() {
	s.retire(func(*peerEntry) bool { return true })
}

func (s *Service) reapIdle() {
	now := time.Now()
	s.retire(func(e *peerEntry) bool {
		return !e.inUse && (e.peer == nil || !e.peer.alive() || now.Sub(e.lastUsed) > s.idleTimeout)
	})
}

// All entry fields are protected by s.mu. Never wait for a process or an
// approval under the lock. A late handshake cannot republish a retired peer.
func (s *Service) retire(match func(*peerEntry) bool) {
	s.mu.Lock()
	var victims []*peerEntry
	for k, e := range s.peers {
		if match(e) {
			delete(s.peers, k)
			victims = append(victims, e)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range victims {
		if e.cancel != nil {
			e.cancel()
		}
		if e.peer != nil {
			wg.Go(e.peer.close)
		}
	}
	wg.Wait()
}

func (s *Service) authorizeTurn(a *agent.Agent, in agent.Input) error {
	for _, blockedPrefix := range []string{"routine:", "heartbeat:", "webhook:"} {
		if strings.HasPrefix(in.Tag, blockedPrefix) {
			return errors.New("本机 Agent 仅限宿主机本人交互使用，不支持定时巡检或 Webhook 自动触发")
		}
	}
	if strings.HasPrefix(in.Tag, "im:") && in.Personal == "" {
		return errors.New("本机 Agent 仅限宿主机本人在桌面或本人私聊中使用，不支持群聊调用")
	}
	if a.Spec().Owner != "" {
		return errors.New("本机 Agent 仅限宿主机本人使用")
	}
	// Personal is a memory audience, not an ownership assertion. Message
	// text and internally generated tags never establish authority.
	if in.InternalDelegation && strings.HasPrefix(in.Tag, "subagent:") && !in.Resumed {
		return nil
	}
	if !in.OwnerConfirmed || (in.Tag != "" && !strings.HasPrefix(in.Tag, "subagent:")) || in.Resumed {
		return errors.New("未获宿主机本人授权，已拒绝调用本机 Agent")
	}
	return nil
}

// RunTurn implements agentloop.ExternalRunner.
func (s *Service) RunTurn(ctx context.Context, disp kernel.Dispatcher, a *agent.Agent, ss *session.Session, in agent.Input, localID string) (agentloop.ExternalTurnResult, error) {
	if err := s.authorizeTurn(a, in); err != nil {
		return agentloop.ExternalTurnResult{}, err
	}
	if localID == agent.LocalClaudeCode && (in.Tag != "" || ss.Meta().Kind != "agent") {
		return agentloop.ExternalTurnResult{}, errors.New("Claude Code 仅支持本人在单独会话中直接使用")
	}
	info, ok := s.cfg.get(localID)
	if !ok {
		return agentloop.ExternalTurnResult{}, fmt.Errorf("未知的本机 Agent %q", localID)
	}
	if !info.Enabled {
		return agentloop.ExternalTurnResult{}, fmt.Errorf("本机 %s 已停用，请在「设置 › 本机 Agent」中开启", info.Name)
	}
	if !info.Installed || info.Path == "" {
		return agentloop.ExternalTurnResult{}, fmt.Errorf("未检测到本机 %s（%s），请先安装或在「设置 › 本机 Agent」配置可执行文件路径", info.Name, info.Binary)
	}

	spec := a.Spec()
	if origin := a.OriginProjectDir(); origin != "" && spec.WorktreeMode != agent.WorktreeShared {
		if s.c == nil {
			return agentloop.ExternalTurnResult{}, errors.New("工作树服务不可用")
		}
		binder, ok := kernel.Lookup[agent.WorktreeBinder](s.c, agent.WorktreeBinderKey)
		if !ok {
			return agentloop.ExternalTurnResult{}, errors.New("工作树服务不可用")
		}
		mode := spec.WorktreeMode
		if spec.LocalAgent == "" && mode == "" {
			mode = agent.WorktreeIsolated
		}
		if err := binder.BindAgent(ctx, a, origin, mode); err != nil {
			return agentloop.ExternalTurnResult{}, fmt.Errorf("无法隔离工作目录：%w", err)
		}
	}
	ws := a.Workspace()
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return agentloop.ExternalTurnResult{}, err
	}
	effMode := agent.Stricter(a.Mode(), in.Mode)
	var instructions string
	if !a.IsChat() {
		instructions = strings.TrimSpace(a.Instructions())
	}
	raw := ss.Events()
	events := session.Visible(raw, a.ID())
	turnStartSeq := latestTurnStartSeq(events, a.ID())
	key := a.ID() + "\x00" + ss.ID()
	s.mu.Lock()
	// Recheck after potentially slow worktree creation, before reserving
	// the slot. Update removes the slot even during process initialization.
	current, ok := s.cfg.get(localID)
	if !ok || !current.Enabled || current.Path != info.Path || ctx.Err() != nil {
		s.mu.Unlock()
		return agentloop.ExternalTurnResult{}, errors.New("本机 Agent 配置已变更或任务已取消")
	}
	entry := s.peers[key]
	if entry != nil && entry.inUse {
		s.mu.Unlock()
		return agentloop.ExternalTurnResult{}, errors.New("本机会话已在运行")
	}
	var stale livePeer
	if entry != nil && (entry.peer == nil || !entry.peer.alive() ||
		entry.localID != localID || entry.binPath != info.Path || entry.cwd != ws ||
		entry.thread != in.Thread || entry.mode != effMode || entry.instructions != instructions ||
		hasRewindSince(raw, a.ID(), entry.lastSeq)) {
		stale = entry.peer
		entry = nil
	}
	fresh := entry == nil
	if fresh {
		entry = &peerEntry{agentID: a.ID(), sessID: ss.ID(), thread: in.Thread, localID: localID, binPath: info.Path, cwd: ws, mode: effMode, instructions: instructions}
		s.peers[key] = entry
	}
	ctx, cancel := context.WithCancel(ctx)
	entry.inUse, entry.cancel = true, cancel
	peer, last := entry.peer, entry.lastSeq
	s.mu.Unlock()
	keep := false
	defer func() {
		cancel()
		s.mu.Lock()
		owned := s.peers[key] == entry
		if owned {
			if keep {
				entry.inUse, entry.cancel, entry.lastUsed = false, nil, time.Now()
				entry.lastSeq = ss.LastSeq()
			} else {
				delete(s.peers, key)
			}
		}
		s.mu.Unlock()
		if owned && !keep && peer != nil {
			peer.close()
		}
	}()
	if stale != nil {
		stale.close()
	}
	if fresh {
		var err error
		peer, err = s.startPeer(ctx, info, ws, effMode, instructions)
		if err != nil {
			peer = nil
			return agentloop.ExternalTurnResult{}, err
		}
		s.mu.Lock()
		if s.peers[key] != entry {
			s.mu.Unlock()
			peer.close()
			return agentloop.ExternalTurnResult{}, context.Canceled
		}
		entry.peer = peer
		s.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return agentloop.ExternalTurnResult{}, err
	}
	promptText := buildTurnPrompt(a, events, turnStartSeq, last, fresh, in, localID)
	sink := newTurnSink(s.c, disp, a, ss, in, localID)
	changed := observeDeliverables(ws, in)
	res, err := peer.runTurn(ctx, sink, promptText)
	res.ChangedFiles = nil
	if err == nil && a.Workspace() == ws {
		res.ChangedFiles = changed()
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	// Even a live CLI can continue emitting a cancelled turn. Never reuse
	// that transport for a different input.
	keep = err == nil && res.StopReason == "end_turn"
	return res, err
}

func (s *Service) startPeer(ctx context.Context, info AgentInfo, cwd, mode, instructions string) (livePeer, error) {
	var extraArgs []string
	if s.testExtraArgs != nil {
		extraArgs = s.testExtraArgs[info.ID]
	}
	switch info.ID {
	case agent.LocalAntigravity:
		return startAgyPeer(ctx, info, cwd, mode, extraArgs, s.testExtraEnv)
	case agent.LocalCodex:
		return startCodexPeer(ctx, info, cwd, mode, instructions, extraArgs, s.testExtraEnv)
	case agent.LocalClaudeCode:
		return startClaudePeer(ctx, info, cwd, mode, instructions, extraArgs, s.testExtraEnv)
	default:
		return nil, fmt.Errorf("unsupported local agent %q", info.ID)
	}
}

func latestTurnStartSeq(events []session.Event, agentID string) int64 {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == session.TypeTurnStart && events[i].Agent == agentID {
			return events[i].Seq
		}
	}
	return 0
}

func hasRewindSince(rawEvents []session.Event, agentID string, sinceSeq int64) bool {
	for i := len(rawEvents) - 1; i >= 0; i-- {
		e := rawEvents[i]
		if e.Seq <= sinceSeq {
			break
		}
		if e.Type == session.TypeRewind && (e.Agent == agentID || e.Agent == "") {
			return true
		}
	}
	return false
}

// buildTurnPrompt constructs the prompt handed to the local CLI process using
// only Crewbase's own session log (never reading external CLI state files).
func buildTurnPrompt(a *agent.Agent, visible []session.Event, turnStartSeq, lastSeenSeq int64, isFresh bool, in agent.Input, localID string) string {
	var sections []string

	// Antigravity ACP has no separate system-prompt field on session/new, so
	// role instructions are prepended on the first turn of a fresh session.
	if isFresh && !a.IsChat() && localID == agent.LocalAntigravity {
		if instr := strings.TrimSpace(a.Instructions()); instr != "" {
			sections = append(sections, "[Agent Role & Instructions]\n"+instr)
		}
	}

	if isFresh {
		// On cold start only replay completed turns of the same runtime.
		// Do not forward another provider's conversation or unrelated channel
		// messages to a newly selected CLI.
		eligible := map[string]bool{}
		var started string
		for _, e := range visible {
			if e.Seq >= turnStartSeq {
				break
			}
			if e.Agent != a.ID() {
				continue
			}
			switch e.Type {
			case session.TypeTurnStart:
				started = ""
				var start agentloop.TurnStart
				if e.Decode(&start) == nil && start.Thread == in.Thread && start.Model.Provider == "local" && start.Model.Model == localID {
					started = start.Input
				}
			case session.TypeTurnEnd:
				var end agentloop.TurnEnd
				if started != "" && e.Decode(&end) == nil && end.InputID == started && end.Status == "completed" {
					eligible[started] = true
				}
				started = ""
			}
		}
		var history []string
		var root string
		var includeAnswer bool
		limitSeq := turnStartSeq
		for _, e := range visible {
			if limitSeq > 0 && e.Seq >= limitSeq {
				break
			}
			switch e.Type {
			case session.TypeTurnStart:
				if e.Agent == a.ID() {
					var start agentloop.TurnStart
					includeAnswer = e.Decode(&start) == nil && eligible[start.Input]
				}
			case session.TypeUserMessage:
				var m session.UserMessage
				if e.Decode(&m) != nil {
					continue
				}
				id := m.Inputs[a.ID()]
				if id == "" {
					id = m.InputID
				}
				if e.Seq == in.Thread && id != in.ID && !eligible[id] {
					root = m.Text
				}
				if eligible[id] && id != in.ID && strings.TrimSpace(m.Text) != "" {
					who := "User"
					if m.From != "" {
						who = m.From
					}
					history = append(history, fmt.Sprintf("%s: %s", who, strings.TrimSpace(m.Text)))
				}
			case session.TypeAssistantMessage:
				var m session.AssistantMessage
				if e.Decode(&m) != nil {
					continue
				}
				if e.Seq == in.Thread {
					root = m.Message.Text()
				}
				if includeAnswer && e.Agent == a.ID() && m.Model.Provider == "local" && m.Model.Model == localID {
					if txt := strings.TrimSpace(m.Message.Text()); txt != "" {
						history = append(history, "Assistant: "+txt)
					}
				}
			}
		}
		// Manual topics and handovers can start under a message that
		// this CLI never answered. Quote just that explicitly selected root.
		if text := strings.TrimSpace(root); text != "" {
			if r := []rune(text); len(r) > 1200 {
				text = string(r[:1200]) + "…"
			}
			sections = append(sections, fmt.Sprintf("[Topic root, quoted for context] %q", text))
		}
		if len(history) > 12 {
			history = history[len(history)-12:]
		}
		if len(history) > 0 {
			joined := strings.Join(history, "\n\n")
			if r := []rune(joined); len(r) > 12000 {
				joined = "…\n" + string(r[len(r)-12000:])
			}
			sections = append(sections, "[Prior Conversation Context]\n"+joined)
		}
	} else if lastSeenSeq > 0 {
		// Warm peer: surface any injected context (e.g. directory change) or
		// channel peer messages recorded since this CLI peer's last turn.
		var delta []string
		threads := map[string]int64{}
		for _, e := range visible {
			// A peer's turn can straddle lastSeenSeq.
			switch e.Type {
			case session.TypeTurnStart:
				var start agentloop.TurnStart
				if e.Decode(&start) == nil {
					threads[e.Agent] = start.Thread
				}
			case session.TypeTurnEnd:
				delete(threads, e.Agent)
			}
			if e.Seq <= lastSeenSeq {
				continue
			}
			if turnStartSeq > 0 && e.Seq >= turnStartSeq {
				break
			}
			switch e.Type {
			case session.TypeInject:
				if e.Agent == "" || (e.Agent == a.ID() && threads[e.Agent] == in.Thread) {
					var inj session.InjectData
					if e.Decode(&inj) == nil && strings.TrimSpace(inj.Text) != "" {
						delta = append(delta, strings.TrimSpace(inj.Text))
					}
				}
			case session.TypeAssistantMessage:
				if e.Agent != "" && e.Agent != a.ID() && threads[e.Agent] == in.Thread {
					var m session.AssistantMessage
					if e.Decode(&m) == nil && strings.TrimSpace(m.Message.Text()) != "" {
						delta = append(delta, fmt.Sprintf("[%s]: %s", e.Agent, strings.TrimSpace(m.Message.Text())))
					}
				}
			}
		}
		if len(delta) > 0 {
			sections = append(sections, strings.Join(delta, "\n\n"))
		}
	}

	var cur strings.Builder
	for _, u := range in.Use {
		switch u.Kind {
		case session.InvokeSkill:
			if strings.TrimSpace(u.Text) != "" {
				fmt.Fprintf(&cur, "<skill name=%q>\n%s\n</skill>\n\n", u.Name, strings.TrimSpace(u.Text))
			}
		case session.InvokePrompt:
			if strings.TrimSpace(u.Text) != "" {
				fmt.Fprintf(&cur, "<prompt name=%q>\n%s\n</prompt>\n\n", u.Name, strings.TrimSpace(u.Text))
			}
		case session.InvokePlan:
			cur.WriteString("[Plan Mode] First inspect the codebase read-only and outline a clear step-by-step implementation plan before editing files.\n\n")
		}
	}
	if in.Reply != nil && strings.TrimSpace(in.Reply.Text) != "" {
		fmt.Fprintf(&cur, "[Replying to %s: %q]\n", in.Reply.Who, in.Reply.Text)
	}
	cur.WriteString(strings.TrimSpace(in.Text))
	if len(in.AcceptanceCriteria)+len(in.Deliverables) > 0 {
		b, _ := json.Marshal(struct{ Checks, Deliverables []string }{in.AcceptanceCriteria, in.Deliverables})
		cur.WriteString("\n\n[Acceptance requirements, not authorization to execute commands] ")
		cur.Write(b)
	}
	if len(in.Attachments) > 0 {
		cur.WriteString("\n\n[Attached files in workspace]\n")
		for _, at := range in.Attachments {
			fmt.Fprintf(&cur, "- %s (%s)\n", at.Path, at.Name)
		}
	}
	if len(sections) == 0 {
		return cur.String()
	}
	sections = append(sections, cur.String())
	return strings.Join(sections, "\n\n")
}

// Plugin registers @crewbase/local-agent.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/local-agent",
	Optional:    []string{agent.ServiceKey},
	Description: "Official stdio drivers for local CLI coding agents (Codex, Antigravity, Claude Code).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		idle := defaultIdleTimeout
		if cfg.IdleTimeoutSec > 0 {
			idle = time.Duration(cfg.IdleTimeoutSec) * time.Second
		}
		svc := NewService(c, cfg.Dir, idle)
		c.Defer(svc.CloseAll)
		agent.Deleted.Listen(c, svc.closeByAgent)
		agent.Updated.Listen(c, func(sp agent.Spec) {
			// A running CLI may execute tools without a second host callback.
			// Drop the entire peer on permission downgrade.
			mode := sp.Mode
			if mode == "" {
				mode = agent.ModeSandbox
			}
			svc.retire(func(e *peerEntry) bool {
				return e.agentID == sp.ID && agent.Stricter(e.mode, mode) != e.mode
			})
		})
		c.GoLoop("localagent/reap", kernel.Supervised(func(ctx context.Context) {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					svc.reapIdle()
				}
			}
		}))
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}
		return c.Provide(agentloop.ExternalRunnerKey, agentloop.ExternalRunner(svc))
	},
})
