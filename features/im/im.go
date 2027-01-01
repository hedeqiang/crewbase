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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/textutil"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServicePrefix prefixes the service key of every gateway ("im.telegram").
const ServicePrefix = "im."

// ---------------------------------------------------------------- model

// Button is one interactive button on a posted message.
type Button struct {
	Value string `json:"value"` // opaque payload returned in Action.Value
	Label string `json:"label"`
	Style string `json:"style,omitempty"` // "primary" | "danger" | ""
}

// Attachment is a multimedia file exchanged over IM (image, PDF, document, etc.).
type Attachment struct {
	Key  string // provider resource key (e.g. Feishu image_key / file_key)
	Name string // original file name
	Mime string // MIME type (e.g. image/png)
	Kind string // "image" | "file"
	Data []byte // optional in-memory bytes (for inbound)
	Path string // local workspace path (for outbound upload)
}

// Message is a platform-neutral outgoing message.
type Message struct {
	// RequestID stays fixed across retries of the same reviewed brief.
	RequestID string
	Chat      string // conversation id; "" = the gateway's configured channel
	// Thread is the root anchor of a conversation thread (Slack thread_ts).
	// ReplyTo is the specific message to reply to (Telegram, Discord,
	// Feishu); transports fall back to Thread when it is empty.
	Thread      string
	ReplyTo     string
	Private     bool // one-to-one chat; transports avoid group-only thread APIs
	Title       string
	Body        string
	Report      bool   // a published brief or report, independent of its text formatting
	Agent       string // agent display name, shown as context
	Footer      string // status line, e.g. "已批准 · Ada"
	Buttons     []Button
	Attachments []Attachment
}

// ChatReply distinguishes ordinary text from structured cards and reports.
func (m Message) ChatReply() bool {
	return m.Title == "" && m.Footer == "" && !m.Report && len(m.Buttons) == 0
}

// MarkdownReply reports whether this chat body benefits from rich rendering.
func (m Message) MarkdownReply() bool {
	return m.ChatReply() && textutil.HasMarkdown(m.Body)
}

// Text renders m as plain text (used by transports without rich layout and
// as a fallback/notification text).
func (m Message) Text() string {
	var b strings.Builder
	if m.Title != "" {
		b.WriteString(m.Title)
	}
	if m.Body != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.Body)
	}
	if m.Agent != "" && m.Title == "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("— " + m.Agent)
	}
	if m.Footer != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(m.Footer)
	}
	return b.String()
}

// Ref identifies a posted message.
type Ref struct {
	Chat   string `json:"chat"`
	ID     string `json:"id"`
	Thread string `json:"thread,omitempty"`
}

// User is an IM user.
type User struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (u User) display() string {
	if u.Name != "" {
		return u.Name
	}
	return u.ID
}

// Action is a button press.
type Action struct {
	User  User
	Value string
	Ref   Ref // the message carrying the button
}

// Inbound is a text message received by the bot.
type Inbound struct {
	User      User
	Chat      string
	MessageID string
	// Thread is the anchor the message replies to (Slack thread_ts,
	// Telegram/Discord replied-to message id, Feishu parent/root id); ""
	// for a top-level message.
	Thread string
	Text   string // bot mention already stripped
	// Direct: the bot is addressed (DM, @bot, reply to the bot).
	Direct      bool
	Private     bool // only a one-to-one chat, never a group mention
	Attachments []Attachment
}

// Events receives inbound traffic from a transport.
type Events interface {
	// Action handles a button press and returns a short text to show the
	// presser ("" = none). It returns quickly (platforms require an ack
	// within seconds).
	Action(ctx context.Context, a Action) string
	// Message handles an inbound text message.
	Message(ctx context.Context, in Inbound)
	// Connected reports connection state changes.
	Connected(ok bool, err error)
}

// Transport is the platform-specific part of a gateway.
type Transport interface {
	// Run connects (resolving tokens now) and delivers events until ctx is
	// done, then disconnects. A returned error makes the gateway reconnect
	// with backoff.
	Run(ctx context.Context, ev Events) error
	Post(ctx context.Context, m Message) (Ref, error)
	Edit(ctx context.Context, ref Ref, m Message) error
}

// MediaTransport is an optional Transport extension supporting inbound
// attachment download and outbound image/file upload.
type MediaTransport interface {
	Download(ctx context.Context, messageID string, att Attachment) ([]byte, string, error)
	SendAttachment(ctx context.Context, chat, replyTo string, att Attachment) (Ref, error)
}

type privateChatCtxKey struct{}

// WithPrivateChat annotates ctx with whether the target IM chat is a one-to-one
// direct message, allowing MediaTransport.SendAttachment to choose the right
// reply semantics without changing its signature.
func WithPrivateChat(ctx context.Context, private bool) context.Context {
	return context.WithValue(ctx, privateChatCtxKey{}, private)
}

// PrivateChat reports the private-chat annotation set by WithPrivateChat.
func PrivateChat(ctx context.Context) (private, ok bool) {
	v, ok := ctx.Value(privateChatCtxKey{}).(bool)
	return v, ok
}

// StreamingTransport is an optional Transport marker indicating that Edit can
// progressively patch an in-flight reply card while the model streams tokens.
type StreamingTransport interface {
	SupportsStreaming() bool
}

// ReactionTransport adds progress markers to the user's original message.
type ReactionTransport interface {
	React(ctx context.Context, messageID string, reaction Reaction) error
}

type Reaction string

const (
	ReactionWorking Reaction = "working"
	ReactionDone    Reaction = "done"
)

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

// Approval button verbs.
const (
	VerbAllow = "allow"
	VerbDeny  = "deny"
	VerbLater = "later"
)

// Labels (docs/06 §4, docs/03 §5.7).
const (
	LabelAllow = "批准"
	LabelDeny  = "拒绝"
	LabelLater = "稍后在桌面处理"
)

// NoApprove reports whether IM may only reject or defer requests of this
// category (code push: diffs are hard to review on a phone; payment is
// always blocked).
func NoApprove(category string) bool { return category == "push" || category == "payment" }

type pendingCard struct {
	req       approval.Request
	ref       Ref
	posted    time.Time
	noApprove bool
	claimed   bool
	decided   *approval.DecidedData // decision received before respond returned
	ch        chan verdict
}

