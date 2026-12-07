// Command desktop is Crewbase.app, the desktop shell built with MyGo
// (github.com/egoist/mygo; pure Go, no cgo): a window on the daemon's web
// UI, a menu bar (tray) icon with what needs you, native notifications and
// the Dock badge.
//
// The shell attaches to a crewd already running on 127.0.0.1:7788 that
// accepts the token in ${CREWBASE_HOME:-~/.crewbase}/token; otherwise it
// runs the host in this process (profile "desktop"). Closing the window
// hides it and agents keep working; quitting (menu, tray, ⌘Q) closes the
// in-process host, which kills subprocess trees. See docs/desktop.md.
//
//	go run ./apps/desktop            # development
//	make desktop                     # Crewbase.app + .dmg in apps/desktop/build
package main

//go:generate go run ./internal/icongen -web ../web/public

import (
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/internal/loginpath"
	"github.com/hedeqiang/crewbase/kernel"
	// The UI is written in Chinese: MyGo's own menus, dialogs and roles
	// follow it (App.SetLanguages below).
	_ "github.com/egoist/mygo/locales/zh-Hans"
)

//go:embed assets/tray.png
var trayIcon []byte

const (
	appName    = "Crewbase"
	devVersion = "0.1.0-dev"
	// titleBarHeight is the web UI's draggable title strip (docs/03).
	titleBarHeight = 44
	// The traffic lights are 14 pt tall: their top at (44-14)/2 centres them.
	trafficLightX, trafficLightY = 16, 15
)

type shell struct {
	prefs *prefs
	upd   *updates

	mu      sync.Mutex
	d       *daemon
	win     *mygo.Window
	appView *mygo.WebView
	browser *dualBrowser
	side    *builtinBrowser // always available even in attach mode
	tray    *mygo.Tray
	needs   []need
	pending int // len(needs), for the badge

	webBadge atomic.Int64 // window.crewbaseDesktop.setBadge
	cu       *computerUI  // computer-use indicator, border and hotkey
	// updateInstalled: an update is staged; relaunching: RestartToUpdate
	// is stopping the host off the main thread before calling App.Relaunch.
	updateInstalled atomic.Bool
	relaunching     atomic.Bool
	quitting        atomic.Bool // a quit started (OnBeforeQuit)
	hidden          bool        // opened at login: stay hidden until asked
}

func main() {
	// A second launch hands its arguments to the first and exits; the first
	// shows its window (OnSecondInstance).
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	// Opened from Finder or the Dock, the app has the system's minimal PATH;
	// take the login shell's so Claude Code, Codex, Gemini CLI, npx… are
	// found (by the host in this process and everything it starts).
	loginpath.Fix()
	if mygo.App.Version() == "" { // go run / go build: no mygo.json linked in
		mygo.App.SetName(appName)
		mygo.App.SetVersion(devVersion)
	}
	// the in-process host (and its API) report the app's version
	kernel.Version = mygo.App.Version()
	mygo.App.SetLanguages(mygoLang())
	setupLogging()
	s := &shell{prefs: loadPrefs(), hidden: mygo.App.WasOpenedAtLogin()}
	// Signed updates from the GitHub releases (mygo.json updates), checked,
	// downloaded and staged in place, shown in the window (updates.go);
	// builds that cannot update themselves (go run, package managers)
	// never check.
	s.upd = newUpdates(mygoUpdateDeps(func() {
		s.updateInstalled.Store(true)
		// "检查更新…" becomes "重启以完成更新"
		mygo.App.SetMenu(s.menuBar())
		s.updateTray()
	}, s.relaunchForUpdate), s.prefs)
	mygo.Bind(Desktop{s})
	mygo.App.SetMenu(s.menuBar())
	s.setDockMenu()

	mygo.App.OnSecondInstance(func([]string, string) {
		slog.Info("desktop: second launch; showing the window")
		s.showWindow()
	})
	// A listener here keeps the app running when the window closes; the
	// window normally hides instead of closing (see newWindow).
	mygo.App.OnWindowAllClosed(func() {
		if !s.prefs.keepRunning() {
			mygo.App.Quit()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) { // Dock icon click
		if !hasVisibleWindows {
			s.showWindow()
		}
	})
	mygo.App.OnBeforeQuit(s.beforeQuit)
	mygo.App.OnQuitCanceled(func() { s.quitting.Store(false) })
	mygo.App.OnQuit(func() {
		s.upd.stop()
		// Last resort (e.g. a second Ctrl+C that bypassed beforeQuit): never
		// leave agents running, and never block OnQuit if beforeQuit or
		// relaunchForUpdate already initiated shutdown (or timed out).
		if d := s.daemon(); d != nil && !d.attached() && d.stopping.CompareAndSwap(false, true) {
			d.closeHostWithin(3 * time.Second)
		}
	})
	mygo.App.WhenReady(s.ready)
	if err := mygo.App.Run(); err != nil {
		slog.Error("desktop: run", "err", err)
		os.Exit(1)
	}
}

func setupLogging() {
	var w io.Writer = os.Stderr
	if dir, err := mygo.App.Path(mygo.PathLogs); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, "desktop.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			w = io.MultiWriter(os.Stderr, f)
		}
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})))
	slog.Info("desktop: starting", "version", mygo.App.Version(), "pid", os.Getpid())
}

