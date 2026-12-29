package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/egoist/mygo"
)

// The workbench owns the daemon connection, the current team and all drafts.
// The studio gets a small scene projection, never a second workbench or token.
type studioRequest struct {
	Action  string `json:"action"`
	Session string `json:"session,omitempty"`
	Text    string `json:"text,omitempty"`
}

type studioState struct {
	Pinned    bool   `json:"pinned"`
	View      string `json:"view"`
	Suspended bool   `json:"suspended"`
}

type studioPrefs struct {
	Bounds mygo.Rectangle `json:"Full"`
	Pinned bool
	View   string
}

type studioWindow struct {
	win      *mygo.Window
	settings studioPrefs
	timer    *time.Timer
}

var (
	studioRequestEvent = mygo.NewEvent[studioRequest]("crewbase:studio-request")
	studioStateEvent   = mygo.NewEvent[studioState]("crewbase:studio-state")
	studioSceneEvent   = mygo.NewEvent[string]("crewbase:studio-scene")
)

func studioPreload(origin string) string {
	o, _ := json.Marshal(origin)
	return `(() => {
  if (window.top !== window || location.origin !== ` + string(o) + ` || !window.mygo) return;
  Object.defineProperty(window, "crewbaseStudio", {value: Object.freeze({
    command: (action, session = "", text = "") => window.mygo.call("Desktop.StudioCommand", action, session, text),
    onState: fn => window.mygo.on("` + studioStateEvent.Name() + `", fn),
    onScene: fn => window.mygo.on("` + studioSceneEvent.Name() + `", data => fn(JSON.parse(data))),
  })});
})();`
}

const (
	studioMinWidth  = 790
	studioMinHeight = 550
)

// Keep the whole title bar reachable after a monitor is unplugged, including
// when the remaining display sits to the left of the primary display.
func fitStudio(saved, area mygo.Rectangle) mygo.Rectangle {
	if saved.Width <= 0 || saved.Height <= 0 {
		saved.Width, saved.Height = 1140, 760
		saved.X, saved.Y = area.X+(area.Width-saved.Width)/2, area.Y+(area.Height-saved.Height)/2
	}
	saved.Width = min(area.Width, max(studioMinWidth, saved.Width))
	saved.Height = min(area.Height, max(studioMinHeight, saved.Height))
	saved.X = min(area.X+area.Width-saved.Width, max(area.X, saved.X))
	saved.Y = min(area.Y+area.Height-saved.Height, max(area.Y, saved.Y))
	return saved
}

func (p studioPrefs) placement(anchor mygo.Rectangle) mygo.Rectangle {
	if p.Bounds.Width > 0 && p.Bounds.Height > 0 {
		anchor = p.Bounds
	}
	return fitStudio(p.Bounds, ballWorkArea(mygo.Screen.DisplayMatching(anchor)))
}

func (s *shell) studioRequest(r studioRequest) {
	if p := s.mainPage(); p != nil && !s.quitting.Load() {
		_ = studioRequestEvent.EmitPage(p, r)
	}
}

