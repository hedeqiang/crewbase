// Package browser defines the `browser` capability: one browser per agent,
// with its own persistent profile, that a person can take over (docs/01 A-1,
// S-5; docs/06 §6).
//
// Providers (browser-chrome, later a remote browser) implement Browser and
// drive pages through the Page interface. Consumers are the model-facing
// browser_* tools and the takeover API. The takeover rules live here, in
// Control, so that every provider enforces them the same way:
//
//   - While a person controls an agent's browser, every agent operation fails
//     with ErrTakenOver and nothing about the page is returned. An agent
//     operation that was in flight when the takeover started is cancelled and
//     its result is discarded.
//   - Screenshot and Input are for the person only; the model never receives
//     a screenshot.
//   - Login state lives in the browser profile, never in logs.
package browser

import (
	"context"
	"errors"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the service key of the browser capability.
const ServiceKey = "browser"

// Errors shared by providers and consumers.
var (
	// ErrTakenOver means a person controls the browser; the agent must
	// wait until control is handed back.
	ErrTakenOver = errors.New("the user is controlling the browser")
	// ErrNotTakenOver is returned by Handback / Input when nobody holds
	// the browser.
	ErrNotTakenOver = errors.New("the browser is not taken over")
	// ErrNotController is returned when someone other than the person who
	// took over tries to act on the browser.
	ErrNotController = errors.New("the browser is controlled by someone else")
	// ErrNotRunning is returned by Screenshot / Input when the agent has no
	// running browser.
	ErrNotRunning = errors.New("the browser is not running")
	// ErrClosed is returned after the provider has been unloaded.
	ErrClosed = errors.New("the browser provider is closed")
	// ErrNoFrames is returned by frame operations on a page that cannot
	// reach into iframes.
	ErrNoFrames = errors.New("this browser cannot reach into frames")
	// ErrNoWindow is returned by Windower.SetWindow when no desktop
	// window can be shown (attached or already windowed browser, no
	// display, or the window failed to open).
	ErrNoWindow = errors.New("the browser cannot open a window here")
)

// State is a snapshot of one agent's browser.
type State struct {
	Agent   string `json:"agent"`
	Running bool   `json:"running"`
	URL     string `json:"url,omitempty"`
	Title   string `json:"title,omitempty"`
	// TakenOverBy is the person (caller identity) controlling the browser,
	// "" when the agent controls it.
	TakenOverBy string    `json:"takenOverBy,omitempty"`
	Since       time.Time `json:"since,omitzero"` // takeover start
	Headless    bool      `json:"headless"`
	Attached    bool      `json:"attached,omitempty"`
	// View tells the takeover UI how to show the page: "frames" means
	// frame-by-frame screenshots plus Input (headless browsers), "window"
	// means a real browser window is visible on the desktop.
	View string `json:"view,omitempty"`
	// Window is true while a takeover runs in a desktop window that a
	// headless browser was switched to (Windower); View is then "window".
	Window bool `json:"window,omitempty"`
	// CanWindow is true when a takeover can switch to a desktop window.
	CanWindow bool `json:"canWindow,omitempty"`
	// Engine identifies the active browser engine ("builtin" or "chrome").
	Engine string `json:"engine,omitempty"`
	// TabCount is the number of tabs owned by this agent.
	TabCount int `json:"tabCount,omitempty"`
	// StepLabel describes the agent's current live browser action.
	StepLabel string `json:"stepLabel,omitempty"`
	// Streamable is true when the provider supports real-time WebSocket screencast.
	Streamable bool `json:"streamable,omitempty"`
}

// TabInfo describes a single browser tab.
type TabInfo struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Active  bool   `json:"active"`
	Loading bool   `json:"loading,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Owner   string `json:"owner"` // "agent" | "user"
}

// ConsoleEntry is a captured browser console error or warning.
type ConsoleEntry struct {
	Level string    `json:"level"`
	Text  string    `json:"text"`
	URL   string    `json:"url,omitempty"`
	Line  int       `json:"line,omitempty"`
	At    time.Time `json:"at,omitzero"`
}

// NetworkError is a failed HTTP/fetch/XHR request observed in the page.
type NetworkError struct {
	Method string    `json:"method,omitempty"`
	URL    string    `json:"url"`
	Status int       `json:"status,omitempty"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at,omitzero"`
}

