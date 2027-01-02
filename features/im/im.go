// Package im is the shared model of the IM gateways (PRD D-4: Slack,
// Telegram, Discord, Feishu). A gateway is one bot connection that
//
//   - is a notify.Channel: notifications are posted to a configured chat;
//   - is an approval.Responder: approval cards with 批准 / 拒绝 / 稍后在桌面处理
//     buttons; the first allowed person to press claims the request
//     (docs/06 §4). Push approvals only offer 拒绝 and 稍后在桌面处理;
//     "以后都允许" is never offered in IM;
//   - accepts inbound chat: "@<agent> text" or a reply in a thread bound to
//     an agent enqueues an agent.Input, and (opt-in, relayReplies) the
//     agent's reply is posted back to the same thread.
//
// Every connection is outbound (long polling / Socket Mode / Gateway
// websocket / Feishu long connection); no gateway opens an inbound port
// (docs/06 §8). Bot tokens are credential references resolved at connect
// time and scrubbed from every logged or returned error.
//
// Providers live in providers/im/<name> and implement Transport; Start
// wires a transport into the kernel.
package im

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServicePrefix prefixes the service key of every gateway ("im.telegram").
const ServicePrefix = "im."

// ---------------------------------------------------------------- config

// QuietHours mutes non-urgent notifications between From and To ("22:00",
// "08:00") in TZ (IANA name; "" = local). Approvals ignore quiet hours.
type QuietHours struct {
	From string `json:"from"`
	To   string `json:"to"`
	TZ   string `json:"tz,omitempty"`
}

// Active reports whether t falls inside the quiet window.
func (q *QuietHours) Active(t time.Time) bool {
	if q == nil || q.From == "" || q.To == "" {
		return false
	}
	from, ok1 := parseClock(q.From)
	to, ok2 := parseClock(q.To)
	if !ok1 || !ok2 || from == to {
		return false
	}
	if q.TZ != "" {
		if loc, err := time.LoadLocation(q.TZ); err == nil {
			t = t.In(loc)
		}
	}
	now := t.Hour()*60 + t.Minute()
	if from < to {
		return now >= from && now < to
	}
	return now >= from || now < to // wraps midnight
}

func parseClock(s string) (int, bool) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// Config is the common gateway config. Providers embed it.
type Config struct {
	// An empty mode preserves the original channel and allowlist policy.
	ChatMode     string `json:"chatMode,omitempty"`
	PrivateScope string `json:"privateScope,omitempty"`
	NotifyTarget string `json:"notifyTarget,omitempty"`
	// Name overrides the gateway name (default: the provider, e.g.
	// "telegram"); it is the notify channel name and the API path segment.
	Name string `json:"name,omitempty"`
	// BotTokenRef / AppTokenRef are credential references
	// (vault:crewbase/telegram-bot); never plaintext.
	BotTokenRef string `json:"botTokenRef"`
	AppTokenRef string `json:"appTokenRef,omitempty"`
	// Channel is the chat/channel id notifications and approval cards go to.
	Channel string `json:"channel"`
	// Approvers narrows AllowUsers for card actions (nil inherits, [] denies).
	// A nonempty ChatUsers map requires explicit membership in each chat.
	Approvers  []string               `json:"approvers"`
	ChatUsers  map[string][]string    `json:"chatUsers,omitempty"`
	ChatAgents map[string]GroupAgents `json:"chatAgents,omitempty"`
	// AllowUsers are platform user ids allowed to talk to
	// agents. Empty = nobody (fail closed).
	AllowUsers []string `json:"allowUsers"`
	// AllowChats limits inbound events and outbound messages. With no list
	// a brief-only gateway falls back to its notification channel.
	AllowChats    []string `json:"allowChats,omitempty"`
	PrimaryGroups []string `json:"primaryGroups,omitempty"`
	BriefOnly     bool     `json:"briefOnly,omitempty"`
	// RelayReplies posts agent replies back into the thread they came from.
	RelayReplies bool        `json:"relayReplies"`
	QuietHours   *QuietHours `json:"quietHours,omitempty"`
	// Approvals makes the gateway an approval responder (default true).
	Approvals *bool `json:"approvals,omitempty"`
	// NotifyKinds limits which notification kinds this channel receives
	// (default: notify's policy — everything except model switches).
	NotifyKinds []string `json:"notifyKinds,omitempty"`
	// RatePerMinute caps outgoing messages (default 20, burst 5).
	RatePerMinute int `json:"ratePerMinute,omitempty"`
	// StateDir keeps thread → conversation bindings across restarts
	// (im-<name>-threads.json); "" = memory only.
	StateDir string `json:"stateDir,omitempty"`
	// Listen lets an agent follow the channel without being @'d and step
	// in when it can help (off by default).
	Listen *Listen `json:"listen,omitempty"`
	// Team binds the chat to a team: only that team's agents can be
	// addressed from it ("" = any agent).
	Team string `json:"team,omitempty"`
	// DefaultAgent takes what the bot is sent without naming an agent: a
	// direct message, or "@bot …" with no agent named ("" = say how to
	// name one). Its direct-message conversations go on where they left off.
	DefaultAgent string `json:"defaultAgent,omitempty"`
}

