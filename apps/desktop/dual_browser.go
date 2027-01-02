package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/browser/chrome"
)

// dualBrowser exposes both the MyGo 1.0 native Built-in Browser (zero Chrome
// setup, 60fps side panel) and the optional Chrome CDP engine behind a single
// `browser` service, switchable live in Settings › 浏览器.
type dualBrowser struct {
	s         *shell
	builtin   *builtinBrowser
	mu        sync.Mutex
	chrome    *chrome.Chrome
	chromeC   *kernel.Context
	handoffMu sync.Mutex
	handoffCh map[string]chan struct{}
}

func newDualBrowser(s *shell, c *kernel.Context, root string) *dualBrowser {
	emit := func(st browser.State) {
		browser.Changed.Emit(kernel.For(c.Host(), st.Agent), st)
	}
	db := &dualBrowser{
		s:         s,
		builtin:   newBuiltinBrowser(s, c.Host(), emit),
		chromeC:   c,
		handoffCh: map[string]chan struct{}{},
	}
	// Eagerly attach Chrome CDP only if an executable exists; missing Chrome
	// is never an error when the native built-in browser is available!
	if chrome.FindExecutable() != "" {
		profile := func(agentID string) (string, error) {
			if reg, ok := kernel.Lookup[*agent.Registry](c, agent.ServiceKey); ok {
				if a, ok := reg.Get(agentID); ok {
					return filepath.Join(a.Workspace(), "browser"), nil
				}
			}
			return filepath.Join(root, "browser", agentID), nil
		}
		if ch, err := chrome.New(chrome.Config{}, chrome.Options{
			Dispatcher: c.Host(),
			Profile:    profile,
			Changed:    emit,
		}); err == nil {
			db.chrome = ch
		} else {
			slog.Debug("desktop: chrome cdp engine unavailable; using builtin only", "err", err)
		}
	}
	db.builtin.setChromeHandoff(db.ChromeAvailable(), func(agentID, rawURL string) error {
		return db.HandoffToChrome(context.Background(), agentID, "user", rawURL)
	})
	c.Defer(func() {
		db.builtin.closeListeners()
		db.mu.Lock()
		ch := db.chrome
		db.chrome = nil
		db.mu.Unlock()
		if ch != nil {
			ch.Close()
		}
	})
	return db
}

func (d *dualBrowser) active() browser.Browser {
	if d.s.prefs.browserEngine() == "chrome" {
		d.mu.Lock()
		ch := d.chrome
		d.mu.Unlock()
		if ch != nil {
			return ch
		}
	}
	return d.builtin
}

// ---- browser.EngineController ----

func (d *dualBrowser) Engine() string {
	if d.active() == d.builtin {
		return "builtin"
	}
	return "chrome"
}

func (d *dualBrowser) AvailableEngines() []string {
	d.mu.Lock()
	hasChrome := d.chrome != nil
	d.mu.Unlock()
	if hasChrome {
		return []string{"builtin", "chrome"}
	}
	return []string{"builtin"}
}

func (d *dualBrowser) SetEngine(engine string) error {
	switch engine {
	case "builtin":
		d.s.prefs.setBrowserEngine("builtin")
		return nil
	case "chrome":
		d.mu.Lock()
		hasChrome := d.chrome != nil
		d.mu.Unlock()
		if !hasChrome {
			return errors.New("未检测到本机 Chrome/Chromium，无法切换到 Chrome CDP 引擎")
		}
		d.s.prefs.setBrowserEngine("chrome")
		return nil
	default:
		return fmt.Errorf("unknown browser engine %q", engine)
	}
}

func (d *dualBrowser) ProfileMode() string { return d.s.prefs.browserProfile() }

func (d *dualBrowser) SetProfileMode(mode string) error {
	if mode != "per-agent" && mode != "shared" {
		return fmt.Errorf("invalid profile mode %q", mode)
	}
	d.s.prefs.setBrowserProfile(mode)
	return nil
}

