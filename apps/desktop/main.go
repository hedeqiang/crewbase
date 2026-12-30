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
	"context"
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
	appName        = "Crewbase"
	devVersion     = "0.1.0-dev"
	minWindowWidth = 820
	// titleBarHeight is the web UI's draggable title strip (docs/03).
	titleBarHeight = 44
)

type shell struct {
	machineCtx     context.Context
	machineWindows map[Machine]*mygo.Window // UI thread only
	studio         *studioWindow            // UI thread only, separate from the workbench
	ball           *studioBall              // UI thread only, non-activating desktop panel
	panelTerm      *ui.Signal[*panelTerminal]
	documentWindow *mygo.Window // UI thread only, modal to the workbench
	prefs          *prefs
	upd            *updates

	mu      sync.Mutex
	d       *daemon
	win     *mygo.Window
	appView *mygo.WebView
	browser *dualBrowser
	side    *builtinBrowser // always available even in attach mode
	tray    *mygo.Tray
	needs   []need // immutable snapshot, replaced by watchNeeds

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
	if mygo.App.Version() == "" { // go run / go build: no mygo.json linked in
		mygo.App.SetName(appName)
		mygo.App.SetVersion(devVersion)
	}
	// Cover failures before App.Run too. A second launch returning above
	// must never count as a failed first start of an update.
	mygo.Updater.JudgeStart()
	// Opened from Finder or the Dock, the app has the system's minimal PATH;
	// take the login shell's so Claude Code, Codex, Gemini CLI, npx… are
	// found (by the host in this process and everything it starts).
	loginpath.Fix()
	// the in-process host (and its API) report the app's version
	kernel.Version = mygo.App.Version()
	mygo.App.SetLanguages(mygoLang())
	setupLogging()
	ctx, stopMachines := context.WithCancel(context.Background())
	s := &shell{machineCtx: ctx, prefs: loadPrefs(), hidden: mygo.App.WasOpenedAtLogin()}
	// Signed updates from the GitHub releases (mygo.json updates), checked,
	// downloaded and staged in place, shown in the window (updates.go);
	// builds that cannot update themselves (go run, package managers)
	// never check.
	s.upd = newUpdates(mygoUpdateDeps(func() {
		s.updateInstalled.Store(true)
		// "检查更新…" becomes "重启以完成更新"
		mygo.App.SetMenu(s.menuBar())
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
		// The studio panel may be the only visible window.
		win := s.window()
		if !hasVisibleWindows || (win != nil && (!win.IsVisible() || win.IsMinimized())) {
			s.showWindow()
		}
	})
	mygo.App.OnBeforeQuit(s.beforeQuit)
	mygo.App.OnQuitCanceled(func() { s.quitting.Store(false) })
	mygo.App.OnQuit(func() {
		stopMachines()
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
		ToolTip:        appName,
		Menu:           s.trayMenu(mygo.App.OpenAtLogin()),
	})
	if err != nil {
		slog.Warn("desktop: tray", "err", err) // e.g. Linux without AppIndicator
	} else {
		tray.OnMenuWillOpen(func() {
			tray.SetMenu(s.trayMenu(mygo.App.OpenAtLogin()))
		})
		tray.SetAccessibilityLabel(appName)
		s.mu.Lock()
		s.tray = tray
		s.mu.Unlock()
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

// The child WebView does not inherit the native window's title bar. Send
// only effective inset changes and replay them once for each new document.
var titleBarEvent = mygo.NewEvent[ui.TitleBar]("crewbase:titlebar")

func watchTitleBar(bar ui.Reader[ui.TitleBar], panelOpen ui.Reader[bool], document ui.Reader[int], send func(ui.TitleBar)) {
	type state struct {
		document int
		bar      ui.TitleBar
	}
	ui.Watch(func() state {
		tb := bar.Get()
		if panelOpen.Get() {
			tb.Right = 0 // the browser owns the top-right window controls
		}
		if tb.Height == 0 && (tb.Left > 0 || tb.Right > 0) {
			tb.Height = titleBarHeight
		}
		return state{document.Get(), tb}
	}, func(now, _ state) {
		if now.document != 0 {
			send(now.bar)
		}
	})
}

// WebView2's browser process is shared. Each affected page must ask MyGo
// to recreate its own view. Only opt our local app pages into automatic
// recovery, never replay a browsing or sign-in page.
func (s *shell) recoverAppPage(win *mygo.Window, page *mygo.Page) {
	page.OnRenderProcessGone(reloadOnBrowserExit(time.Now, func() {
		if !s.quitting.Load() && !win.IsDestroyed() {
			page.Reload()
		}
	}))
}

func reloadOnBrowserExit(now func() time.Time, reload func()) func(string) {
	var last time.Time // per page, on the UI thread
	return func(reason string) {
		if reason != "browser-exited" {
			return
		}
		t := now()
		if !last.IsZero() && t.Sub(last) < 30*time.Second {
			slog.Warn("desktop: WebView2 exited repeatedly, stopping automatic reload")
			return
		}
		last = t
		reload()
	}
}

// newWindow runs on the main thread, so its listeners are in place before
// the page can be ready. The window uses MyGo 1.0's native Content layout so
// Crewbase's main React WebView and the collapsible native Built-in Browser
// side panel share one window.
func (s *shell) newWindow() {
	d := s.daemon()
	origin := d.baseURL()
	sb := s.sideBrowser()
	appSig := ui.NewSignal[*mygo.WebView](nil)
	document := ui.NewSignal(0)
	s.panelTerm = ui.NewSignal[*panelTerminal](nil)

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           appName,
		Width:           1200,
		Height:          780,
		MinWidth:        minWindowWidth,
		MinHeight:       560,
		StateKey:        "main",
		Hidden:          true,
		TitleBarStyle:   mygo.TitleBarHidden,
		TitleBarHeight:  titleBarHeight,
		BackgroundColor: "light-dark(#F5F5F6, #1A1A1A)",
		Content: ui.View(func() {
			watchTitleBar(ui.Current().TitleBar(), sb.panelOpen, document, func(tb ui.TitleBar) {
				if v := appSig.Peek(); v != nil {
					_ = titleBarEvent.EmitPage(v.Page(), tb)
				}
			})
			sb.workspaceView(func() {
				ui.Dynamic(func() {
					if v := appSig.Get(); v != nil {
						ui.WebView(v).Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
							panelTerminalView(s.panelTerm)
						})
					}
				})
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
			// WebKit chooses this at creation. Keep its power-saving default
			// on battery and for the browser's potentially numerous tabs.
			HighRefreshRate: !mygo.Power.IsOnBattery(),
			// Scrolling past a wide table must not leave the current page.
			// Explicit Back/Forward actions still use the web UI's history.
			SwipeNavigation: false,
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

	// A login launch can remain in the tray indefinitely. Only consume the
	// one-shot rollback notice when the workbench is actually visible.
	win.OnShow(sync.OnceFunc(func() { go showRollbackNotice(win) }))
	win.OnReadyToShow(func() {
		if !s.hidden {
			win.Show()
		}
	})
	win.OnClosed(func() {
		if s.studio != nil {
			s.studio.win.Destroy()
		}
	})
	win.OnClose(func(e *mygo.CloseEvent) {
		if e.Quitting || !s.prefs.keepRunning() {
			return // closes; OnWindowAllClosed quits when keepRunning is off
		}
		e.PreventDefault()
		win.Hide()
	})
	page := av.Page()
	s.recoverAppPage(win, page)
	page.OnDOMReady(func() {
		win.Update(func() { document.Set(document.Peek() + 1) })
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
	// Resolve a pending edit before hiding the window or stopping its host.
	if win := s.documentWindow; win != nil && !e.SessionEnding {
		win.Close()
		if !win.IsDestroyed() {
			e.PreventDefault()
			return
		}
	}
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