// Listen configures listening in on the channel. Messages pass a program
// filter first (the channel itself, people in AllowUsers, MinChars,
// Keywords, PerHour); the agent then decides whether to reply and stays
// quiet otherwise. Listened-in turns run read-only: group chatter is
// untrusted input.
type Listen struct {
	Agent    string   `json:"agent"`
	Keywords []string `json:"keywords,omitempty"` // any of them (case-insensitive); empty = all
	MinChars int      `json:"minChars,omitempty"` // default 8
	PerHour  int      `json:"perHour,omitempty"`  // messages handed to the agent, default 20
}

// NoReply is what a listening agent answers to stay quiet.
const NoReply = "NO_REPLY"

// ListenPrompt wraps a message the agent was not addressed in.
const ListenPrompt = "[Listening in on the team chat — you were not addressed] %s wrote:\n\n%s\n\n" +
	"Reply only if you can clearly help right now: answer a question you know the answer to, point out a mistake or a risk, " +
	"or offer something useful you have. Your reply goes under that message in the chat. Otherwise reply with exactly " + NoReply +
	" and nothing else. When unsure, stay quiet."

func (c Config) approvals() bool {
	return !c.BriefOnly && c.ChatMode != "private" && (c.NotifyTarget == "" || c.NotifyTarget == "group") && (c.Approvals == nil || *c.Approvals)
}

// ---------------------------------------------------------------- gateway

// Status is the public state of a gateway (never contains tokens).
type Status struct {
	Name         string      `json:"name"`
	Provider     string      `json:"provider"`
	Plugin       string      `json:"plugin"`
	Connected    bool        `json:"connected"`
	Error        string      `json:"error,omitempty"`
	Since        time.Time   `json:"since,omitzero"`
	Channel      string      `json:"channel,omitempty"`
	AllowUsers   int         `json:"allowUsers"`
	RelayReplies bool        `json:"relayReplies"`
	Approvals    bool        `json:"approvals"`
	QuietHours   *QuietHours `json:"quietHours,omitempty"`
	Pending      int         `json:"pending"`
}

// Gateway is one running IM gateway.
type Gateway struct {
	daily          briefLedger
	name, provider string
	cfg            Config
	c              *kernel.Context
	log            *slog.Logger
	t              Transport
	limiter        *rate.Limiter
	// clock is swappable in tests while the gateway runs; read via now().
	clock atomic.Pointer[func() time.Time]

	mu          sync.Mutex
	saveMu      sync.Mutex
	routeMu     sync.Mutex
	out         outbox
	secrets     []string
	connected   bool
	lastErr     string
	since       time.Time
	pending     map[string]*pendingCard // token → card
	closed      map[string]closedCard   // callID → card awaiting final outcome
	received    map[string]*binding
	inflight    map[string]bool
	bindings    map[threadKey]*binding
	byID        map[string]*binding
	order       []string // binding ids, oldest first (bounded)
	savePending bool
	refused     map[string]time.Time
	cardWait    *sync.Cond
	listenLim   *rate.Limiter
	// active chat turns (input id → start), for the chat norm
	chatInputs map[string]time.Time
	// Pending reactions, keyed by the original message ID.
	reacting map[string]chan struct{}
	// progressive streaming cards keyed by input ID and active agent+session
	streamsByInput  map[string]*streamCard
	streamsByActive map[string]*streamCard
}