// Diagnostics holds recent console errors and failed network requests.
type Diagnostics struct {
	Console []ConsoleEntry `json:"console,omitempty"`
	Network []NetworkError `json:"network,omitempty"`
}

// ScreencastFrame is one live frame pushed over WebSocket screencast.
type ScreencastFrame struct {
	Data   []byte
	Mime   string // "image/jpeg" | "image/png"
	Width  int
	Height int
	URL    string
	Title  string
	Seq    uint64
}

// VisualPage is an optional extension of Page for richer human-like input,
// viewport resizing, live virtual cursor overlays, and console/network capture.
type VisualPage interface {
	Hover(ctx context.Context, x, y float64) error
	DoubleClick(ctx context.Context, x, y float64) error
	RightClick(ctx context.Context, x, y float64) error
	SetViewport(ctx context.Context, width, height int) error
	Diagnostics(ctx context.Context) (Diagnostics, error)
	SetAgentStatus(ctx context.Context, label string, x, y float64, showCursor bool)
}

// UploadPage is an optional extension of Page for attaching local files to
// `<input type="file">` elements.
type UploadPage interface {
	UploadFiles(ctx context.Context, frame string, localRef int, paths []string) error
}

// TabbedBrowser is an optional extension of Browser for managing multiple
// isolated tabs per agent.
type TabbedBrowser interface {
	Tabs(agentID string) []TabInfo
	OpenTab(ctx context.Context, agentID, rawURL string) (TabInfo, error)
	SwitchTab(ctx context.Context, agentID, tabID string) error
	CloseTab(ctx context.Context, agentID, tabID string) error
}

// Screencaster is an optional extension of Browser that streams live frames
// (e.g. CDP Page.startScreencast at 15-30fps) instead of 2fps PNG polling.
type Screencaster interface {
	SubscribeScreencast(ctx context.Context, agentID string) (<-chan ScreencastFrame, error)
}

// EngineController is an optional extension of Browser exposed by desktop
// dual-engine builds so settings can inspect/switch active engines and open
// user tabs in the built-in side-panel browser.
type EngineController interface {
	Engine() string
	AvailableEngines() []string
	SetEngine(engine string) error
	ProfileMode() string
	SetProfileMode(mode string) error
	OpenUserTab(rawURL string) error
	SetSidePanelOpen(open bool)
	SidePanelOpen() bool
	ClearHistory() error
}

// Windower is implemented by browsers whose takeover can move from the
// frame view to a real window on the desktop and back, keeping the profile
// and the open tabs. The agent stays paused throughout; hand-back returns
// the browser to headless.
type Windower interface {
	// SetWindow moves a takeover held by `by` to a desktop window (open)
	// or back to the frame view.
	SetWindow(agentID, by string, open bool) error
}

// ChromeHandoffer is implemented by dual-engine desktop browsers that can
// seamlessly transfer an active tab or takeover (e.g. Google/Apple OAuth
// sign-in blocked in embedded WebViews) to a real desktop Chrome window
// without interrupting an in-flight browser_request_takeover.
type ChromeHandoffer interface {
	ChromeAvailable() bool
	HandoffToChrome(ctx context.Context, agentID, by, rawURL string) error
}

// Input is one human input during a takeover.
type Input struct {
	Type string  `json:"type"` // click | key | navigate | scroll
	X    float64 `json:"x,omitempty"`
	Y    float64 `json:"y,omitempty"`
	// Text is the text to insert (key) or a key name: Enter, Tab,
	// Backspace, Delete, Escape, ArrowUp, ArrowDown, ArrowLeft, ArrowRight.
	Text string  `json:"text,omitempty"`
	URL  string  `json:"url,omitempty"`
	DY   float64 `json:"dy,omitempty"`
}

// Input types.
const (
	InputClick    = "click"
	InputKey      = "key"
	InputNavigate = "navigate"
	InputScroll   = "scroll"
)

// Browser is the `browser` service.
// HostFilter is implemented by browsers that can restrict every request a
// page makes (not only top-level navigation) to allowed hosts.
type HostFilter interface {
	// SetHostFilter restricts the agent's browser to hosts allow accepts;
	// nil lifts the restriction.
	SetHostFilter(agentID string, allow func(host string) bool)
}

