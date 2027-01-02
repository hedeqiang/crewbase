package browsertools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Caller identifies the person behind a gateway request without exposing
// the token: "<device>:<first 8 bytes of sha256(token)>".
func Caller(r *gateway.Request) string {
	tok := ""
	if r.HTTP != nil {
		if h := r.HTTP.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			tok = strings.TrimPrefix(h, "Bearer ")
		} else {
			tok = r.HTTP.URL.Query().Get("token")
		}
	}
	sum := sha256.Sum256([]byte(tok))
	return r.Device + ":" + hex.EncodeToString(sum[:8])
}

// Local reports whether the request comes from the desktop on the machine
// running Crewbase (the local owner token over loopback with no proxy headers),
// where a browser window would be visible.
func Local(r *gateway.Request) bool {
	if r == nil || !r.LocalOwner() {
		return false
	}
	return r.HTTP.Header.Get("X-Real-Ip") == ""
}

// Screenshot is the takeover view frame returned by the API.
type Screenshot struct {
	Mime   string `json:"mime"`
	Data   string `json:"data"` // base64 PNG
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url,omitempty"`
	Title  string `json:"title,omitempty"`
}

func apiErr(err error) error {
	switch {
	case errors.Is(err, browser.ErrNotController):
		return &gateway.Error{Status: 403, Code: "forbidden", Message: "the browser is controlled by someone else"}
	case errors.Is(err, browser.ErrNotTakenOver):
		return gateway.Conflict("take over the browser first")
	case errors.Is(err, browser.ErrNotRunning):
		return gateway.Conflict("the browser is not running")
	case errors.Is(err, browser.ErrNoWindow):
		return gateway.Conflict("%v", err)
	case errors.Is(err, browser.ErrClosed):
		return gateway.Conflict("the browser provider is unavailable")
	}
	return gateway.BadRequest("%v", err)
}