func (d *dualBrowser) OpenUserTab(rawURL string) error { return d.builtin.OpenUserTab(rawURL) }
func (d *dualBrowser) SetSidePanelOpen(open bool)      { d.builtin.SetSidePanelOpen(open) }
func (d *dualBrowser) SidePanelOpen() bool             { return d.builtin.SidePanelOpen() }
func (d *dualBrowser) ClearHistory() error             { return d.builtin.ClearHistory() }

// ---- browser.Browser delegation ----

func (d *dualBrowser) Session(ctx context.Context, agentID string) (*browser.Session, error) {
	return d.active().Session(ctx, agentID)
}

func (d *dualBrowser) Release(agentID string) {
	d.builtin.Release(agentID)
	d.mu.Lock()
	ch := d.chrome
	d.mu.Unlock()
	if ch != nil {
		ch.Release(agentID)
	}
}

func (d *dualBrowser) Takeover(agentID, by string) error { return d.active().Takeover(agentID, by) }
func (d *dualBrowser) Handback(agentID string) error     { return d.active().Handback(agentID) }
func (d *dualBrowser) State(agentID string) browser.State {
	st := d.active().State(agentID)
	if st.Engine == "" {
		st.Engine = d.Engine()
	}
	return st
}
func (d *dualBrowser) Screenshot(agentID string) ([]byte, error) {
	return d.active().Screenshot(agentID)
}
func (d *dualBrowser) Input(agentID, by string, in browser.Input) error {
	return d.active().Input(agentID, by, in)
}
func (d *dualBrowser) AwaitHandback(ctx context.Context, agentID string) (browser.State, error) {
	if d.active() != d.builtin {
		return d.active().AwaitHandback(ctx, agentID)
	}
	ch := d.handoffChan(agentID)
	bctx, bcancel := context.WithCancel(ctx)
	defer bcancel()

	type res struct {
		st  browser.State
		err error
	}
	done := make(chan res, 1)
	go func() {
		st, err := d.builtin.AwaitHandback(bctx, agentID)
		done <- res{st: st, err: err}
	}()

	select {
	case <-ch:
		bcancel()
		// Seamless transfer: user handed off mid-takeover to real Chrome!
		d.mu.Lock()
		chromeEng := d.chrome
		d.mu.Unlock()
		if chromeEng != nil {
			return chromeEng.AwaitHandback(ctx, agentID)
		}
		return d.State(agentID), nil
	case r := <-done:
		return r.st, r.err
	}
}

func (d *dualBrowser) handoffChan(agentID string) chan struct{} {
	d.handoffMu.Lock()
	defer d.handoffMu.Unlock()
	ch := d.handoffCh[agentID]
	if ch == nil {
		ch = make(chan struct{})
		d.handoffCh[agentID] = ch
	}
	return ch
}

func (d *dualBrowser) signalHandoff(agentID string) {
	d.handoffMu.Lock()
	if ch := d.handoffCh[agentID]; ch != nil {
		close(ch)
		delete(d.handoffCh, agentID)
	}
	d.handoffMu.Unlock()
}

// ChromeAvailable implements browser.ChromeHandoffer.
func (d *dualBrowser) ChromeAvailable() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.chrome != nil
}