type verdict struct {
	verb string
	user User
}

type threadKey struct{ chat, owner, message string }

type binding struct {
	owner    string
	receipts []receipt // guarded by Gateway.mu
	id       string
	agent    string
	session  string
	chat     string
	anchor   string
	listen   string // listened-in message id: its thread is bound only once the agent replies
	// dm: the one conversation of a user with an agent in a direct chat.
	// Each reply goes under the message it answers, not the first DM.
	dm      bool
	private bool // one-to-one chat, even when replying to a specific message in DM
	// keys: the thread keys routed here, oldest first (guarded by Gateway.mu)
	keys []threadKey
	// inflight: inputs queued from here whose turn has not ended, by when
	// they were queued (guarded by Gateway.mu, not saved)
	inflight map[string]time.Time
}

// maxInflight is how long a queued input keeps its conversation from being
// evicted when its turn's end is never seen (an input absorbed by another).
const maxInflight = 6 * time.Hour

// threadFor is the thread a reply to message msg goes into.
func (b *binding) threadFor(msg string) string {
	if b.dm && msg != "" {
		return msg
	}
	return b.anchor
}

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

// ---- binding persistence

type savedBinding struct {
	Owner    string    `json:"owner,omitempty"`
	Receipts []receipt `json:"receipts,omitempty"`
	ID       string    `json:"id"`
	Agent    string    `json:"agent"`
	Session  string    `json:"session"`
	Chat     string    `json:"chat"`
	Anchor   string    `json:"anchor,omitempty"`
	Msgs     []string  `json:"msgs"`
	Listen   string    `json:"listen,omitempty"`
	DM       bool      `json:"dm,omitempty"`
	Private  bool      `json:"private,omitempty"`
}

func (g *Gateway) statePath() string {
	if g.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(g.cfg.StateDir, "im-"+safeFile(g.name)+"-threads.json")
}

func safeFile(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

func (g *Gateway) loadBindings() {
	p := g.statePath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var list []savedBinding
	if json.Unmarshal(b, &list) != nil {
		return
	}
	for _, x := range list {
		bd := &binding{owner: x.Owner, id: x.ID, agent: x.Agent, session: x.Session, chat: x.Chat, anchor: x.Anchor, listen: x.Listen, dm: x.DM, private: x.Private || x.DM}
		g.restoreReceipts(bd, x.Receipts)
		g.byID[bd.id] = bd
		g.order = append(g.order, bd.id)
		for _, m := range x.Msgs {
			k := threadKey{x.Chat, x.Owner, m}
			g.bindings[k] = bd
			bd.keys = append(bd.keys, k)
			if strings.HasPrefix(m, "dm:") {
				bd.dm = true // saved before the flag existed
				bd.private = true
			}
		}
		if !bd.private && bd.session != "" {
			if st, ok := kernel.Lookup[*session.Store](g.c, session.ServiceKey); ok {
				if meta, err := st.Meta(bd.session); err == nil && meta.IMChatType == "private" {
					bd.private = true
				}
			}
		}
		bd.trimKeysLocked(g.bindings)
	}
}

// saveSoon writes the bindings at most every two seconds. Caller holds g.mu.
func (g *Gateway) saveSoon() {
	if g.statePath() == "" || g.savePending {
		return
	}
	g.savePending = true
	// Dispose waits for this writer. A timer outside the plugin lifetime
	// could overwrite the next gateway's newer snapshot after a reload.
	g.c.Go(func(ctx context.Context) {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return // final flush runs after all handlers exit
		case <-timer.C:
			g.flushBindings()
		}
	})
}

func (g *Gateway) flushBindings() {
	g.mu.Lock()
	g.savePending = false
	g.mu.Unlock()
	if err := g.saveBindings(); err != nil {
		g.log.Warn("saving IM bindings", "err", err)
	}
}