// APIPlugin exposes the takeover flow to people. Screenshots and input are
// served only to the person who took over (screenshots also while the agent
// is not running) and are never sent to the model or logged.
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/browser-api",
	Inject:      []string{gateway.ServiceKey, browser.ServiceKey},
	Optional:    []string{agent.ServiceKey},
	Description: "Browser takeover API: state, takeover, handback, screenshot frames and input, move to a desktop window and back; browser.state SSE.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		b := kernel.Use[browser.Browser](c, browser.ServiceKey)
		agentFor := func(id string) (*agent.Agent, error) {
			reg, ok := kernel.Lookup[*agent.Registry](c, agent.ServiceKey)
			if !ok {
				return nil, nil
			}
			a, ok := reg.Get(id)
			if !ok {
				return nil, gateway.NotFound()
			}
			return a, nil
		}
		mobile := []string{"mobile", "im"}

		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/browser", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if _, err := agentFor(r.Params["id"]); err != nil {
					return nil, err
				}
				st := b.State(r.Params["id"])
				_, win := b.(browser.Windower)
				chromeAvail := false
				if ch, ok := b.(browser.ChromeHandoffer); ok && ch.ChromeAvailable() {
					chromeAvail = Local(r)
				}
				return struct {
					browser.State
					Mine bool `json:"mine"`
					// WindowHere: this client can move the takeover to a window
					// (it runs on the machine where the window would open).
					WindowHere      bool `json:"windowHere"`
					ChromeAvailable bool `json:"chromeAvailable,omitempty"`
				}{st, st.TakenOverBy != "" && st.TakenOverBy == Caller(r), win && st.CanWindow && Local(r), chromeAvail}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/browser/takeover",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				if err := b.Takeover(id, Caller(r)); err != nil {
					return nil, apiErr(err)
				}
				return b.State(id), nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/browser/handback",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				st := b.State(id)
				if st.TakenOverBy == "" {
					return nil, apiErr(browser.ErrNotTakenOver)
				}
				if st.TakenOverBy != Caller(r) {
					return nil, apiErr(browser.ErrNotController)
				}
				if err := b.Handback(id); err != nil {
					return nil, apiErr(err)
				}
				return b.State(id), nil
			}})
		// Move a takeover to a real window on the desktop and back. Only for
		// the local desktop: the window opens on the machine running
		// Crewbase, which a phone or a remote client cannot see.
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/browser/window",
			Validate: func(r *gateway.Request) error {
				var in struct {
					Open *bool `json:"open"`
				}
				if err := r.Decode(&in); err != nil {
					return err
				}
				if in.Open == nil {
					return gateway.BadRequest("open (true or false) is required")
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				w, ok := b.(browser.Windower)
				if !ok {
					return nil, gateway.Conflict("this browser cannot open a window")
				}
				var in struct {
					Open bool `json:"open"`
				}
				_ = r.Decode(&in)
				if in.Open && !Local(r) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "the window opens on the computer running Crewbase; open it from there"}
				}
				if err := w.SetWindow(id, Caller(r), in.Open); err != nil {
					return nil, apiErr(err)
				}
				return b.State(id), nil
			}})
		// Seamlessly hand off an active Built-in Browser session / waiting takeover
		// to a real desktop Chrome window (for Google/Apple/SSO OAuth sign-in).
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/browser/handoff-chrome",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				if !Local(r) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "Chrome handoff is only available on the local desktop computer"}
				}
				ch, ok := b.(browser.ChromeHandoffer)
				if !ok || !ch.ChromeAvailable() {
					return nil, gateway.Conflict("local Chrome/Chromium is not available")
				}
				var in struct {
					URL string `json:"url"`
				}
				_ = r.Decode(&in)
				if err := ch.HandoffToChrome(ctx, id, Caller(r), strings.TrimSpace(in.URL)); err != nil {
					return nil, apiErr(err)
				}
				st := b.State(id)
				return struct {
					browser.State
					Mine            bool `json:"mine"`
					WindowHere      bool `json:"windowHere"`
					ChromeAvailable bool `json:"chromeAvailable"`
				}{st, st.TakenOverBy != "" && st.TakenOverBy == Caller(r), true, true}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/browser/screenshot",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				a, err := agentFor(id)
				if err != nil {
					return nil, err
				}
				st := b.State(id)
				switch {
				case st.TakenOverBy != "" && st.TakenOverBy != Caller(r):
					return nil, apiErr(browser.ErrNotController)
				case st.TakenOverBy == "":
					// Without a takeover, only while the agent is not working.
					if a == nil {
						return nil, gateway.Conflict("take over the browser first")
					}
					if s, _ := a.Status(); s == agent.StatusRunning {
						return nil, gateway.Conflict("the agent is using the browser; take over first")
					}
				}
				img, err := b.Screenshot(id)
				if err != nil {
					return nil, apiErr(err)
				}
				out := Screenshot{Mime: "image/png", URL: st.URL, Title: st.Title}
				if cfg, err := png.DecodeConfig(bytes.NewReader(img)); err == nil {
					out.Width, out.Height = cfg.Width, cfg.Height
				}
				// ?raw=1: the PNG itself (a third smaller than base64 JSON);
				// size and URL travel in headers (title is not ASCII-safe).
				if r.HTTP.URL.Query().Get("raw") == "1" {
					return &gateway.Blob{Name: "screen.png", Mime: "image/png", Data: img, NoStore: true, Meta: map[string]string{
						"Width": strconv.Itoa(out.Width), "Height": strconv.Itoa(out.Height), "Url": url.PathEscape(st.URL),
					}}, nil
				}
				out.Data = base64.StdEncoding.EncodeToString(img)
				return out, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/browser/input",
			Validate: func(r *gateway.Request) error {
				var in browser.Input
				if err := r.Decode(&in); err != nil {
					return err
				}
				switch in.Type {
				case browser.InputClick, browser.InputScroll:
				case browser.InputKey:
					if in.Text == "" {
						return gateway.BadRequest("key input needs text")
					}
				case browser.InputNavigate:
					if in.URL == "" {
						return gateway.BadRequest("navigate input needs url")
					}
				default:
					return gateway.BadRequest("type must be click, key, navigate or scroll")
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				var in browser.Input
				_ = r.Decode(&in)
				if err := b.Input(id, Caller(r), in); err != nil {
					return nil, apiErr(err)
				}
				return nil, nil
			}})

		// ---- Browser 2.0 settings, actuation rules, tabs & step timeline
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/browser/settings", Devices: mobile,
			Handle: func(_ context.Context, _ *gateway.Request) (any, error) {
				engine := "chrome"
				avail := []string{"chrome"}
				profileMode := "per-agent"
				sideOpen := false
				if ec, ok := b.(browser.EngineController); ok {
					engine = ec.Engine()
					avail = ec.AvailableEngines()
					profileMode = ec.ProfileMode()
					sideOpen = ec.SidePanelOpen()
				}
				rules := RulesConfig{Mode: "open", ExecuteRules: []DomainRule{}, DownloadRules: []DomainRule{}}
				if rs, ok := kernel.Lookup[*rulesStore](c, RulesServiceKey); ok {
					rules = rs.Get()
				}
				return map[string]any{
					"engine":           engine,
					"availableEngines": avail,
					"profileMode":      profileMode,
					"sidePanelOpen":    sideOpen,
					"rules":            rules,
				}, nil
			}})
		g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/browser/settings",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var in struct {
					Engine        string       `json:"engine,omitempty"`
					ProfileMode   string       `json:"profileMode,omitempty"`
					SidePanelOpen *bool        `json:"sidePanelOpen,omitempty"`
					Rules         *RulesConfig `json:"rules,omitempty"`
				}
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				if ec, ok := b.(browser.EngineController); ok {
					if in.Engine != "" {
						if err := ec.SetEngine(in.Engine); err != nil {
							return nil, gateway.BadRequest("%v", err)
						}
					}
					if in.ProfileMode != "" {
						if err := ec.SetProfileMode(in.ProfileMode); err != nil {
							return nil, gateway.BadRequest("%v", err)
						}
					}
					if in.SidePanelOpen != nil {
						ec.SetSidePanelOpen(*in.SidePanelOpen)
					}
				}
				if in.Rules != nil {
					if rs, ok := kernel.Lookup[*rulesStore](c, RulesServiceKey); ok {
						if err := rs.Set(*in.Rules); err != nil {
							return nil, gateway.BadRequest("%v", err)
						}
					}
				}
				return map[string]any{"ok": true}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/browser/open",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if !Local(r) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "built-in browser open is only available on the local desktop computer"}
				}
				var in struct {
					URL string `json:"url"`
				}
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				ec, ok := b.(browser.EngineController)
				if !ok {
					return nil, gateway.Conflict("built-in browser side panel is only available in the desktop app")
				}
				if err := ec.OpenUserTab(strings.TrimSpace(in.URL)); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]any{"ok": true}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/browser/clear-history",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if !Local(r) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "clearing browser history is only available on the local desktop computer"}
				}
				ec, ok := b.(browser.EngineController)
				if !ok {
					return nil, gateway.Conflict("built-in browser is not active")
				}
				if err := ec.ClearHistory(); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]any{"ok": true}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/browser/tabs", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				tabs := []browser.TabInfo{}
				if tb, ok := b.(browser.TabbedBrowser); ok {
					tabs = tb.Tabs(id)
				}
				return map[string]any{"tabs": tabs}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/browser/timeline", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				steps := []StepRecord{}
				if ts, ok := kernel.Lookup[*timelineStore](c, TimelineServiceKey); ok {
					steps = ts.List(id)
				}
				return map[string]any{"steps": steps}, nil
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/agents/{id}/browser/timeline",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				if ts, ok := kernel.Lookup[*timelineStore](c, TimelineServiceKey); ok {
					ts.Clear(id)
				}
				return map[string]any{"ok": true}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/browser/timeline/{stepId}/frame", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				if _, err := agentFor(id); err != nil {
					return nil, err
				}
				ts, ok := kernel.Lookup[*timelineStore](c, TimelineServiceKey)
				if !ok {
					return nil, gateway.NotFound()
				}
				data, mime, ok := ts.Frame(id, r.Params["stepId"])
				if !ok {
					return nil, gateway.NotFound()
				}
				return &gateway.Blob{Name: r.Params["stepId"] + ".png", Mime: mime, Data: data, NoStore: true}, nil
			}})

		// ---- 30fps Live Screencast + Low-Latency Input WebSocket
		// Path: /ws/browser-stream?agent=<agentID>&token=<tok>
		g.Mount(c, "/ws/browser-stream", &browserStreamHandler{g: g, b: b, agentFor: agentFor})

		browser.Changed.Listen(c, func(st browser.State) { g.Hub().Publish("browser.state", st) })
		return nil
	},
})