// HandoffToChrome implements browser.ChromeHandoffer: switches the active
// engine to real Google Chrome, launches a real headed Chrome window right at
// rawURL with takeover held, closes any stuck built-in OAuth popup & side panel,
// and seamlessly transfers any in-flight AwaitHandback wait to Chrome.
func (d *dualBrowser) HandoffToChrome(ctx context.Context, agentID, by, rawURL string) error {
	d.mu.Lock()
	ch := d.chrome
	d.mu.Unlock()
	if ch == nil {
		return errors.New("未检测到本机 Chrome/Chromium，请安装 Google Chrome 后重试")
	}
	if by == "" {
		by = "user"
	}
	u := strings.TrimSpace(rawURL)
	if u == "" && agentID != "" {
		u = strings.TrimSpace(d.builtin.State(agentID).URL)
	}
	if u == "" {
		if t := d.builtin.activeTab(); t != nil {
			t.mu.Lock()
			u = strings.TrimSpace(t.url)
			t.mu.Unlock()
		}
	}
	// Close any stuck WKWebView OAuth popup (e.g. Google "Couldn't sign you in")
	// and clear the inline hint.
	d.builtin.closePopups()
	d.builtin.clearOAuthHint()

	if agentID == "" {
		// Pure user browsing tab (no agent session): open directly in system browser.
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			go mygo.Shell.OpenExternal(u)
		}
		return nil
	}

	// Launch Chrome BEFORE persisting the engine preference so a launch failure
	// never leaves the user stuck on a broken engine setting.
	if err := ch.OpenWindowAt(ctx, agentID, by, u); err != nil {
		return err
	}
	// Switch engine preference to Chrome so subsequent agent calls (browser_snapshot,
	// browser_act_batch, Handback) target the signed-in Chrome session.
	if err := d.SetEngine("chrome"); err != nil {
		return err
	}
	// Transfer any waiting browser_request_takeover BEFORE releasing builtin ctl
	// so the agent stays paused while the user completes Google/OAuth sign-in in Chrome!
	d.signalHandoff(agentID)
	d.builtin.SetSidePanelOpen(false)
	_ = d.builtin.ctl.End(agentID)
	return nil
}

func (d *dualBrowser) SetHostFilter(agentID string, allow func(host string) bool) {
	d.builtin.SetHostFilter(agentID, allow)
	d.mu.Lock()
	ch := d.chrome
	d.mu.Unlock()
	if ch != nil {
		ch.SetHostFilter(agentID, allow)
	}
}

func (d *dualBrowser) SetWindow(agentID, by string, open bool) error {
	if w, ok := d.active().(browser.Windower); ok {
		return w.SetWindow(agentID, by, open)
	}
	return browser.ErrNoWindow
}

func (d *dualBrowser) Render(ctx context.Context, rawURL string, o browser.RenderOptions) (browser.Rendered, error) {
	d.mu.Lock()
	ch := d.chrome
	d.mu.Unlock()
	if ch != nil {
		return ch.Render(ctx, rawURL, o)
	}
	return browser.Rendered{}, errors.New("headless batch render requires Chrome")
}

func (d *dualBrowser) Tabs(agentID string) []browser.TabInfo {
	if tb, ok := d.active().(browser.TabbedBrowser); ok {
		return tb.Tabs(agentID)
	}
	return nil
}

func (d *dualBrowser) OpenTab(ctx context.Context, agentID, rawURL string) (browser.TabInfo, error) {
	if tb, ok := d.active().(browser.TabbedBrowser); ok {
		return tb.OpenTab(ctx, agentID, rawURL)
	}
	return browser.TabInfo{}, errors.New("current browser engine does not support multiple tabs")
}

func (d *dualBrowser) SwitchTab(ctx context.Context, agentID, tabID string) error {
	if tb, ok := d.active().(browser.TabbedBrowser); ok {
		return tb.SwitchTab(ctx, agentID, tabID)
	}
	return errors.New("current browser engine does not support multiple tabs")
}

func (d *dualBrowser) CloseTab(ctx context.Context, agentID, tabID string) error {
	if tb, ok := d.active().(browser.TabbedBrowser); ok {
		return tb.CloseTab(ctx, agentID, tabID)
	}
	return errors.New("current browser engine does not support multiple tabs")
}

func (d *dualBrowser) SubscribeScreencast(ctx context.Context, agentID string) (<-chan browser.ScreencastFrame, error) {
	if sc, ok := d.active().(browser.Screencaster); ok {
		return sc.SubscribeScreencast(ctx, agentID)
	}
	return nil, errors.New("screencast streaming is not supported on this engine")
}

var _ browser.Browser = (*dualBrowser)(nil)
var _ browser.HostFilter = (*dualBrowser)(nil)
var _ browser.TabbedBrowser = (*dualBrowser)(nil)
var _ browser.Windower = (*dualBrowser)(nil)
var _ browser.Renderer = (*dualBrowser)(nil)
var _ browser.Screencaster = (*dualBrowser)(nil)
var _ browser.EngineController = (*dualBrowser)(nil)
var _ browser.ChromeHandoffer = (*dualBrowser)(nil)