func (g *Gateway) saveBindings() error {
	p := g.statePath()
	if p == "" {
		return nil
	}
	// Serialize snapshots as well as writes: a delayed timer must not
	// overwrite a newer receipt with an earlier snapshot.
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	g.mu.Lock()
	list := make([]savedBinding, 0, len(g.order))
	for _, id := range g.order {
		b := g.byID[id]
		if b == nil {
			continue
		}
		msgs := make([]string, 0, len(b.keys))
		for _, k := range b.keys {
			if g.bindings[k] == b {
				msgs = append(msgs, k.message)
			}
		}
		list = append(list, savedBinding{Owner: b.owner, ID: b.id, Agent: b.agent, Session: b.session, Chat: b.chat, Anchor: b.anchor, Msgs: msgs, Listen: b.listen, DM: b.dm, Private: b.private, Receipts: slices.Clone(b.receipts)})
	}
	g.mu.Unlock()
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(p, data, 0600)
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

// awaitCard waits up to d for an approval card for agent+session posted
// in the last minute.
func (g *Gateway) awaitCard(ctx context.Context, agentID, sess string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	stop := context.AfterFunc(ctx, func() { g.mu.Lock(); g.cardWait.Broadcast(); g.mu.Unlock() })
	defer stop()
	t := time.AfterFunc(d, func() { g.mu.Lock(); g.cardWait.Broadcast(); g.mu.Unlock() })
	defer t.Stop()
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		for _, p := range g.pending {
			if p.req.Agent == agentID && p.req.Session == sess && !p.posted.IsZero() && time.Since(p.posted) < time.Minute {
				return true
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return false
		}
		g.cardWait.Wait()
	}
}

// ---------------------------------------------------------------- approval

type responder struct{ g *Gateway }

func (r responder) Name() string { return "im:" + r.g.name }

func (r responder) Respond(ctx context.Context, req approval.Request) (approval.Decision, bool) {
	return r.g.respond(ctx, req)
}

func newToken() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ActionValue encodes an approval button payload (≤ 32 bytes, fits
// Telegram's 64-byte callback_data).
func ActionValue(token, verb string) string { return "ap:" + token + ":" + verb }

func parseAction(v string) (token, verb string, ok bool) {
	rest, ok := strings.CutPrefix(v, "ap:")
	if !ok {
		return "", "", false
	}
	token, verb, ok = strings.Cut(rest, ":")
	return token, verb, ok
}

// ApprovalCard builds the card for req. Push/payment requests have no
// approve button; "以后都允许" is never offered in IM.
func ApprovalCard(req approval.Request, agentName, token string) Message {
	if agentName == "" {
		agentName = req.Agent
	}
	var body strings.Builder
	body.WriteString(req.Summary)
	if req.Reason != "" {
		body.WriteString("\n规则：" + req.Reason)
	}
	if req.Category != "" {
		body.WriteString("\n类别：" + req.Category)
	}
	m := Message{Title: agentName + " 等你批准", Body: body.String(), Agent: agentName}
	if !NoApprove(req.Category) {
		m.Buttons = append(m.Buttons, Button{Value: ActionValue(token, VerbAllow), Label: LabelAllow, Style: "primary"})
	} else {
		m.Body += "\n（这类操作只能在桌面批准）"
	}
	m.Buttons = append(m.Buttons,
		Button{Value: ActionValue(token, VerbDeny), Label: LabelDeny, Style: "danger"},
		Button{Value: ActionValue(token, VerbLater), Label: LabelLater},
	)
	return m
}

// approvable: req belongs in this chat, as messages do (reachable): an
// agent of the gateway's team, not someone's personal chat. A request of
// a sub-agent or a workflow is judged by its session's agents.
func (g *Gateway) approvable(req approval.Request) bool {
	// an MCP server's question (a form, a link to open) needs the app:
	// a chat card has only yes and no. Briefs need the private desktop
	// preview and must never fan out to other approval channels.
	if req.DesktopOnly || req.Elicit != nil || req.Tool == briefTool {
		return false
	}
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return g.cfg.Team == ""
	}
	var ids []string
	if req.Agent != "" {
		ids = append(ids, req.Agent)
	}
	if ss, err := r.Sessions().Get(req.Session); err == nil {
		meta := ss.Meta()
		if meta.Deleted {
			return false
		}
		if meta.Kind == "im" {
			// An IM turn's review must never fan out to another gateway or
			// its default notification room. The desktop remains available.
			return g.reviewInOriginalRoom(ss, req.Agent, req.OriginInput)
		}
		ids = append(ids, meta.Agents...)
	} else if req.Session != "" {
		return false
	}
	seen := false
	for _, id := range ids {
		a, ok := r.Get(id)
		if !ok {
			continue
		}
		sp := a.Spec()
		if sp.Ephemeral && sp.Parent != "" {
			if p, ok := r.Get(sp.Parent); ok {
				a = p
			}
		}
		if !g.reachable(a) || !g.cfg.ChatAgents[g.cfg.Channel].Allows(a.ID()) {
			return false
		}
		seen = true
	}
	return seen || g.cfg.Team == ""
}

// Team membership and pairings can change while waiting for a rate limit.
func (g *Gateway) postReview(ctx context.Context, req approval.Request, m Message) (Ref, error) {
	return g.postChecked(ctx, m, func() error {
		if g.c.Context().Err() != nil || !g.approvable(req) {
			return errors.New("im: review no longer authorized in this chat")
		}
		return nil
	})
}

func (g *Gateway) respond(ctx context.Context, req approval.Request) (approval.Decision, bool) {
	if g.c.Context().Err() != nil || !g.approvable(req) {
		return approval.Decision{}, false
	}
	// The approval service owns the request, which may remain pending on
	// desktop after this gateway (and its list of approvers) is replaced.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.c.Context(), cancel)
	defer stop()
	defer cancel()
	tok := newToken()
	p := &pendingCard{req: req, noApprove: NoApprove(req.Category), ch: make(chan verdict, 1)}
	g.mu.Lock()
	g.pending[tok] = p
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.pending, tok)
		g.mu.Unlock()
	}()

	card := ApprovalCard(req, g.agentName(req.Agent), tok)
	if r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey); ok {
		if ss, err := r.Sessions().Get(req.Session); err == nil && ss.Meta().Kind == "im" {
			if b, msgID := g.originReview(ss, req.Agent, req.OriginInput); b != nil {
				card.Chat = b.chat
				card.Thread = b.threadFor(msgID)
				card.ReplyTo = msgID
				card.Private = b.private
			}
		}
	}
	ref, err := g.postReview(ctx, req, card)
	if err != nil {
		if ctx.Err() == nil {
			g.log.Warn("post approval card", "err", err.Error())
		}
		return approval.Decision{}, false
	}
	g.mu.Lock()
	p.ref, p.posted = ref, time.Now()
	g.cardWait.Broadcast()
	g.mu.Unlock()

	// The first responder wins. Even after a local click, only the
	// approval service knows which decision was actually recorded.
	cc := closedCard{ref: ref, card: card, req: &req}
	defer func() { g.awaitOutcome(p, cc) }()
	select {
	case v := <-p.ch:
		if v.verb == "" || g.c.Context().Err() != nil || !g.approvable(req) {
			return approval.Decision{}, false
		}
		cc.user = v.user
		by := "im:" + g.name + ":" + v.user.ID
		switch v.verb {
		case VerbAllow:
			return approval.Decision{Outcome: approval.OutcomeAllowedOnce, By: by}, true
		case VerbDeny:
			return approval.Decision{Outcome: approval.OutcomeRejected, Message: "rejected in " + g.name + " by " + v.user.display(), By: by}, true
		default: // later: leave it to the desktop inbox
			done := make(chan struct{})
			cc.interim = done
			g.later(func(ctx context.Context) {
				defer close(done)
				g.editLog(ctx, ref, resolvedCard(card, "待桌面处理", "🖥 稍后在桌面处理 · "+v.user.display()), &req)
			})
			return approval.Decision{}, false
		}
	case <-ctx.Done():
		return approval.Decision{}, false
	}
}

// Chat lists often show only the header. Keep it in sync with the
// decision even when the original body and the footer are collapsed.
func resolvedCard(card Message, status, footer string) Message {
	card.Title = status + " · " + card.Agent
	card.Buttons, card.Footer = nil, footer
	return card
}

func (g *Gateway) editLog(ctx context.Context, ref Ref, m Message, req *approval.Request) {
	if err := g.edit(ctx, ref, m, req); err != nil && ctx.Err() == nil {
		g.log.Debug("edit card", "err", err.Error())
	}
}

type closedCard struct {
	ref     Ref
	card    Message
	req     *approval.Request
	user    User
	interim <-chan struct{}
}

