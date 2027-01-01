// Package feishu is the Feishu / Lark IM gateway ("@crewbase/im-feishu").
// Events and card callbacks arrive over the SDK's long connection
// (长连接 websocket), so no public request URL is needed (docs/06 §8).
//
// Config (see im.Config):
//
//	appId:       cli_xxx                         # not secret
//	botTokenRef: vault:crewbase/feishu-app    # the app secret
//	channel:     oc_xxx                          # chat id for notifications
//	allowUsers:  [ou_xxx]                        # open_ids
//	relayReplies: true
//	domain:      https://open.feishu.cn          # or https://open.larksuite.com
//
// In the developer console: enable the bot, subscribe im.message.receive_v1
// and card.action.trigger with "receive events through persistent
// connection", and grant im:message, im:message:send_as_bot (and
// im:chat:readonly so the setup dialog can list the bot's groups).
// Apps without im:message need im:message.reactions:write_only for progress reactions.
package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

// Config of the Feishu gateway.
type Config struct {
	im.Config
	AppID  string `json:"appId"`
	Domain string `json:"domain,omitempty"`
}

// Plugin registers the Feishu gateway.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/im-feishu",
	Inject:      []string{notify.ServiceKey, approval.ServiceKey, credentials.ServiceKey},
	Description: "Feishu / Lark IM gateway: notifications, approval cards and chat (long connection).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.AppID == "" {
			return errors.New("im-feishu: appId is required")
		}
		_, err = im.Start(c, "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) { return New(g, cfg), nil })
		return err
	},
})

// API is the message API the transport uses (faked in tests).
type API interface {
	Create(ctx context.Context, chat, msgType, content string) (string, error)
	Reply(ctx context.Context, msgID, msgType, content string, replyInThread bool) (messageID, threadID string, err error)
	Patch(ctx context.Context, msgID, content string) error
}

// ReactionAPI is the optional message reaction extension of API.
type ReactionAPI interface {
	AddReaction(ctx context.Context, messageID, emoji string) error
}

// Transport implements im.Transport.
type Transport struct {
	g   *im.Gateway
	cfg Config

	mu        sync.Mutex
	api       API
	chatTypes map[string]string
}

// New creates the transport.
func New(g *im.Gateway, cfg Config) *Transport { return &Transport{g: g, cfg: cfg} }

// SetAPI installs the message API (Run does it; tests call it directly).
func (t *Transport) SetAPI(api API) {
	t.mu.Lock()
	t.api = api
	t.mu.Unlock()
}

func (t *Transport) client() (API, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.api == nil {
		return nil, errors.New("feishu: not connected")
	}
	return t.api, nil
}

func (t *Transport) rememberChatType(chatID, chatType string) {
	if chatID == "" || chatType == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.chatTypes == nil {
		t.chatTypes = make(map[string]string)
	}
	if len(t.chatTypes) > 1024 {
		clear(t.chatTypes)
	}
	t.chatTypes[chatID] = chatType
}

// shouldReplyInThread reports whether a Feishu reply should set
// reply_in_thread=true. Group chats reply in threads; one-to-one (p2p) chats
// use standard replies to avoid platform rejection and keep DMs linear.
func (t *Transport) shouldReplyInThread(ctx context.Context, chat string, explicitPrivate bool) bool {
	if explicitPrivate {
		return false
	}
	if private, ok := im.PrivateChat(ctx); ok {
		return !private
	}
	if chat != "" {
		t.mu.Lock()
		chatType := t.chatTypes[chat]
		t.mu.Unlock()
		if chatType == "p2p" {
			return false
		}
	}
	return true
}

func (t *Transport) domain() string {
	if t.cfg.Domain != "" {
		return strings.TrimRight(t.cfg.Domain, "/")
	}
	return lark.FeishuBaseUrl
}