// New creates a gateway without starting it (Start does both).
func New(c *kernel.Context, provider string, cfg Config) *Gateway {
	name := cfg.Name
	if name == "" {
		name = provider
	}
	rpm := cfg.RatePerMinute
	if rpm <= 0 {
		rpm = 20
	}
	g := &Gateway{
		name: name, provider: provider, cfg: cfg, c: c,
		log:      c.Log().With("im", name),
		limiter:  rate.NewLimiter(rate.Every(time.Minute/time.Duration(rpm)), 5),
		pending:  map[string]*pendingCard{},
		closed:   map[string]closedCard{},
		bindings: map[threadKey]*binding{},
		received: map[string]*binding{},
		inflight: map[string]bool{},
		byID:     map[string]*binding{},
		refused:  map[string]time.Time{},
	}
	g.setNow(time.Now)
	g.cardWait = sync.NewCond(&g.mu)
	g.loadBindings()
	return g
}

// Name returns the gateway name.
func (g *Gateway) Name() string { return g.name }

// Config returns the gateway config.
func (g *Gateway) Config() Config { return g.cfg }

// Start creates a gateway, builds its transport with mk, registers the
// notify channel, approval responder and listeners on c, provides it as
// "im.<name>" and connects in the background. Everything is undone (and
// the connection closed) when c disposes.
func Start(c *kernel.Context, provider string, cfg Config, mk func(g *Gateway) (Transport, error)) (*Gateway, error) {
	g := New(c, provider, cfg)
	t, err := mk(g)
	if err != nil {
		return nil, g.ScrubErr(err)
	}
	if err := g.loadOutbox(); err != nil {
		return nil, fmt.Errorf("load IM outbox: %w", err)
	}
	g.t = t
	if provider == "feishu" && cfg.StateDir != "" {
		if err := g.loadRuns(); err != nil {
			return nil, err
		}
	}
	if len(cfg.AllowUsers) == 0 && !g.privateEnabled() {
		g.log.Warn("im gateway has no allowUsers: nobody can approve or talk to agents")
	}
	if n, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey); ok && !cfg.BriefOnly && cfg.NotifyTarget != "off" {
		n.AddChannel(c, channel{g})
		if len(cfg.NotifyKinds) > 0 {
			for _, k := range notify.Kinds {
				n.SetEnabled(k, g.name, slices.Contains(cfg.NotifyKinds, k))
			}
		}
	}
	if cfg.approvals() {
		if a, ok := kernel.Lookup[*approval.Service](c, approval.ServiceKey); ok {
			a.AddResponder(c, responder{g})
		}
	}
	approval.Decided.Listen(c, g.onDecided)
	agentloop.TurnEnded.Listen(c, g.onTurnEnded)
	if cfg.RelayReplies {
		agentloop.TurnStarted.Listen(c, g.onTurnStarted)
		agentloop.Stream.Listen(c, g.onStreamChunk)
		agentloop.Request.Use(c, g.chatNorm)
	}
	if err := c.Provide(ServicePrefix+g.name, g); err != nil {
		return nil, err
	}
	c.Defer(func() {
		g.mu.Lock()
		pending := g.savePending
		g.mu.Unlock()
		if pending {
			g.flushBindings()
		}
	})
	if provider == "feishu" && cfg.StateDir != "" && cfg.DefaultAgent != "" && cfg.RelayReplies {
		c.Go(g.watchBriefs)
	}
	// run reconnects on its own; GoLoop also restarts it after a panic in
	// the transport instead of leaving the gateway dead
	c.GoLoop("im/"+g.name, func(ctx context.Context) error {
		g.run(ctx)
		return nil
	})
	return g, nil
}

// Resolve resolves a credential reference and remembers the value so it is
// scrubbed from errors. The value must never be logged.
func (g *Gateway) Resolve(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("credential reference not configured")
	}
	cs, ok := kernel.Lookup[*credentials.Service](g.c, credentials.ServiceKey)
	if !ok {
		return "", errors.New("credentials service unavailable")
	}
	v, err := cs.Resolve(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", ref, err)
	}
	g.AddSecret(v)
	return v, nil
}

// AddSecret registers a value to scrub from errors and logs.
func (g *Gateway) AddSecret(v string) {
	if v == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !slices.Contains(g.secrets, v) {
		g.secrets = append(g.secrets, v)
	}
}

// scrubOutboundKnown scrubs exact known Vault/credential secrets (plus this
// gateway's own resolved tokens) from outbound IM text without applying broad
// regex patterns, so code examples and placeholder keys are never mangled.
func (g *Gateway) scrubOutboundKnown(s string) string {
	if s == "" {
		return s
	}
	if svc, ok := kernel.Lookup[*redact.Service](g.c, redact.ServiceKey); ok {
		s = svc.ScrubKnown(s)
	} else if cs, ok := kernel.Lookup[*credentials.Service](g.c, credentials.ServiceKey); ok {
		s = redact.WithKnown(s, cs.Secrets())
	}
	g.mu.Lock()
	secs := append([]string(nil), g.secrets...)
	g.mu.Unlock()
	if len(secs) > 0 {
		s = redact.WithKnown(s, secs)
	}
	return s
}