func (g *Gateway) awaitOutcome(p *pendingCard, cc closedCard) {
	if g.c.Context().Err() != nil {
		return
	}
	g.mu.Lock()
	p.claimed = true
	if p.decided != nil {
		d := *p.decided
		g.mu.Unlock()
		g.applyOutcome(cc, d)
		return
	}
	if len(g.closed) > 500 {
		clear(g.closed)
	}
	g.closed[p.req.CallID] = cc
	g.mu.Unlock()
}

func (g *Gateway) onDecided(d approval.DecidedData) {
	g.mu.Lock()
	cc, ok := g.closed[d.CallID]
	delete(g.closed, d.CallID)
	if !ok {
		// A desktop or another gateway can decide while Post or the
		// callback is still in progress. Keep the result with the request.
		for _, p := range g.pending {
			if p.req.CallID == d.CallID {
				p.decided = &d
				break
			}
		}
	}
	g.mu.Unlock()
	if ok {
		g.applyOutcome(cc, d)
	}
}

func (g *Gateway) applyOutcome(cc closedCard, d approval.DecidedData) {
	local := cc.user.ID != "" && d.By == "im:"+g.name+":"+cc.user.ID
	by := d.By
	if local {
		by = cc.user.display()
	}
	var status, footer string
	switch d.Outcome {
	case approval.OutcomeAllowedOnce:
		status, footer = "已批准", "✅ 已在其他端批准"
		if local {
			footer = "✅ 已批准"
		}
	case approval.OutcomeRejected:
		status, footer = "已拒绝", "❌ 已在其他端拒绝"
		if local {
			footer = "❌ 已拒绝"
		}
	case approval.OutcomeCancelled:
		status, footer = "已取消", "⏹ 已取消"
	default:
		status, footer = "已失效", "⌛ 已失效（"+string(d.Outcome)+"）"
	}
	if by != "" {
		footer += " · " + by
	}
	card := resolvedCard(cc.card, status, footer)
	g.afterEdit(cc.interim, func(ctx context.Context) { g.editLog(ctx, cc.ref, card, cc.req) })
}

// Action implements Events: an approval button press.
func (g *Gateway) Action(_ context.Context, a Action) string {
	if g.c.Context().Err() != nil {
		return "这个网关已停用"
	}
	tok, verb, ok := parseAction(a.Value)
	if !ok {
		return ""
	}
	if !g.member(g.cfg.Channel, a.User.ID) || (g.cfg.Approvers != nil && !slices.Contains(g.cfg.Approvers, a.User.ID)) {
		g.log.Info("im approval press from non-allowed user ignored", "user", a.User.ID)
		return "你没有权限处理这个审批"
	}
	g.mu.Lock()
	p, ok := g.pending[tok]
	if !ok || p.claimed || p.decided != nil {
		g.mu.Unlock()
		return "这个审批已经处理过了"
	}
	// Feishu includes both IDs in card.action.trigger. A forwarded card
	// must not claim the original request, even for an allowed user.
	if g.provider == "feishu" && (a.Ref.Chat == "" || a.Ref.ID == "" ||
		a.Ref.Chat != p.ref.Chat || a.Ref.ID != p.ref.ID) {
		g.mu.Unlock()
		return "请在原审批卡片中操作"
	}
	if verb == VerbAllow && p.noApprove {
		g.mu.Unlock()
		return "这类操作只能在桌面批准"
	}
	if verb != VerbAllow && verb != VerbDeny && verb != VerbLater {
		g.mu.Unlock()
		return ""
	}
	p.claimed = true // keep tracking the request until respond registers the card
	g.mu.Unlock()
	// approvable can look up a binding under g.mu. Check after claiming
	// so a replay cannot win while the original click is being checked.
	if !g.approvable(p.req) {
		p.ch <- verdict{} // withdraw this responder, keep the desktop request
		return "审批权限已变更，请在桌面处理"
	}
	p.ch <- verdict{verb: verb, user: a.User}
	switch verb {
	case VerbAllow:
		return "已提交批准，最终结果请看卡片"
	case VerbDeny:
		return "已提交拒绝，最终结果请看卡片"
	}
	return "好的，稍后在桌面处理"
}

// ---------------------------------------------------------------- inbound

// maxBindings bounds the conversations kept; the least recently used one
// goes first. maxBindingKeys bounds the messages that route into one (a
// direct chat gains one or two with every message).
const (
	maxBindings    = 1000
	maxBindingKeys = 256
)

func bkey(chat, msg string) string { return chat + "\x00" + msg }

func (g *Gateway) bind(b *binding, chat string, msgIDs ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.byID[b.id]; !ok {
		g.byID[b.id] = b
		g.order = append(g.order, b.id)
		if len(g.order) > maxBindings {
			g.evictLocked()
		}
	} else if i := slices.Index(g.order, b.id); i >= 0 && i < len(g.order)-1 {
		// used again: it is the most recent now, not the next to go
		g.order = append(slices.Delete(g.order, i, i+1), b.id)
	}
	for _, id := range msgIDs {
		if id == "" {
			continue
		}
		k := threadKey{chat, b.owner, id}
		if g.bindings[k] != b {
			g.bindings[k] = b
			b.keys = append(b.keys, k)
		}
	}
	b.trimKeysLocked(g.bindings)
	g.saveSoon()
}

// evictLocked forgets the least recently used conversation that owes no
// reply: dropping one with a turn in flight would lose that reply. When
// every one is busy the count may run over, up to twice the bound.
func (g *Gateway) evictLocked() {
	now := g.now()
	i := slices.IndexFunc(g.order, func(id string) bool { b := g.byID[id]; return b == nil || !b.busy(now) })
	if i < 0 {
		if len(g.order) <= 2*maxBindings {
			return
		}
		i = 0
	}
	prev := g.byID[g.order[i]]
	g.order = slices.Delete(g.order, i, i+1)
	if prev == nil {
		return
	}
	for _, r := range prev.receipts {
		delete(g.received, bkey(prev.chat, r.Message))
	}
	delete(g.byID, prev.id)
	for _, k := range prev.keys {
		if g.bindings[k] == prev {
			delete(g.bindings, k)
		}
	}
}

