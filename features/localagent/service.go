package localagent

import (
	"context"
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
	mu       sync.Mutex
	agentID  string
	sessID   string
	localID  string
	binPath  string
	cwd      string
	mode     string
	peer     livePeer
	lastSeq  int64
	lastUsed time.Time
	inUse    bool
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

func (s *Service) closeByLocalID(localID string) {
	s.mu.Lock()
	var victims []livePeer
	for k, e := range s.peers {
		if e.localID == localID {
			if e.peer != nil {
				victims = append(victims, e.peer)
			}
			delete(s.peers, k)
		}
	}
	s.mu.Unlock()
	for _, p := range victims {
		p.close()
	}
}

func (s *Service) closeByAgent(agentID string) {
	s.mu.Lock()
	var victims []livePeer
	for k, e := range s.peers {
		if e.agentID == agentID {
			if e.peer != nil {
				victims = append(victims, e.peer)
			}
			delete(s.peers, k)
		}
	}
	s.mu.Unlock()
	for _, p := range victims {
		p.close()
	}
}

// CloseAll terminates every running CLI subprocess tree concurrently.
func (s *Service) CloseAll() {
	s.mu.Lock()
	var victims []livePeer
	for k, e := range s.peers {
		if e.peer != nil {
			victims = append(victims, e.peer)
		}
		delete(s.peers, k)
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range victims {
		wg.Add(1)
		go func(lp livePeer) {
			defer wg.Done()
			lp.close()
		}(p)
	}
	wg.Wait()
}

func (s *Service) reapIdle() {
	now := time.Now()
	s.mu.Lock()
	var victims []livePeer
	for k, e := range s.peers {
		if !e.inUse && (e.peer == nil || !e.peer.alive() || now.Sub(e.lastUsed) > s.idleTimeout) {
			if e.peer != nil {
				victims = append(victims, e.peer)
			}
			delete(s.peers, k)
		}
	}
	s.mu.Unlock()
	for _, p := range victims {
		p.close()
	}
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
	if !in.OwnerConfirmed && in.Personal == "" && !strings.HasPrefix(in.Tag, "subagent:") && !strings.Contains(in.Text, "[handover]") {
		return errors.New("未获宿主机本人授权，已拒绝调用本机 Agent")
	}
	return nil
}

// RunTurn implements agentloop.ExternalRunner.
func (s *Service) RunTurn(ctx context.Context, disp kernel.Dispatcher, a *agent.Agent, ss *session.Session, in agent.Input, localID string) (agentloop.ExternalTurnResult, error) {
	if err := s.authorizeTurn(a, in); err != nil {
		return agentloop.ExternalTurnResult{}, err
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

	// Ensure isolated git worktree binding if the agent points at a git repository.
	if origin := a.OriginProjectDir(); origin != "" && a.Spec().EffectiveWorktreeMode() == agent.WorktreeIsolated && a.Spec().WorktreeID == "" && s.c != nil {
		if binder, ok := kernel.Lookup[agent.WorktreeBinder](s.c, agent.WorktreeBinderKey); ok {
			_ = binder.BindAgent(ctx, a, origin, a.Spec().WorktreeMode)
		}
	}

	ws := a.Workspace()
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return agentloop.ExternalTurnResult{}, fmt.Errorf("创建工作目录失败：%w", err)
	}
	effMode := agent.Stricter(a.Mode(), in.Mode)

	key := a.ID() + "\x00" + ss.ID()
	s.mu.Lock()
	entry := s.peers[key]
	if entry == nil {
		entry = &peerEntry{agentID: a.ID(), sessID: ss.ID()}
		s.peers[key] = entry
	}
	entry.inUse = true
	s.mu.Unlock()

	entry.mu.Lock()
	defer func() {
		entry.lastUsed = time.Now()
		entry.mu.Unlock()
		s.mu.Lock()
		entry.inUse = false
		s.mu.Unlock()
	}()

	events := session.Visible(ss.Events(), a.ID())
	turnStartSeq := latestTurnStartSeq(events, a.ID())

	// Reset cached peer if driver, binary path, cwd, mode changed or history rewound.
	needFresh := entry.peer == nil || !entry.peer.alive() ||
		entry.localID != localID || entry.binPath != info.Path ||
		entry.cwd != ws || entry.mode != effMode ||
		(entry.lastSeq > 0 && hasRewindSince(ss.Events(), a.ID(), entry.lastSeq))

	if needFresh {
		if entry.peer != nil {
			entry.peer.close()
			entry.peer = nil
		}
		var instructions string
		if !a.IsChat() {
			instructions = strings.TrimSpace(a.Instructions())
		}
		peer, err := s.startPeer(ctx, info, ws, effMode, instructions)
		if err != nil {
			return agentloop.ExternalTurnResult{}, err
		}
		entry.peer = peer
		entry.localID = localID
		entry.binPath = info.Path
		entry.cwd = ws
		entry.mode = effMode
		entry.lastSeq = 0
	}

	promptText := buildTurnPrompt(a, events, turnStartSeq, entry.lastSeq, needFresh, in)
	sink := newTurnSink(s.c, disp, a, ss, in, localID)
	res, err := entry.peer.runTurn(ctx, sink, promptText)
	if err != nil {
		if !entry.peer.alive() {
			entry.peer.close()
			entry.peer = nil
		}
		return res, err
	}
	entry.lastSeq = ss.LastSeq()
	return res, nil
}

func (s *Service) startPeer(ctx context.Context, info AgentInfo, cwd, mode, instructions string) (livePeer, error) {
	var extraArgs []string
	if s.testExtraArgs != nil {
		extraArgs = s.testExtraArgs[info.ID]
	}
	switch info.ID {
	case agent.LocalAntigravity:
		return startAgyPeer(ctx, info, cwd, extraArgs, s.testExtraEnv)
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
func buildTurnPrompt(a *agent.Agent, visible []session.Event, turnStartSeq, lastSeenSeq int64, isFresh bool, in agent.Input) string {
	var sections []string

	// Antigravity ACP has no separate system-prompt field on session/new, so
	// role instructions are prepended on the first turn of a fresh session.
	if isFresh && !a.IsChat() && a.Spec().LocalAgent == agent.LocalAntigravity {
		if instr := strings.TrimSpace(a.Instructions()); instr != "" {
			sections = append(sections, "[Agent Role & Instructions]\n"+instr)
		}
	}

	if isFresh {
		// Include bounded prior conversation history when switching drivers or resuming after restart.
		var history []string
		limitSeq := turnStartSeq
		for _, e := range visible {
			if limitSeq > 0 && e.Seq >= limitSeq {
				break
			}
			switch e.Type {
			case session.TypeUserMessage:
				var m session.UserMessage
				if e.Decode(&m) == nil && m.InputID != in.ID && strings.TrimSpace(m.Text) != "" {
					who := "User"
					if m.From != "" {
						who = m.From
					}
					history = append(history, fmt.Sprintf("%s: %s", who, strings.TrimSpace(m.Text)))
				}
			case session.TypeAssistantMessage:
				var m session.AssistantMessage
				if e.Decode(&m) == nil {
					if txt := strings.TrimSpace(m.Message.Text()); txt != "" {
						who := "Assistant"
						if e.Agent != "" && e.Agent != a.ID() {
							who = e.Agent
						}
						history = append(history, fmt.Sprintf("%s: %s", who, txt))
					}
				}
			}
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
		for _, e := range visible {
			if e.Seq <= lastSeenSeq {
				continue
			}
			if turnStartSeq > 0 && e.Seq >= turnStartSeq {
				break
			}
			switch e.Type {
			case session.TypeInject:
				if e.Agent == "" || e.Agent == a.ID() {
					var inj session.InjectData
					if e.Decode(&inj) == nil && strings.TrimSpace(inj.Text) != "" {
						delta = append(delta, strings.TrimSpace(inj.Text))
					}
				}
			case session.TypeAssistantMessage:
				if e.Agent != "" && e.Agent != a.ID() {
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