func (g *Gateway) scrubOutboundMessage(m Message) Message {
	m.Title = g.scrubOutboundKnown(m.Title)
	m.Body = g.scrubOutboundKnown(m.Body)
	m.Footer = g.scrubOutboundKnown(m.Footer)
	return m
}

// Scrub replaces every known secret in s.
func (g *Gateway) Scrub(s string) string {
	g.mu.Lock()
	secs := append([]string(nil), g.secrets...)
	g.mu.Unlock()
	for _, v := range secs {
		s = strings.ReplaceAll(s, v, "***")
	}
	return s
}

// ScrubErr returns err with secrets scrubbed from its message (nil stays nil).
func (g *Gateway) ScrubErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if s := g.Scrub(msg); s != msg {
		return errors.New(s)
	}
	return err
}

// Logger returns the gateway's logger. Never log tokens.
func (g *Gateway) Logger() *slog.Logger { return g.log }

func (g *Gateway) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := g.t.Run(ctx, g)
		if ctx.Err() != nil {
			break
		}
		g.Connected(false, err)
		if err != nil {
			g.log.Warn("im connection lost", "err", g.Scrub(err.Error()))
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	g.Connected(false, nil)
}

func (g *Gateway) now() time.Time { return (*g.clock.Load())() }

func (g *Gateway) setNow(f func() time.Time) { g.clock.Store(&f) }

// Connected implements Events.
func (g *Gateway) Connected(ok bool, err error) {
	g.mu.Lock()
	becameReady := ok && !g.connected
	if ok != g.connected {
		g.since = g.now().UTC()
	}
	g.connected = ok
	g.lastErr = ""
	if err != nil {
		g.lastErr = err.Error()
	}
	for _, v := range g.secrets {
		g.lastErr = strings.ReplaceAll(g.lastErr, v, "***")
	}
	g.mu.Unlock()
	if becameReady && g.provider == "feishu" {
		g.resumeBriefs()
	}
}

// Status returns the public state.
func (g *Gateway) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	return Status{
		Name: g.name, Provider: g.provider, Plugin: g.c.PluginID(),
		Connected: g.connected, Error: g.lastErr, Since: g.since,
		Channel: g.cfg.Channel, AllowUsers: len(g.cfg.AllowUsers),
		RelayReplies: g.cfg.RelayReplies, Approvals: g.cfg.approvals(),
		QuietHours: g.cfg.QuietHours, Pending: len(g.pending),
	}
}

// Allowed reports whether a platform user id is on the allowlist.
func (g *Gateway) Allowed(userID string) bool {
	return userID != "" && slices.Contains(g.cfg.AllowUsers, userID)
}

func (g *Gateway) allowsChat(chat string) bool {
	if g.allowsGroup(chat) {
		return true
	}
	dm, _ := g.privateContact()
	return chat != "" && chat == dm
}

func (g *Gateway) allowsGroup(chat string) bool {
	if g.cfg.ChatMode != "" {
		return (g.cfg.ChatMode == "groups" || g.cfg.ChatMode == "both") && chat != "" && slices.Contains(g.cfg.AllowChats, chat)
	}
	if len(g.cfg.AllowChats) > 0 {
		return slices.Contains(g.cfg.AllowChats, chat)
	}
	return !g.cfg.BriefOnly || chat != "" && chat == g.cfg.Channel
}

// Post sends a rate-limited message.
func (g *Gateway) Post(ctx context.Context, m Message) (Ref, error) {
	return g.postChecked(ctx, m, nil)
}

// A rate limit can outlive a pairing or a publishing grant. Revalidate
// after waiting and immediately before handing content to the transport.
func (g *Gateway) postChecked(ctx context.Context, m Message, check func() error) (Ref, error) {
	notification := m.Chat == ""
	if notification {
		switch g.cfg.NotifyTarget {
		case "off":
			return Ref{}, errors.New("im: notifications disabled")
		case "private":
			m.Chat, _ = g.privateContact()
		default:
			m.Chat = g.cfg.Channel
		}
	}
	if m.Chat == "" || !g.allowsChat(m.Chat) {
		return Ref{}, errors.New("im: no authorized channel configured")
	}
	if err := g.limiter.Wait(ctx); err != nil {
		return Ref{}, err
	}
	if g.c.Context().Err() != nil || !g.allowsChat(m.Chat) {
		return Ref{}, errors.New("im: destination no longer authorized")
	}
	if notification && g.cfg.NotifyTarget == "private" {
		if chat, _ := g.privateContact(); chat != m.Chat {
			return Ref{}, errors.New("im: private chat unlinked")
		}
	}
	if check != nil {
		if err := check(); err != nil {
			return Ref{}, err
		}
	}
	m = g.scrubOutboundMessage(m)
	writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ref, err := g.t.Post(writeCtx, m)
	return ref, g.ScrubErr(err)
}