// busy: a message to b is queued or being answered. Caller holds Gateway.mu.
func (b *binding) busy(now time.Time) bool {
	for id, at := range b.inflight {
		if now.Sub(at) < maxInflight {
			return true
		}
		delete(b.inflight, id)
	}
	return false
}

// settle notes that input id, queued from binding bid, has had its turn.
func (g *Gateway) settle(bid, id string) {
	g.mu.Lock()
	if b := g.byID[bid]; b != nil {
		delete(b.inflight, id)
	}
	g.mu.Unlock()
}

// Caller holds g.mu.
func (g *Gateway) markInflightLocked(b *binding, id string) {
	if b.inflight == nil {
		b.inflight = map[string]time.Time{}
	}
	b.inflight[id] = g.now()
}

// trimKeysLocked forgets b's oldest message keys beyond maxBindingKeys,
// keeping the ones that name the conversation itself (its anchor and a
// direct chat's "dm:" key). Caller holds Gateway.mu.
func (b *binding) trimKeysLocked(m map[threadKey]*binding) {
	for len(b.keys) > maxBindingKeys {
		i := slices.IndexFunc(b.keys, func(k threadKey) bool {
			return k.message != b.anchor && !strings.HasPrefix(k.message, "dm:") && !strings.HasPrefix(k.message, "omt_")
		})
		if i < 0 {
			return
		}
		if k := b.keys[i]; m[k] == b {
			delete(m, k)
		}
		b.keys = slices.Delete(b.keys, i, i+1)
	}
}

// Restricted Feishu groups require all three explicit allowlists. This never
// authorizes the owner's DM audience or enables gateway approvals.
func (g *Gateway) primaryChat(chat string) bool {
	return g.provider == "feishu" && g.cfg.BriefOnly && g.cfg.RelayReplies && g.cfg.DefaultAgent != "" && g.cfg.ChatAgents[chat].Allows(g.cfg.DefaultAgent) &&
		chat != "" && slices.Contains(g.cfg.PrimaryGroups, chat) && slices.Contains(g.cfg.AllowChats, chat) &&
		len(g.cfg.ChatUsers[chat]) > 0 && len(g.cfg.AllowUsers) > 0
}

func (g *Gateway) primaryGroup(chat, sender string) bool {
	return g.primaryChat(chat) && g.member(chat, sender)
}

// PrimaryGroupWorker revalidates queued inputs and restricts named delegation
// to this gateway's data agent. No desktop grants apply.
func (g *Gateway) PrimaryGroupWorker(in agent.Input) (string, bool) {
	if in.Personal != "" || in.Mode != agent.ModeReadOnly {
		return "", false
	}
	b := g.authorizedBinding(in)
	if b == nil || !g.primaryGroup(b.chat, in.SenderID) {
		return "", false
	}
	return g.cfg.DefaultAgent, true
}

func (g *Gateway) member(chat, user string) bool {
	if g.cfg.ChatMode != "" && !g.allowsGroup(chat) {
		dm, owner := g.privateContact()
		return chat != "" && chat == dm && user != "" && user == owner
	}
	return g.Allowed(user) && (len(g.cfg.ChatUsers) == 0 || slices.Contains(g.cfg.ChatUsers[chat], user))
}

func (g *Gateway) owner(in Inbound) string {
	if g.provider == "feishu" {
		return in.User.ID
	}
	return ""
}

func (g *Gateway) lookupBinding(in Inbound, msg string) *binding {
	if msg == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.bindings[threadKey{in.Chat, g.owner(in), msg}]
	if b != nil && g.byID[b.id] == nil {
		return nil
	}
	return b
}

// Bound reports whether a reply to message msg in chat reaches a
// conversation. A relayed reply is bound once the platform has answered
// with its id, a moment after it shows up in the chat.
func (g *Gateway) Bound(chat, msg string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key := range g.bindings {
		if key.chat == chat && key.message == msg {
			return true
		}
	}
	return false
}

// reachable: agents a chat may address — not personal chats, and only the
// bound team's when there is one.
func (g *Gateway) reachable(a *agent.Agent) bool {
	sp := a.Spec()
	if sp.Primary || sp.Kind == agent.KindChat || sp.Ephemeral {
		return false
	}
	return g.cfg.Team == "" || sp.TeamID() == agent.TeamOf(g.cfg.Team)
}

func (g *Gateway) findAgent(name string) (*agent.Agent, bool) {
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return nil, false
	}
	if a, ok := r.Get(name); ok && g.reachable(a) {
		return a, true
	}
	if a, ok := r.Get(agent.Slug(name)); ok && g.reachable(a) {
		return a, true
	}
	for _, a := range r.List() {
		if strings.EqualFold(a.Spec().Name, name) && g.reachable(a) {
			return a, true
		}
	}
	return nil, false
}

// ParseMention splits "@kai do this" into ("kai", "do this").
func ParseMention(text string) (name, rest string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") || len(text) < 2 {
		return "", "", false
	}
	name, rest, _ = strings.Cut(text[1:], " ")
	if i := strings.IndexAny(name, "\n\t"); i >= 0 {
		rest = name[i+1:] + " " + rest
		name = name[:i]
	}
	name = strings.TrimRight(name, ":：,，")
	return name, strings.TrimSpace(rest), name != ""
}

// DispatchMessage acknowledges the transport promptly while keeping the
// handler bound to this gateway through reconnects and configuration reloads.
func (g *Gateway) DispatchMessage(ev Events, in Inbound) {
	g.c.Go(func(ctx context.Context) { ev.Message(ctx, in) })
}