// Run implements im.Transport.
func (t *Transport) Run(ctx context.Context, ev im.Events) error {
	secret, err := t.g.Resolve(ctx, t.cfg.BotTokenRef)
	if err != nil {
		return err
	}
	lg := &logger{g: t.g}
	t.SetAPI(NewAPI(t.g, lark.NewClient(t.cfg.AppID, secret, lark.WithOpenBaseUrl(t.domain()), lark.WithLogger(lg), lark.WithLogLevel(larkcore.LogLevelWarn))))
	defer t.SetAPI(nil)

	d := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(_ context.Context, e *larkim.P2MessageReceiveV1) error {
			if e != nil && e.Event != nil && e.Event.Message != nil {
				t.rememberChatType(str(e.Event.Message.ChatId), str(e.Event.Message.ChatType))
			}
			if in, ok := Inbound(e); ok {
				t.g.DispatchMessage(ev, in)
			}
			return nil
		}).
		OnP2CardActionTrigger(func(ctx context.Context, e *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			a, ok := CardAction(e)
			if !ok {
				return nil, nil
			}
			toast := ev.Action(ctx, a)
			if toast == "" {
				return nil, nil
			}
			return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: toast}}, nil
		})
	ws := larkws.NewClient(t.cfg.AppID, secret,
		larkws.WithEventHandler(d), larkws.WithDomain(t.domain()),
		larkws.WithLogger(lg), larkws.WithLogLevel(larkcore.LogLevelWarn),
		larkws.WithOnReady(func() { ev.Connected(true, nil) }),
		larkws.WithOnReconnecting(func() { ev.Connected(false, errors.New("reconnecting")) }),
		larkws.WithOnReconnected(func() { ev.Connected(true, nil) }),
	)
	err = ws.Start(ctx)
	if ctx.Err() != nil {
		return nil
	}
	if err == nil {
		err = errors.New("long connection closed")
	}
	return fmt.Errorf("feishu ws: %s", t.g.Scrub(err.Error()))
}

// logger routes SDK logs to the gateway logger, scrubbed.
type logger struct{ g *im.Gateway }

func (l *logger) log(level slog.Level, args []any) {
	l.g.Logger().Log(context.Background(), level, "feishu sdk", "msg", l.g.Scrub(fmt.Sprint(args...)))
}
func (l *logger) Debug(_ context.Context, a ...any) { l.log(slog.LevelDebug, a) }
func (l *logger) Info(_ context.Context, a ...any)  { l.log(slog.LevelDebug, a) }
func (l *logger) Warn(_ context.Context, a ...any)  { l.log(slog.LevelWarn, a) }
func (l *logger) Error(_ context.Context, a ...any) { l.log(slog.LevelError, a) }

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Inbound converts im.message.receive_v1 (text, image, file, and post messages).
func Inbound(e *larkim.P2MessageReceiveV1) (im.Inbound, bool) {
	if e == nil || e.Event == nil || e.Event.Message == nil || e.Event.Sender == nil {
		return im.Inbound{}, false
	}
	m, s := e.Event.Message, e.Event.Sender
	if str(s.SenderType) != "user" || s.SenderId == nil {
		return im.Inbound{}, false
	}
	var text string
	var atts []im.Attachment
	msgType := str(m.MessageType)
	raw := str(m.Content)
	switch msgType {
	case "text":
		var content struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &content) != nil {
			return im.Inbound{}, false
		}
		text = content.Text
	case "image":
		var content struct {
			ImageKey string `json:"image_key"`
		}
		if json.Unmarshal([]byte(raw), &content) != nil || strings.TrimSpace(content.ImageKey) == "" {
			return im.Inbound{}, false
		}
		atts = append(atts, im.Attachment{
			Key:  content.ImageKey,
			Kind: "image",
			Name: content.ImageKey + ".png",
		})
	case "file":
		var content struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(raw), &content) != nil || strings.TrimSpace(content.FileKey) == "" {
			return im.Inbound{}, false
		}
		name := strings.TrimSpace(content.FileName)
		if name == "" {
			name = content.FileKey
		}
		atts = append(atts, im.Attachment{
			Key:  content.FileKey,
			Kind: "file",
			Name: name,
		})
	case "post":
		t, pa := parsePostContent(raw)
		text, atts = t, pa
		if strings.TrimSpace(text) == "" && len(atts) == 0 {
			return im.Inbound{}, false
		}
	default:
		return im.Inbound{}, false
	}

	direct := str(m.ChatType) == "p2p"
	for _, mn := range m.Mentions {
		key := str(mn.Key)
		if key == "" {
			continue
		}
		// Group messages reach the bot only when it is @-mentioned (without
		// the group-message permission), so a mention marks it addressed.
		if t := str(mn.MentionedType); t == "bot" || t == "" {
			direct = true
			text = strings.ReplaceAll(text, key, "")
		} else {
			text = strings.ReplaceAll(text, key, "@"+str(mn.Name))
		}
	}
	thread := str(m.RootId)
	if thread == "" {
		thread = str(m.ParentId)
	}
	hasReplyRef := thread != ""
	if thread == "" {
		thread = str(m.ThreadId)
	}
	return im.Inbound{
		User:        im.User{ID: str(s.SenderId.OpenId)},
		Chat:        str(m.ChatId),
		MessageID:   str(m.MessageId),
		Thread:      thread,
		Text:        strings.TrimSpace(text),
		Direct:      direct || hasReplyRef,
		Private:     str(m.ChatType) == "p2p",
		Attachments: atts,
	}, true
}