func (s *shell) daemon() *daemon {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d
}

func (s *shell) window() *mygo.Window {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.win
}

func (s *shell) mainPage() *mygo.Page {
	s.mu.Lock()
	av := s.appView
	w := s.win
	s.mu.Unlock()
	if av != nil {
		return av.Page()
	}
	if w != nil {
		return w.Page()
	}
	return nil
}

func (s *shell) sideBrowser() *builtinBrowser {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browser != nil {
		return s.browser.builtin
	}
	if s.side == nil {
		s.side = newBuiltinBrowser(s, nil, nil)
	}
	return s.side
}

// ready runs on the main thread once the app has launched.
func (s *shell) ready() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "crewbase",
		Icon:           trayIcon,
		IconIsTemplate: true,
		ToolTip:        "Crewbase",
	})
	if err != nil {
		slog.Warn("desktop: tray", "err", err) // e.g. Linux without AppIndicator
	} else {
		s.mu.Lock()
		s.tray = tray
		s.mu.Unlock()
		s.updateTray()
		go func() { // once the menu bar has laid the item out
			time.Sleep(2 * time.Second)
			slog.Info("desktop: tray ready", "bounds", tray.Bounds())
		}()
	}
	go s.upd.start()
	// Starting the host can take a moment (plugins, MCP connections): off
	// the main thread, which keeps drawing the menu bar and the Dock.
	go s.boot()
}

func (s *shell) boot() {
	d, err := startDaemon(s)
	if err == nil {
		proxyDaemon.Store(d) // updates follow its proxy setting (proxy.go)
	}
	if err != nil {
		slog.Error("desktop: daemon", "err", err)
		_, _ = mygo.Dialog.Message(mygo.MessageOptions{
			Type:    mygo.MessageError,
			Message: "Crewbase 无法启动",
			Detail:  err.Error(),
		})
		mygo.App.Quit()
		return
	}
	s.mu.Lock()
	s.d = d
	s.mu.Unlock()
	mygo.RunOnMain(s.newWindow)
	go s.watchNeeds(d)
	go s.showNotifications(d)
	s.watchComputer(d)
}