// Message implements Events.
func (g *Gateway) Message(ctx context.Context, in Inbound) {
	if g.c.Context().Err() != nil || in.Chat == "" || g.handlePair(ctx, in) {
		return
	}
	ownerDM := in.Private && g.cfg.ChatMode != ""
	if ownerDM {
		dm, owner := g.privateContact()
		if dm != in.Chat || owner != in.User.ID || owner == "" {
			return
		}
	} else if !g.allowsGroup(in.Chat) {
		return
	}
	if len(g.cfg.ChatUsers) > 0 && !g.member(in.Chat, in.User.ID) {
		return
	}
	groupPrimary := false
	if g.cfg.BriefOnly {
		_, _, command := briefCommand(in.Text)
		groupPrimary = !command && g.primaryGroup(in.Chat, in.User.ID)
		if g.provider != "feishu" || (!command && !groupPrimary) || !in.Direct || in.Private || len(in.Attachments) > 0 || !g.member(in.Chat, in.User.ID) || (groupPrimary && strings.HasPrefix(strings.TrimSpace(in.Text), "/")) {
			return
		}
	}
	if !g.claimMessage(in) {
		return
	}
	defer g.releaseMessage(in)
	group := g.provider == "feishu" && !in.Private && !g.cfg.BriefOnly
	parse := ParseMention
	if group && in.Direct {
		parse = g.groupMention
	}
	name, rest, mention := parse(in.Text)
	var target *agent.Agent
	var b *binding
	if ownerDM {
		target = g.linkedAssistant(in.Chat, in.User.ID)
		if target == nil {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if groupPrimary {
		p, ok := kernel.Lookup[interface{ Assistant() *agent.Agent }](g.c, "primary")
		if !ok {
			return
		}
		target = p.Assistant()
		if target == nil || g.cfg.Team != "" && agent.TeamOf(g.cfg.Team) != target.Spec().TeamID() {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if g.cfg.BriefOnly {
		// Always route a brief to the designated data agent, even in a primary thread.
		var ok bool
		target, ok = g.defaultAgent()
		if !ok || !g.cfg.ChatAgents[in.Chat].Allows(target.ID()) {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if mention {
		target, _ = g.findAgent(name)
		if target != nil && !g.cfg.ChatAgents[in.Chat].Allows(target.ID()) {
			target = nil
		}
	}
	// A blocked mention must not silently run on the thread's previous agent.
	_, scoped := g.cfg.ChatAgents[in.Chat]
	blockedMention := target == nil && mention && (scoped || group)
	if target == nil && !blockedMention {
		b = g.lookupBinding(in, in.Thread)
	}
	addressed := in.Direct || target != nil || b != nil
	if !addressed {
		if !blockedMention {
			g.listen(in)
		}
		return
	}
	if !g.member(in.Chat, in.User.ID) {
		g.refuse(ctx, in)
		return
	}
	reply := Message{Chat: in.Chat, Thread: in.Thread, ReplyTo: in.MessageID, Private: in.Private}
	if reply.Thread == "" {
		reply.Thread = in.MessageID
	}
	// Legacy allowlisted chats also support a paired primary alongside
	// ordinary agents. A managed private chat always routes to the owner.
	if in.Private && !ownerDM && in.User.ID != "" {
		if a := g.linkedAssistant(in.Chat, in.User.ID); a != nil &&
			(target == nil && b == nil && !mention || b != nil && b.agent == a.ID() || mention && (name == a.ID() || name == a.Spec().Name)) {
			target = a
			if !mention {
				rest = strings.TrimSpace(in.Text)
			}
		}
	}
	// Never let the classifier override an explicit address or a known thread.
	if target == nil && b == nil && !mention {
		d, ok := g.routeQuestion(ctx, in)
		if ctx.Err() != nil || g.c.Context().Err() != nil {
			return
		}
		if ok {
			rest = strings.TrimSpace(in.Text)
			if rest == "" && len(in.Attachments) == 0 {
				return
			}
			target = d
		}
	}
	switch {
	case target != nil:
		if rest == "" && len(in.Attachments) == 0 {
			reply.Body = "要对 " + target.Spec().Name + " 说什么？用法：@" + target.ID() + " 你的消息"
			g.postLog(ctx, reply)
			return
		}
	case b != nil:
		target, _ = g.chatAgentByID(in.Chat, b.agent)
		if target == nil && (scoped || group) {
			reply.Body = "原助手已不可用，请重新点名。" + g.agentHelp(in.Chat)
			g.postLog(ctx, reply)
			return
		}
		if rest == "" {
			rest = strings.TrimSpace(in.Text)
		}
	default:
		help := g.agentHelp(in.Chat)
		switch {
		case (scoped || group) && help == "":
			reply.Body = "本群暂无可用助手，请联系管理员。"
		case scoped && mention:
			reply.Body = "本群无法使用该助手。" + help
		case mention:
			reply.Body = "找不到 Agent「" + name + "」。" + help
		case group:
			reply.Body = "请用「助手ID：问题」或「@助手ID 问题」指定助手。" + help
		default:
			reply.Body = "用「@agent 消息」把消息发给某个 Agent。" + help
		}
		g.postLog(ctx, reply)
		return
	}
	a := target
	if a == nil || (rest == "" && len(in.Attachments) == 0) {
		return
	}
	var personal string
	if in.Private && in.User.ID != "" && !g.cfg.BriefOnly {
		personal = g.dmKey(a, in.Chat, in.User.ID)
		if personal != "" && (rest == "/memory" || strings.HasPrefix(rest, "/memory ")) {
			if svc, ok := kernel.Lookup[interface {
				DirectCommand(*agent.Agent, string, string) string
			}](g.c, agentloop.PrivateContextKey); ok {
				if a.Spec().Primary {
					personal = a.PersonalAudience("desktop", "owner")
				}
				reply.Body = svc.DirectCommand(a, personal, rest)
				g.postLog(ctx, reply)
				return
			}
		}
	}
	b, err := g.conversation(in, a, false)
	if err != nil {
		g.log.Warn("im conversation failed", "err", err)
		reply.Body = "没能创建会话，请稍后再试。"
		g.postLog(ctx, reply)
		return
	}
	if metric, question, ok := briefCommand(rest); ok && g.provider == "feishu" {
		if err := g.reserveBrief(b, in.MessageID); err != nil {
			g.log.Warn("brief receipt unavailable", "err", err)
			return
		}
		g.startBrief(in, a, b, brief.Scope{Target: brief.Target{Metric: metric, Gateway: g.name, Chat: b.chat}, Agent: a.ID()}, question)
		return
	}
	if g.cfg.BriefOnly && !groupPrimary {
		return
	}
	var llmAtts []llm.Attachment
	if len(in.Attachments) > 0 {
		llmAtts = g.saveInboundAttachments(ctx, a, in)
		if rest == "" {
			if len(llmAtts) > 0 {
				rest = "请查看附件并处理。"
			} else {
				reply.Body = "收到附件但下载失败，请稍后重试。"
				g.postLog(ctx, reply)
				return
			}
		}
	}
	from := in.User.display()
	id := session.NewID("in")
	streaming := !a.Spec().Primary && g.cfg.RelayReplies && g.supportsStreaming()
	reply.Thread = b.threadFor(in.MessageID)
	ack := func() {
		g.react(in.MessageID, ReactionWorking)
		// Feishu acknowledges the original message with a reaction. Keep
		// the desktop-only notice when no answer will follow in the chat.
		if streaming {
			reply.Agent = a.Spec().Name
			reply.Body = "思考中…"
			reply.Footer = "生成中"
		} else if g.provider == "feishu" && g.cfg.RelayReplies {
			return
		} else {
			reply.Body = "已转给 " + a.Spec().Name
			if !g.cfg.RelayReplies {
				reply.Body += "（回复请在桌面查看）"
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if ref, err := g.Post(cctx, reply); err == nil {
			g.bind(b, in.Chat, ref.ID, ref.Thread)
			if streaming {
				g.registerStreamCard(id, b, a.Spec().Name, ref, reply.Thread)
			}
		}
	}
	input := agent.Input{ID: id, Personal: personal, Session: b.session, Text: rest, From: from, SenderID: in.User.ID, Attachments: llmAtts, Tag: g.tag(b.id, in.MessageID)}
	if groupPrimary {
		input.Mode = agent.ModeReadOnly
	}
	if err := g.enqueue(a, b, in.MessageID, input, ack); err != nil {
		g.dropStreamCard(id)
		g.log.Warn("im enqueue failed", "agent", b.agent, "err", err.Error())
		reply.Body = "没能把消息交给 " + a.Spec().Name + "，请稍后再试。"
		reply.Footer = ""
		g.postLog(ctx, reply)
		return
	}
}

// defaultAgent is the gateway's default agent, when it exists and may be
// reached from this chat.
func (g *Gateway) defaultAgent() (*agent.Agent, bool) {
	if g.cfg.DefaultAgent == "" {
		return nil, false
	}
	return g.findAgent(g.cfg.DefaultAgent)
}

func (g *Gateway) agentHelp(chat string) string {
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return ""
	}
	var ids []string
	for _, a := range r.List() {
		if g.reachable(a) && g.cfg.ChatAgents[chat].Allows(a.ID()) {
			ids = append(ids, "@"+a.ID())
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return "可用：" + strings.Join(ids, " ")
}

func (g *Gateway) postLog(ctx context.Context, m Message) {
	if _, err := g.Post(ctx, m); err != nil && ctx.Err() == nil {
		g.log.Debug("im reply", "err", err.Error())
	}
}

// refuse answers a non-allowed user politely, at most every 10 minutes.
func (g *Gateway) refuse(ctx context.Context, in Inbound) {
	g.log.Info("im message from non-allowed user ignored", "user", in.User.ID)
	g.mu.Lock()
	last, seen := g.refused[in.User.ID]
	if seen && g.now().Sub(last) < 10*time.Minute {
		g.mu.Unlock()
		return
	}
	g.refused[in.User.ID] = g.now()
	g.mu.Unlock()
	th := in.Thread
	if th == "" {
		th = in.MessageID
	}
	g.postLog(ctx, Message{Chat: in.Chat, Thread: th, ReplyTo: in.MessageID, Private: in.Private,
		Body: "抱歉，你还没有被授权使用这个 Crewbase 机器人。请让管理员把你的用户 ID（" + in.User.ID + "）加到 allowUsers。"})
}

func (g *Gateway) tag(bindingID, msgID string) string {
	return "im:" + g.name + ":" + bindingID + ":" + msgID
}

// MaxRelay leaves room in a 3000-rune Slack section for code fences
// and the part number, including when rich formatting falls back to text.
const MaxRelay = 2950

// SplitReply budgets n UTF-16 units per chunk before numbering and balancing
// code fences. It prefers paragraphs, then lines, sentences and spaces.
// Long tables repeat their headers. Split code fences are closed and reopened.
func SplitReply(text string, n int) []string {
	if n <= 0 {
		return nil
	}
	r := []rune(strings.TrimSpace(text))
	var out []string
	open := false
	for len(r) > 0 {
		// Supplementary characters use two units in clients such as Discord.
		// Never cut in the middle of a rune, even with a one-unit budget.
		limit := 0
		for used := 0; limit < len(r); limit++ {
			used += utf16.RuneLen(r[limit])
			if used > n {
				break
			}
		}
		cut := max(1, limit)
		var header []rune
		if cut < len(r) {
			cut, header = replyCut(r, cut, open)
		}
		part := strings.TrimSpace(string(r[:cut]))
		if open {
			part = "```\n" + part
		}
		open = strings.Count(part, "```")%2 == 1
		if open {
			part += "\n```"
		}
		out = append(out, part)
		// Reuse the consumed rows for the next header without copying
		// the entire remaining reply on every page.
		if len(header) > 0 {
			cut -= len(header)
			copy(r[cut:], header)
		} else {
			for cut < len(r) && (r[cut] == ' ' || r[cut] == '\n') {
				cut++
			}
		}
		r = r[cut:]
	}
	if len(out) > 1 {
		for i := range out {
			out[i] = fmt.Sprintf("%s\n\n（%d/%d）", out[i], i+1, len(out))
		}
	}
	return out
}

func replyCut(r []rune, limit int, inCode bool) (int, []rune) {
	cut := bestCut(r[:limit])
	if inCode {
		return cut, nil
	}
	// Look one message ahead to keep a short table together when possible.
	for _, t := range textutil.MarkdownTables(string(r[:min(len(r), 2*limit)])) {
		if cut <= t.Start || cut >= t.End {
			continue
		}
		if t.End <= limit {
			return t.End, nil
		}
		if t.Start > 0 && t.End-t.Start <= limit {
			return t.Start, nil
		}
		// Continue on a row boundary. Always make progress even if a single
		// cell is larger than the transport budget.
		end := limit
		for end > t.Body && r[end-1] != '\n' {
			end--
		}
		if end > t.Body && t.Body-t.Start <= limit/2 {
			return end, r[t.Start:t.Body]
		}
		if t.Start > 0 {
			return t.Start, nil
		}
	}
	return cut, nil
}

func bestCut(r []rune) int {
	s := string(r)
	min := len(r) / 2
	for _, sep := range []string{"\n\n", "\n", "。", "！", "？", ". ", "! ", "? ", "；", "; ", " "} {
		if i := strings.LastIndex(s, sep); i >= 0 {
			at := utf8.RuneCountInString(s[:i+len(sep)])
			if at >= min {
				return at
			}
		}
	}
	return len(r)
}

func (g *Gateway) onTurnEnded(e agentloop.TurnEndEvent) {
	rest, ok := strings.CutPrefix(e.Input.Tag, "im:"+g.name+":")
	if !ok {
		return
	}
	if bid, _, ok := strings.Cut(rest, ":"); ok {
		g.settle(bid, e.Input.ID)
	}
	if !g.cfg.RelayReplies {
		return
	}
	sc := g.takeStreamCard(e.Input.ID, e.Agent, e.Session)
	g.forgetChatInput(e.Input.ID)
	_, msgID, _ := strings.Cut(rest, ":")
	b := g.authorizedBinding(e.Input)
	if b == nil || b.agent != e.Agent || b.session != e.Session {
		return
	}
	text := strings.TrimSpace(e.Text)
	switch {
	case e.Unsuccessful():
		text = "任务没有完成：" + e.Error
		if g.cfg.BriefOnly {
			text = "主助理未能完成任务，请稍后重试。"
		}
	case e.Status == "cancelled" && text == "":
		text = "已停止。"
	}
	if e.Status == "interrupted" {
		return
	}
	if b.listen != "" {
		if quiet(text) || text == "" {
			return
		}
		g.bind(b, b.chat, b.listen)
	}
	var atts []Attachment
	if e.Status == "completed" && !g.cfg.BriefOnly {
		atts = g.collectTurnAttachments(e.Agent, e.Session, e.Input.ID)
	}
	completed := e.Status == "completed" && (text != "" || len(atts) != 0)
	if text == "" {
		if len(atts) > 0 {
			text = "附件已生成。"
		} else {
			text = "本次任务没有返回可发送的内容，请在桌面查看。"
		}
	}
	g.stageDelivery(b, msgID, SplitReply(text, MaxRelay), atts, sc, e.Input, completed)
}

// ChatNorm describes delivery and visibility. Layout depends on the request.
const ChatNorm = "This turn answers a message from a team chat (%s). Your final reply is automatically posted to the same thread. " +
	"Lead with the answer. Match the detail and format to the current question. A quick check may need only a sentence, while a comparison may benefit from a table and context. " +
	"Make the answer useful in the chat itself. Readers cannot expand desktop tool results or open local workspace paths from the chat."

func (g *Gateway) noteChatInput(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.chatInputs == nil {
		g.chatInputs = map[string]time.Time{}
	}
	now := g.now()
	g.chatInputs[id] = now
	if len(g.chatInputs) > 512 {
		for k, t := range g.chatInputs {
			if now.Sub(t) > 24*time.Hour {
				delete(g.chatInputs, k)
			}
		}
	}
}

func (g *Gateway) forgetChatInput(id string) {
	g.mu.Lock()
	delete(g.chatInputs, id)
	g.mu.Unlock()
}

func (g *Gateway) chatNorm(ctx context.Context, args agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
	req, err := next(ctx, args)
	if err != nil || req == nil || args.Agent == nil {
		return req, err
	}
	g.mu.Lock()
	_, mine := g.chatInputs[args.Agent.CurrentInput()]
	g.mu.Unlock()
	if mine {
		req.System = strings.TrimRight(req.System, "\n") + "\n\n" + fmt.Sprintf(ChatNorm, g.platform())
		switch g.provider {
		case "feishu", "slack", "telegram", "discord":
			req.System += " You can combine plain text, Markdown headings, lists, code and pipe tables in one reply. Crewbase adapts the layout for this chat."
		}
	}
	return req, nil
}

func (g *Gateway) platform() string {
	switch g.provider {
	case "slack":
		return "Slack"
	case "telegram":
		return "Telegram"
	case "discord":
		return "Discord"
	case "feishu":
		return "Feishu / Lark"
	}
	return g.provider
}

// quiet reports a listening agent's "nothing to add".
func quiet(text string) bool {
	t := strings.Trim(strings.TrimSpace(text), "`*_.。 \n")
	return t == NoReply || strings.HasPrefix(t, NoReply+"\n") || strings.HasSuffix(t, "\n"+NoReply)
}

// listen hands a message nobody addressed to the listening agent, after
// the program filter (fast path); the agent decides whether to speak.
func (g *Gateway) listen(in Inbound) {
	l := g.cfg.Listen
	if l == nil || l.Agent == "" || in.Chat != g.cfg.Channel || !g.member(in.Chat, in.User.ID) {
		return
	}
	text := strings.TrimSpace(in.Text)
	min := l.MinChars
	if min <= 0 {
		min = 8
	}
	if utf8.RuneCountInString(text) < min {
		return
	}
	if len(l.Keywords) > 0 {
		low := strings.ToLower(text)
		hit := false
		for _, k := range l.Keywords {
			if k = strings.ToLower(strings.TrimSpace(k)); k != "" && strings.Contains(low, k) {
				hit = true
				break
			}
		}
		if !hit {
			return
		}
	}
	g.mu.Lock()
	if g.listenLim == nil {
		per := l.PerHour
		if per <= 0 {
			per = 20
		}
		g.listenLim = rate.NewLimiter(rate.Every(time.Hour/time.Duration(per)), 3)
	}
	ok := g.listenLim.Allow()
	g.mu.Unlock()
	if !ok {
		return
	}
	a, found := g.findAgent(l.Agent)
	if !found || !g.cfg.ChatAgents[in.Chat].Allows(a.ID()) {
		return
	}
	b, err := g.conversation(in, a, true)
	if err != nil {
		g.log.Warn("im listen conversation failed", "err", err)
		return
	}
	from := in.User.display()
	id := session.NewID("in")
	if err := g.enqueue(a, b, in.MessageID, agent.Input{ID: id, Session: b.session, Text: fmt.Sprintf(ListenPrompt, from, text), From: from, SenderID: in.User.ID,
		Tag: g.tag(b.id, in.MessageID), Mode: agent.ModeReadOnly}, nil); err != nil {
		g.log.Warn("im listen enqueue failed", "agent", a.ID(), "err", err.Error())
	}
}