type Browser interface {
	// Session returns the agent's browser session, starting the browser on
	// demand. It fails with ErrTakenOver while a person controls it.
	Session(ctx context.Context, agentID string) (*Session, error)
	// Release closes the agent's browser (attached browsers are only
	// disconnected). An active takeover ends.
	Release(agentID string)
	// Takeover gives control to a person (by identifies the caller). The
	// browser is started if it is not running. Taking over again by the
	// same person is a no-op; by someone else fails with ErrNotController.
	Takeover(agentID, by string) error
	// Handback returns control to the agent.
	Handback(agentID string) error
	// State reports the agent's browser state.
	State(agentID string) State
	// Screenshot captures the visible page as PNG. It is for the person's
	// takeover view only and never goes to the model.
	Screenshot(agentID string) ([]byte, error)
	// Input applies a person's input; only the person who took over may.
	// The input is never logged.
	Input(agentID, by string, in Input) error
	// AwaitHandback blocks until a takeover of the agent's browser that is
	// active now, or starts later, has ended, or ctx is done.
	AwaitHandback(ctx context.Context, agentID string) (State, error)
}

// Page drives one browser tab. Providers implement it; consumers reach it
// only through a Session, which enforces the takeover rules.
type Page interface {
	Navigate(ctx context.Context, url string) error
	Back(ctx context.Context) error
	// Eval evaluates a JavaScript expression (promises are awaited) and
	// decodes its JSON value into out (which may be nil).
	Eval(ctx context.Context, expr string, out any) error
	Click(ctx context.Context, x, y float64) error
	InsertText(ctx context.Context, text string) error
	// Key presses a named key (see Input.Text).
	Key(ctx context.Context, key string) error
	Scroll(ctx context.Context, x, y, dy float64) error
	Screenshot(ctx context.Context) ([]byte, error)
	Location(ctx context.Context) (url, title string, err error)
}

// FramePage is implemented by pages that reach into iframes, same-origin
// and cross-origin (out-of-process) alike. A frame is an opaque id; "" is
// the main frame. Scripts run in an isolated world of the frame, so state a
// script leaves on window (element refs) is invisible to the page and kept
// between calls until the frame navigates.
type FramePage interface {
	// EvalFrame evaluates expr in frame like Page.Eval.
	EvalFrame(ctx context.Context, frame, expr string, out any) error
	// ChildFrame returns the frame shown by the element
	// window.__crewbaseFrames[index] that a script left in frame.
	ChildFrame(ctx context.Context, frame string, index int) (string, error)
}

// TakeoverEvent is the payload of the takeover events.
type TakeoverEvent struct {
	Agent string    `json:"agent"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
}

var (
	// TakeoverStarted / TakeoverEnded are dispatched in the agent's scope.
	TakeoverStarted = kernel.NewEmit[TakeoverEvent]("browser/takeover-started")
	TakeoverEnded   = kernel.NewEmit[TakeoverEvent]("browser/takeover-ended")
	// Changed reports a state change (started, stopped, taken over, handed
	// back) for live UIs.
	Changed = kernel.NewEmit[State]("browser/changed")
)

// Renderer is implemented by browsers that can render a page in a
// throwaway headless browser: no profile, no agent session, nothing kept.
// It is how an agent checks a page it made (a screenshot of its own work
// is not a page from the web, so it may go to the model).
type Renderer interface {
	Render(ctx context.Context, url string, o RenderOptions) (Rendered, error)
}

// RenderOptions are the viewport sizes to render at (CSS pixels).
type RenderOptions struct {
	Sizes []Size
	// Settle is how long to wait after load for scripts (default 800ms).
	Settle time.Duration
}

// Size is a viewport.
type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Rendered is what rendering found.
type Rendered struct {
	Title string `json:"title"`
	// Shots: one PNG per size (the viewport, not the whole page).
	Shots []Shot `json:"-"`
	// Errors: uncaught exceptions and console.error messages.
	Errors []string `json:"errors,omitempty"`
	// Failed: resources that did not load (URL and reason).
	Failed []string `json:"failed,omitempty"`
}

// Shot is the page at one size.
type Shot struct {
	Size
	PNG []byte
	// TextChars: visible text in the page (0: maybe a blank page).
	TextChars int `json:"textChars"`
	// Elements: visible elements with a size.
	Elements int `json:"elements"`
	// Overflow: the page is wider than the viewport by this many pixels.
	Overflow int `json:"overflow"`
	// PageHeight: the whole page's height.
	PageHeight int `json:"pageHeight"`
}