// newWindow runs on the main thread, so its listeners are in place before
// the page can be ready. The window uses MyGo 1.0's native Content layout so
// Crewbase's main React WebView and the collapsible native Built-in Browser
// side panel live seamlessly in one 60fps window with zero Chrome setup.
func (s *shell) newWindow() {
	d := s.daemon()
	origin := d.baseURL()
	sb := s.sideBrowser()
	appSig := ui.NewSignalFunc[*mygo.WebView](nil, func(a, b *mygo.WebView) bool { return a == b })
	var (
		tbMu      sync.Mutex
		haveTB    bool
		lastTB    ui.TitleBar
		lastRight float32
	)
	applyInsets := func(pg *mygo.Page, tb ui.TitleBar, right float32) {
		if pg == nil {
			return
		}
		h := tb.Height
		if h == 0 && (tb.Left > 0 || right > 0) {
			h = titleBarHeight
		}
		js := fmt.Sprintf(
			`(() => { const s = document.documentElement.style; s.setProperty("--mygo-titlebar-height", "%.1fpx"); s.setProperty("--mygo-titlebar-inset-left", "%.1fpx"); s.setProperty("--mygo-titlebar-inset-right", "%.1fpx"); s.setProperty("--mygo-titlebar-controls-bottom", "%.1fpx"); })()`,
			h, tb.Left, right, tb.Bottom,
		)
		go func() { _, _ = pg.Eval(js) }()
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:                appName,
		Width:                1200,
		Height:               780,
		MinWidth:             820,
		MinHeight:            560,
		StateKey:             "main",
		Hidden:               true,
		TitleBarStyle:        mygo.TitleBarHidden,
		TitleBarHeight:       titleBarHeight,
		TrafficLightPosition: &mygo.Point{X: trafficLightX, Y: trafficLightY},
		BackgroundColor:      "light-dark(#F5F5F6, #1A1A1A)",
		Content: ui.View(func() {
			tbSig := ui.Current().TitleBar()
			// MyGo's child webviews (win.NewWebView) do not receive the host
			// window's title-bar insets automatically, so forward the live
			// safe area (macOS traffic lights, fullscreen zeroing, Windows /
			// Linux caption buttons) into the main React page.
			ui.Effect(func() {
				tb := tbSig.Get()
				open := sb.panelOpen.Get()
				v := appSig.Get()
				right := tb.Right
				if open {
					right = 0 // side browser owns the top-right window controls
				}
				tbMu.Lock()
				if tb != (ui.TitleBar{}) {
					haveTB = true
				}
				shouldApply := haveTB
				lastTB = tb
				lastRight = right
				tbMu.Unlock()
				if v != nil && shouldApply {
					applyInsets(v.Page(), tb, right)
				}
			})
			appPane := func() {
				ui.Dynamic(func() {
					if v := appSig.Get(); v != nil {
						ui.WebView(v).Style(style.Width(style.Fill), style.Height(style.Fill))
					}
				})
			}
			ui.Show(sb.panelOpen, func() {
				ui.Split(sb.panelWidth, appPane, sb.sideBrowserView).
					Second().
					Limits(ui.SplitLimits{FirstMin: 480, SecondMin: 360}).
					Reset(520).
					Style(style.Width(style.Fill), style.Height(style.Fill))
			}, func() {
				appPane()
			})
		}),
	})
	av, err := win.NewWebView(mygo.WebViewOptions{
		URL: origin + "/?token=" + url.QueryEscape(d.token),
		Page: mygo.PageOptions{
			// The page is served by the daemon over loopback http, not from
			// mygo://: trust that origin so it may call the Desktop service.
			TrustedOrigins: []string{origin},
			PreloadScript:  preloadScript(origin, mygo.App.Version()),
			// SSE and timers keep running while the window is hidden.
			BackgroundThrottling: mygo.ThrottlingOff,
			// a trackpad (or Magic Mouse) swipe goes back and forward through
			// the places the web UI recorded (apps/web/src/router.ts)
			SwipeNavigation: true,
		},
	})
	if err != nil {
		slog.Error("desktop: create main webview", "err", err)
		mygo.App.Quit()
		return
	}
	appSig.Set(av)
	s.mu.Lock()
	s.win = win
	s.appView = av
	s.mu.Unlock()

	win.OnReadyToShow(func() {
		if !s.hidden {
			win.Show()
		}
	})
	win.OnClose(func(e *mygo.CloseEvent) {
		if s.quitting.Load() || !s.prefs.keepRunning() {
			return // closes; OnWindowAllClosed quits when keepRunning is off
		}
		e.PreventDefault()
		win.Hide()
	})
	page := av.Page()
	page.OnDidFinishLoad(func() {
		tbMu.Lock()
		ok, tb, right := haveTB, lastTB, lastRight
		tbMu.Unlock()
		if ok {
			applyInsets(page, tb, right)
		}
	})
	openLink := func(raw string) {
		u, err := url.Parse(raw)
		if err != nil {
			return
		}
		if u.Scheme == "mailto" || s.prefs.openLinksIn() == "external" {
			go mygo.Shell.OpenExternal(raw)
			return
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			go func() {
				if err := sb.OpenUserTab(raw); err != nil {
					_ = mygo.Shell.OpenExternal(raw)
				}
			}()
		}
	}
	// target=_blank and window.open: open in built-in side browser (or external per pref).
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		openLink(req.URL)
		return nil
	})
	// Links to other origins leave the app view (to built-in side browser or system browser);
	// the main app view stays on the daemon's UI.
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		u, err := url.Parse(e.URL)
		if err != nil {
			e.PreventDefault()
			return
		}
		if u.Scheme == "about" {
			return
		}
		if (u.Scheme == "http" || u.Scheme == "https") && u.Scheme+"://"+u.Host == origin {
			return
		}
		e.PreventDefault()
		openLink(e.URL)
	})
}