func (s *shell) openStudio() {
	parent := s.window()
	if parent == nil || parent.IsDestroyed() || s.quitting.Load() {
		return
	}
	if st := s.studio; st != nil && !st.win.IsDestroyed() {
		if st.win.IsMinimized() {
			st.win.Restore()
		}
		st.win.Show()
		st.win.Focus()
		mygo.App.Focus()
		return
	}
	s.prefs.mu.Lock()
	cfg := s.prefs.Studio
	s.prefs.mu.Unlock()
	r := cfg.placement(parent.Bounds())
	origin := s.daemon().baseURL()
	addr := origin + "/?studio=1"
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: tr("studioTitle"), URL: addr,
		Position: &mygo.Point{X: r.X, Y: r.Y}, Width: r.Width, Height: r.Height,
		MinWidth: studioMinWidth, MinHeight: studioMinHeight, Hidden: true, AlwaysOnTop: cfg.Pinned,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: titleBarHeight,
		BackgroundColor: "#dee9e8",
		Page:            mygo.PageOptions{TrustedOrigins: []string{origin}, PreloadScript: studioPreload(origin), SwipeNavigation: false},
	})
	st := &studioWindow{win: win, settings: cfg}
	s.studio = st
	page := win.Page()
	s.recoverAppPage(win, page)
	page.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != addr {
			e.PreventDefault()
		}
	})
	win.OnReadyToShow(func() {
		if s.studio == st && !s.quitting.Load() {
			win.Show()
			win.Focus()
			mygo.App.Focus()
		}
	})
	remember := func() {
		if win.IsDestroyed() || win.IsMinimized() || win.IsMaximized() || win.IsFullScreen() {
			return
		}
		st.settings.Bounds = win.Bounds()
		st.saveSoon(s)
	}
	win.OnMove(remember)
	win.OnResize(remember)
	changed := func() {
		if !win.IsDestroyed() {
			_ = studioStateEvent.EmitPage(page, st.state())
		}
	}
	win.OnMinimize(changed)
	win.OnRestore(changed)
	off := mygo.Screen.OnDisplaysChanged(func() {
		if !win.IsDestroyed() && !win.IsFullScreen() && !win.IsMaximized() && !win.IsMinimized() {
			win.SetBounds(st.settings.placement(win.Bounds()))
		}
	})
	win.OnClosed(func() {
		off()
		if st.timer != nil {
			st.timer.Stop()
		}
		if s.studio == st {
			s.studio = nil
			st.save(s)
			s.studioRequest(studioRequest{Action: "closed"})
		}
	})
}

func (st *studioWindow) state() studioState {
	return studioState{Pinned: st.settings.Pinned, View: st.settings.View, Suspended: st.win.IsMinimized()}
}

func (st *studioWindow) save(s *shell) {
	s.prefs.change(func() { s.prefs.Studio = st.settings })
}

func (st *studioWindow) saveSoon(s *shell) {
	if st.timer != nil {
		st.timer.Stop()
	}
	st.timer = time.AfterFunc(400*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if s.studio == st {
				st.save(s)
			}
		})
	})
}

// OpenStudio and the scene publisher are only callable from the workbench.
func (d Desktop) OpenStudio(ctx context.Context) error {
	if _, err := d.workspaceParent(ctx); err != nil {
		return err
	}
	mygo.RunOnMain(d.s.openStudio)
	return nil
}

func (d Desktop) StudioActive(ctx context.Context) bool {
	if _, err := d.workspaceParent(ctx); err != nil {
		return false
	}
	var active bool
	mygo.RunOnMain(func() { active = d.s.studio != nil })
	return active
}

func (d Desktop) StudioScene(ctx context.Context, data string) error {
	if _, err := d.workspaceParent(ctx); err != nil {
		return err
	}
	mygo.RunOnMain(func() {
		if st := d.s.studio; st != nil && !st.win.IsDestroyed() {
			_ = studioSceneEvent.EmitPage(st.win.Page(), data)
		}
	})
	return nil
}

func (d Desktop) StudioCommand(ctx context.Context, action, session, text string) (studioState, error) {
	var out studioState
	var err error
	mygo.RunOnMain(func() {
		s := d.s
		st := s.studio
		if st == nil || s.quitting.Load() || mygo.CallerWindow(ctx) != st.win || mygo.CallerPage(ctx) != st.win.Page() || st.win.IsDestroyed() {
			err = errors.New("studio window unavailable")
			return
		}
		switch action {
		case "ready":
			s.studioRequest(studioRequest{Action: "ready"})
		case "open", "draft", "create":
			s.showWindow()
			s.studioRequest(studioRequest{Action: action, Session: session, Text: text})
		case "pin":
			st.settings.Pinned = !st.settings.Pinned
			st.win.SetAlwaysOnTop(st.settings.Pinned)
			st.saveSoon(s)
		case "view":
			if len(text) <= 20 && text != st.settings.View {
				st.settings.View = text
				st.saveSoon(s)
			}
		default:
			err = errors.New("unknown studio action")
		}
		out = st.state()
	})
	return out, err
}
