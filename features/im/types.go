package im

import "context"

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