// showWindow brings the window back (Dock click, tray, second launch).
func (s *shell) showWindow() {
	s.hidden = false
	win := s.window()
	if win == nil {
		return // still starting; it shows when ready
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
	mygo.App.Focus()
}

// navigate shows the window and points the single-page app at a place by
// its hash, without reloading it; the web UI's router (apps/web/src/router.ts)
// opens it and records it, so back returns where the person was.
func (s *shell) navigate(hash string) {
	s.showWindow()
	win := s.window()
	if win == nil || hash == "" {
		return
	}
	go func() {
		pg := s.mainPage()
		if pg == nil {
			return
		}
		code := fmt.Sprintf("location.hash = %q; return true", hash)
		if _, err := pg.Eval(code); err != nil {
			slog.Warn("desktop: navigate", "hash", hash, "err", err)
		}
	}()
}

func (s *shell) openSession(id string) {
	if id == "" {
		s.navigate("")
		return
	}
	s.navigate("#/session/" + url.PathEscape(id))
}

func (s *shell) openSettings() { s.navigate("#/settings") }

// relaunchForUpdate stops the in-process host OFF the AppKit main thread
// before calling mygo.App.Relaunch(), so clicking "重启以完成更新" never
// freezes the UI or deadlocks OnQuit even if a plugin takes several seconds
// to tear down after long uptime.
func (s *shell) relaunchForUpdate() {
	if !s.relaunching.CompareAndSwap(false, true) {
		return
	}
	s.quitting.Store(true)
	if win := s.window(); win != nil {
		win.Hide()
	}
	go func() {
		s.upd.stop()
		if d := s.daemon(); d != nil && !d.attached() && d.stopping.CompareAndSwap(false, true) {
			d.closeHostWithin(5 * time.Second)
		}
		mygo.App.Relaunch()
	}()
}

// beforeQuit stops the in-process host before the app exits. Close kills
// the agents' subprocess trees, which may take a few seconds, so it runs
// off the main thread: the quit is held, the window hidden, and the app
// quits again once the host is down.
func (s *shell) beforeQuit(e *mygo.QuitEvent) {
	s.quitting.Store(true)
	d := s.daemon()
	if d == nil || d.attached() || !d.stopping.CompareAndSwap(false, true) {
		return // nothing to stop, or already stopping (e.g. relaunchForUpdate): let quit proceed
	}
	// OS logout/shutdown — or a direct quit after an update is staged —
	// must not defer the quit (preventing drops App.Relaunch), with a
	// strict bound. Normal "重启以完成更新" clicks already stop the host
	// off the main thread in relaunchForUpdate so stopping is already true.
	if e.SessionEnding || s.updateInstalled.Load() {
		if win := s.window(); win != nil {
			win.Hide()
		}
		d.closeHostWithin(5 * time.Second)
		return
	}
	e.PreventDefault()
	if win := s.window(); win != nil {
		win.Hide()
	}
	go func() {
		d.closeHostWithin(5 * time.Second)
		mygo.App.Quit()
	}()
}

func (s *shell) setDockMenu() {
	mygo.App.Dock.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: fmt.Sprintf(tr("open"), appName), Click: func(*mygo.MenuItem, *mygo.Window) { s.showWindow() }},
	}))
}

func getenv(k string) string { return os.Getenv(k) }