// CardAction converts a card.action.trigger callback.
func CardAction(e *callback.CardActionTriggerEvent) (im.Action, bool) {
	if e == nil || e.Event == nil || e.Event.Action == nil || e.Event.Operator == nil {
		return im.Action{}, false
	}
	v, _ := e.Event.Action.Value["v"].(string)
	if v == "" {
		return im.Action{}, false
	}
	a := im.Action{User: im.User{ID: e.Event.Operator.OpenID}, Value: v}
	if c := e.Event.Context; c != nil {
		a.Ref = im.Ref{Chat: c.OpenChatID, ID: c.OpenMessageID}
	}
	return a, true
}

// Card renders m as a Feishu interactive card (JSON 1.0 schema).
func Card(m im.Message) string {
	var els []any
	body := m.Body
	if m.Title == "" && body == "" {
		body = m.Text()
	}
	if body != "" {
		els = append(els, map[string]any{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": textutil.FitRunes(body, 3000)}})
	}
	if len(m.Buttons) > 0 {
		var acts []any
		for _, b := range m.Buttons {
			typ := "default"
			switch b.Style {
			case "primary":
				typ = "primary"
			case "danger":
				typ = "danger"
			}
			acts = append(acts, map[string]any{"tag": "button", "type": typ,
				"text": map[string]any{"tag": "plain_text", "content": b.Label}, "value": map[string]any{"v": b.Value}})
		}
		els = append(els, map[string]any{"tag": "action", "actions": acts})
	}
	var note []any
	if m.Footer != "" {
		note = append(note, map[string]any{"tag": "plain_text", "content": m.Footer})
	}
	if m.Agent != "" {
		note = append(note, map[string]any{"tag": "plain_text", "content": "Crewbase · " + m.Agent})
	}
	if len(note) > 0 {
		els = append(els, map[string]any{"tag": "note", "elements": note})
	}
	card := map[string]any{"config": map[string]any{"wide_screen_mode": true, "update_multi": true}, "elements": els}
	if m.Title != "" {
		tpl := "blue"
		if len(m.Buttons) > 0 {
			tpl = "orange"
		}
		card["header"] = map[string]any{"title": map[string]any{"tag": "plain_text", "content": textutil.FitRunes(m.Title, 100)}, "template": tpl}
	}
	b, _ := json.Marshal(card)
	return string(b)
}

// Text and rich text are both native chat messages. Only a report or
// actionable approval needs the interactive card layout.
func messageContent(m im.Message) (string, string) {
	if m.Report || len(m.Buttons) > 0 {
		return "interactive", Card(m)
	}
	m.Agent = "" // The bot is already identified by the chat client.
	text := m.Text()
	tag := "md"
	if strings.Contains(strings.ToLower(text), "<at") {
		// Both plain messages and Markdown interpret <at user_id="all">.
		// Keep model-generated or quoted mentions literal.
		tag = "text"
	} else if !textutil.HasMarkdown(text) {
		body, _ := json.Marshal(map[string]string{"text": text})
		return "text", string(body)
	}
	node := map[string]string{"tag": tag, "text": text}
	body, _ := json.Marshal(map[string]any{
		"zh_cn": map[string]any{"content": [][]map[string]string{{node}}},
	})
	return "post", string(body)
}

// Post implements im.Transport.
func (t *Transport) Post(ctx context.Context, m im.Message) (im.Ref, error) {
	api, err := t.client()
	if err != nil {
		return im.Ref{}, err
	}
	// Copy the SDK wrapper per request. Concurrent approvals must never
	// overwrite each other's request IDs on the shared transport.
	if sdk, ok := api.(sdkAPI); ok && m.RequestID != "" {
		sdk.uuid = m.RequestID
		api = sdk
	}
	reply := m.ReplyTo
	if reply == "" && !strings.HasPrefix(m.Thread, "omt_") {
		reply = m.Thread
	}
	msgType, content := messageContent(m)
	var id string
	thread := m.Thread
	if reply != "" {
		var replyThread string
		id, replyThread, err = api.Reply(ctx, reply, msgType, content, t.shouldReplyInThread(ctx, m.Chat, m.Private))
		if replyThread != "" {
			thread = replyThread
		}
	} else {
		id, err = api.Create(ctx, m.Chat, msgType, content)
	}
	if err != nil {
		return im.Ref{}, err
	}
	return im.Ref{Chat: m.Chat, ID: id, Thread: thread}, nil
}

// Edit implements im.Transport.
func (t *Transport) Edit(ctx context.Context, ref im.Ref, m im.Message) error {
	api, err := t.client()
	if err != nil {
		return err
	}
	return api.Patch(ctx, ref.ID, Card(m))
}

// React keeps both native reactions on the triggering message, even in a thread.
func (t *Transport) React(ctx context.Context, messageID string, reaction im.Reaction) error {
	api, err := t.client()
	if err != nil {
		return err
	}
	r, ok := api.(ReactionAPI)
	if !ok {
		return errors.New("feishu: reactions unsupported by client")
	}
	switch reaction {
	case im.ReactionWorking:
		return r.AddReaction(ctx, messageID, "OnIt")
	case im.ReactionDone:
		return r.AddReaction(ctx, messageID, "DONE")
	default:
		return errors.New("feishu: unknown progress reaction")
	}
}

// ---------------------------------------------------------------- SDK API

type sdkAPI struct {
	uuid string
	g    *im.Gateway
	c    *lark.Client
}

// NewAPI wraps an SDK client.
func NewAPI(g *im.Gateway, c *lark.Client) API { return sdkAPI{g: g, c: c} }

type responseError struct {
	error
	code int
}

func (e responseError) PlatformCode() int { return e.code }

func (a sdkAPI) fail(op string, err error, code int, msg string) error {
	if err != nil {
		return fmt.Errorf("feishu %s: %s", op, a.g.Scrub(err.Error()))
	}
	return responseError{fmt.Errorf("feishu %s: code %d %s", op, code, a.g.Scrub(msg)), code}
}

func (a sdkAPI) Create(ctx context.Context, chat, msgType, content string) (string, error) {
	idType := "chat_id"
	switch {
	case strings.HasPrefix(chat, "ou_"):
		idType = "open_id"
	case strings.HasPrefix(chat, "on_"):
		idType = "union_id"
	}
	body := larkim.NewCreateMessageReqBodyBuilder().ReceiveId(chat).MsgType(msgType).Content(content)
	if a.uuid != "" {
		body.Uuid(a.uuid)
	}
	resp, err := a.c.Im.Message.Create(ctx, larkim.NewCreateMessageReqBuilder().ReceiveIdType(idType).Body(body.Build()).Build())
	if err != nil || !resp.Success() {
		if resp != nil {
			return "", a.fail("create message", err, resp.Code, resp.Msg)
		}
		return "", a.fail("create message", err, 0, "")
	}
	if resp.Data == nil || strings.TrimSpace(str(resp.Data.MessageId)) == "" {
		return "", errors.New("feishu create message: missing message ID")
	}
	return *resp.Data.MessageId, nil
}

const (
	errCodeThreadReplyUnsupported  = 230071 // chat/group does not support reply in thread
	errCodeAggregatedNoThreadReply = 230072 // aggregated messages do not support reply in thread
)

func (a sdkAPI) replyOnce(ctx context.Context, msgID, msgType, content string, replyInThread bool) (*larkim.ReplyMessageResp, error) {
	body := larkim.NewReplyMessageReqBodyBuilder().MsgType(msgType).Content(content)
	if replyInThread {
		body.ReplyInThread(true)
	}
	if a.uuid != "" {
		body.Uuid(a.uuid)
	}
	return a.c.Im.Message.Reply(ctx, larkim.NewReplyMessageReqBuilder().MessageId(msgID).Body(body.Build()).Build())
}

func (a sdkAPI) Reply(ctx context.Context, msgID, msgType, content string, replyInThread bool) (string, string, error) {
	resp, err := a.replyOnce(ctx, msgID, msgType, content, replyInThread)
	// Explicit rejection means nothing was posted. Fall back once to a plain
	// reply if the chat (e.g. p2p or thread-disabled group) or an aggregated
	// message rejects reply_in_thread.
	if replyInThread && err == nil && resp != nil && !resp.Success() &&
		(resp.Code == errCodeThreadReplyUnsupported || resp.Code == errCodeAggregatedNoThreadReply) {
		resp, err = a.replyOnce(ctx, msgID, msgType, content, false)
	}
	if err != nil || !resp.Success() {
		if resp != nil {
			return "", "", a.fail("reply message", err, resp.Code, resp.Msg)
		}
		return "", "", a.fail("reply message", err, 0, "")
	}
	if resp.Data == nil || strings.TrimSpace(str(resp.Data.MessageId)) == "" {
		return "", "", errors.New("feishu reply message: missing message ID")
	}
	return *resp.Data.MessageId, strings.TrimSpace(str(resp.Data.ThreadId)), nil
}

func (a sdkAPI) Patch(ctx context.Context, msgID, content string) error {
	resp, err := a.c.Im.Message.Patch(ctx, larkim.NewPatchMessageReqBuilder().MessageId(msgID).
		Body(larkim.NewPatchMessageReqBodyBuilder().Content(content).Build()).Build())
	if err != nil || !resp.Success() {
		if resp != nil {
			return a.fail("patch message", err, resp.Code, resp.Msg)
		}
		return a.fail("patch message", err, 0, "")
	}
	return nil
}

func (a sdkAPI) AddReaction(ctx context.Context, messageID, emoji string) error {
	body := larkim.NewCreateMessageReactionReqBodyBuilder().
		ReactionType(larkim.NewEmojiBuilder().EmojiType(emoji).Build()).Build()
	req := larkim.NewCreateMessageReactionReqBuilder().MessageId(messageID).Body(body).Build()
	resp, err := a.c.Im.MessageReaction.Create(ctx, req)
	if err != nil {
		return a.fail("add reaction", err, 0, "")
	}
	if !resp.Success() {
		return a.fail("add reaction", nil, resp.Code, resp.Msg)
	}
	return nil
}