// browserStreamHandler is a pointer-typed http.Handler (comparable for
// Gateway.Mount cleanup) serving live 15-30fps Screencast frames and
// low-latency takeover inputs over a single WebSocket.
type browserStreamHandler struct {
	g        *gateway.Gateway
	b        browser.Browser
	agentFor func(id string) (*agent.Agent, error)
}

func (h *browserStreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
	// the same people the screenshot route serves (desktop tier, through
	// the guard), and only while they still may
	auth, err := h.g.AuthorizeMount(r, "/api/agents/{id}/browser/screenshot", http.MethodGet, map[string]string{"id": agentID})
	if err != nil {
		gateway.WriteMountError(w, err)
		return
	}
	if agentID == "" {
		http.Error(w, "missing agent query param", http.StatusBadRequest)
		return
	}
	a, err := h.agentFor(agentID)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	callerID := Caller(auth.Request)
	// Frames are the screenshot route's: for whoever took over, or for
	// anyone while no one has and the agent is not working.
	mayWatch := func() bool {
		st := h.b.State(agentID)
		if st.TakenOverBy != "" {
			return st.TakenOverBy == callerID
		}
		if a == nil {
			return false
		}
		s, _ := a.Status()
		return s != agent.StatusRunning
	}
	if !mayWatch() {
		http.Error(w, "take over the browser first", http.StatusConflict)
		return
	}

	conn, err := gateway.AcceptWS(w, r, h.g.WSOrigins()...)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	baseCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ctx := auth.Hold(baseCtx)

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		payload, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 3*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, payload)
	}

	writeError := func(code, msg string) {
		_ = writeJSON(map[string]any{
			"type":    "error",
			"code":    code,
			"message": msg,
		})
	}

	// Reader goroutine: accepts low-latency human takeover inputs only when
	// the caller has write permission on the agent AND holds the active takeover.
	go func() {
		defer cancel()
		for {
			_, msg, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var in browser.Input
			if json.Unmarshal(msg, &in) != nil || in.Type == "" {
				continue
			}
			if _, err := h.g.AuthorizeMount(r.WithContext(ctx), "/api/agents/{id}/browser/input", http.MethodPost, map[string]string{"id": agentID}); err != nil {
				writeError("forbidden", "write access required to control the browser")
				continue
			}
			st := h.b.State(agentID)
			if st.TakenOverBy == "" {
				writeError("conflict", "take over the browser first")
				continue
			}
			if st.TakenOverBy != callerID {
				writeError("forbidden", "the browser is controlled by someone else")
				continue
			}
			switch in.Type {
			case browser.InputClick, browser.InputScroll:
			case browser.InputKey:
				if in.Text == "" {
					continue
				}
			case browser.InputNavigate:
				if in.URL == "" {
					continue
				}
			default:
				continue
			}
			if err := h.b.Input(agentID, callerID, in); err != nil {
				writeError("error", err.Error())
			}
		}
	}()

	writeFrame := func(f browser.ScreencastFrame) error {
		return writeJSON(map[string]any{
			"type":   "frame",
			"mime":   f.Mime,
			"data":   base64.StdEncoding.EncodeToString(f.Data),
			"width":  f.Width,
			"height": f.Height,
			"url":    f.URL,
			"title":  f.Title,
			"seq":    f.Seq,
		})
	}

	// Prefer native CDP Screencast (15-30fps JPEG push), fallback to fast 160ms capture loop.
	if sc, ok := h.b.(browser.Screencaster); ok {
		if ch, err := sc.SubscribeScreencast(ctx, agentID); err == nil {
			for {
				select {
				case <-ctx.Done():
					return
				case f, ok := <-ch:
					if !ok || !mayWatch() {
						return
					}
					if err := writeFrame(f); err != nil {
						return
					}
				}
			}
		}
	}

	ticker := time.NewTicker(160 * time.Millisecond)
	defer ticker.Stop()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !mayWatch() {
				return
			}
			st := h.b.State(agentID)
			img, err := h.b.Screenshot(agentID)
			if err != nil || len(img) == 0 {
				continue
			}
			seq++
			wPx, hPx := 0, 0
			if cfg, err := png.DecodeConfig(bytes.NewReader(img)); err == nil {
				wPx, hPx = cfg.Width, cfg.Height
			}
			if err := writeFrame(browser.ScreencastFrame{
				Data: img, Mime: "image/png", Width: wPx, Height: hPx, URL: st.URL, Title: st.Title, Seq: seq,
			}); err != nil {
				return
			}
		}
	}
}