// Edit updates a posted message (rate-limited).
func (g *Gateway) Edit(ctx context.Context, ref Ref, m Message) error {
	return g.edit(ctx, ref, m, nil)
}

func (g *Gateway) edit(ctx context.Context, ref Ref, m Message, review *approval.Request) error {
	if !g.allowsChat(ref.Chat) {
		return errors.New("im: channel not authorized")
	}
	if err := g.limiter.Wait(ctx); err != nil {
		return err
	}
	// A posted card may outlive the team's access. Retire the buttons
	// without copying the summary or the desktop decision back to the chat.
	if review != nil && !g.approvable(*review) {
		m = Message{Title: "审批已失效", Body: "请在桌面查看审批。"}
	}
	m = g.scrubOutboundMessage(m)
	return g.ScrubErr(g.t.Edit(ctx, ref, m))
}

// Test posts a test message to the configured channel.
func (g *Gateway) Test(ctx context.Context) (Ref, error) {
	return g.Post(ctx, Message{Title: "Crewbase 测试消息", Body: "IM 网关「" + g.name + "」已连接，通知会发到这里。"})
}

func (g *Gateway) agentName(id string) string {
	if id == "" {
		return ""
	}
	if r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey); ok {
		if a, ok := r.Get(id); ok {
			return a.Spec().Name
		}
	}
	return id
}

// later runs fn in the gateway's lifetime (async side effects of
// synchronous events must not block the emitter).
func (g *Gateway) later(fn func(ctx context.Context)) {
	g.afterEdit(nil, fn)
}

// Reactions are best effort. A fast reply must not put "done" before
// "working", but neither request should hold up the model or the reply.
func (g *Gateway) react(id string, reaction Reaction) {
	t, ok := g.t.(ReactionTransport)
	if !ok || !g.cfg.RelayReplies || id == "" {
		return
	}
	done := make(chan struct{})
	g.mu.Lock()
	if g.reacting == nil {
		g.reacting = make(map[string]chan struct{})
	}
	previous := g.reacting[id]
	g.reacting[id] = done
	g.mu.Unlock()
	g.afterEdit(previous, func(ctx context.Context) {
		defer func() {
			g.mu.Lock()
			if g.reacting[id] == done {
				delete(g.reacting, id)
			}
			close(done)
			g.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := t.React(ctx, id, reaction); err != nil && g.c.Context().Err() == nil {
			g.log.Warn("IM reaction failed", "reaction", reaction, "err", g.ScrubErr(err))
		}
	})
}

// Wait for any earlier edit before starting the new request's timeout.
func (g *Gateway) afterEdit(previous <-chan struct{}, fn func(ctx context.Context)) {
	g.c.Go(func(ctx context.Context) {
		if previous != nil {
			select {
			case <-previous:
			case <-ctx.Done():
				return
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		fn(cctx)
	})
}

// ---------------------------------------------------------------- notify

type channel struct{ g *Gateway }

func (ch channel) Name() string { return ch.g.name }

func (ch channel) Send(ctx context.Context, n notify.Notification) error {
	g := ch.g
	if !n.Urgent && g.cfg.QuietHours.Active(g.now()) {
		return nil
	}
	m := Message{Title: n.Title, Body: n.Body, Agent: g.agentName(n.Agent), Report: n.Kind == notify.KindBrief}
	if n.Kind == notify.KindNeedsYou && (n.Agent != "" || n.Session != "") {
		// A plain reminder can carry the same summary as the approval card.
		// Keep it in scope even on notification-only gateways.
		req := approval.Request{Agent: n.Agent, Session: n.Session}
		if !g.approvable(req) || (g.cfg.approvals() && g.awaitCard(ctx, n.Agent, n.Session, 2*time.Second)) {
			return nil
		}
		_, err := g.postReview(ctx, req, m)
		return err
	}
	_, err := g.Post(ctx, m)
	return err
}
