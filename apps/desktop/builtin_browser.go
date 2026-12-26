package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/kernel"
)

// browserContextPayload is emitted to the Crewbase React composer when the
// user clicks "引用到对话" (Send to Chat) in the built-in side browser toolbar.
type browserContextPayload struct {
	URL        string   `json:"url"`
	Title      string   `json:"title"`
	Selection  string   `json:"selection,omitempty"`
	Errors     []string `json:"errors,omitempty"`
	Screenshot string   `json:"screenshot,omitempty"` // base64 PNG
}

var browserContextEvent = mygo.NewEvent[browserContextPayload]("crewbase:browser-context")

// dangerousDownloadExts are blocked automatically on untrusted pages.
var dangerousDownloadExts = map[string]bool{
	".dmg": true, ".pkg": true, ".app": true, ".exe": true, ".msi": true,
	".bat": true, ".cmd": true, ".com": true, ".scr": true, ".vbs": true,
	".vbe": true, ".js": true, ".jse": true, ".mjs": true, ".sh": true,
	".command": true, ".ps1": true, ".svg": true, ".html": true, ".htm": true,
}

// builtinPreloadJS instruments every page in the built-in browser to collect
// console.error / unhandledrejection / failed fetch / failed XHR diagnostics
// and provide a Shadow-DOM virtual cursor + live status pill when an agent
// operates the tab. Everything lives on non-enumerable symbols so sites cannot
// collide with it.
const builtinPreloadJS = `(() => {
  if (window.__crewbaseDiagHooked) return;
  window.__crewbaseDiagHooked = true;
  const MAX = 40;
  const diag = { console: [], network: [] };
  window.__crewbaseDrainDiag = () => {
    const out = { console: diag.console.slice(), network: diag.network.slice() };
    diag.console.length = 0;
    diag.network.length = 0;
    return out;
  };
  const pushConsole = (level, parts) => {
    try {
      const text = parts.map(p => {
        if (typeof p === 'string') return p;
        if (p && typeof p.stack === 'string') return p.stack;
        try { return JSON.stringify(p); } catch { return String(p); }
      }).join(' ').slice(0, 600);
      if (diag.console.length >= MAX) diag.console.shift();
      diag.console.push({ level, text, url: location.href });
    } catch {}
  };
  const origErr = console.error;
  console.error = function(...args) {
    pushConsole('error', args);
    return origErr.apply(this, args);
  };
  window.addEventListener('error', (e) => {
    pushConsole('error', [e.message || 'Uncaught error', e.filename ? e.filename + ':' + e.lineno : '']);
  });
  window.addEventListener('unhandledrejection', (e) => {
    pushConsole('error', ['UnhandledRejection:', e.reason]);
  });
  const pushNet = (method, url, status, reason) => {
    try {
      if (diag.network.length >= MAX) diag.network.shift();
      diag.network.push({ method: String(method || 'GET'), url: String(url || '').slice(0, 400), status: Number(status) || 0, reason: String(reason || '').slice(0, 200) });
    } catch {}
  };
  if (typeof window.fetch === 'function') {
    const origFetch = window.fetch;
    window.fetch = function(input, init) {
      const url = typeof input === 'string' ? input : (input && input.url) || '';
      const method = (init && init.method) || (input && input.method) || 'GET';
      return origFetch.apply(this, arguments).then((res) => {
        if (res && res.status >= 400) pushNet(method, url, res.status, res.statusText || ('HTTP ' + res.status));
        return res;
      }, (err) => {
        pushNet(method, url, 0, err && err.message ? err.message : 'Network error');
        throw err;
      });
    };
  }
  if (typeof XMLHttpRequest === 'function') {
    const origOpen = XMLHttpRequest.prototype.open;
    const origSend = XMLHttpRequest.prototype.send;
    XMLHttpRequest.prototype.open = function(m, u) {
      this.__cbMethod = m; this.__cbUrl = u;
      return origOpen.apply(this, arguments);
    };
    XMLHttpRequest.prototype.send = function() {
      this.addEventListener('loadend', () => {
        if (this.status === 0 || this.status >= 400) {
          pushNet(this.__cbMethod || 'GET', this.__cbUrl || '', this.status, this.statusText || 'XHR failed');
        }
      });
      return origSend.apply(this, arguments);
    };
  }
  // Shadow-DOM animated virtual cursor & status pill for live agent visibility.
  let host = null, cursorEl = null, pillEl = null, ringEl = null, hideTimer = null;
  const ensureOverlay = () => {
    if (host && host.isConnected) return true;
    if (!document.documentElement) return false;
    host = document.createElement('div');
    host.id = '__crewbase_agent_overlay';
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
    const root = host.attachShadow({ mode: 'closed' });
    const st = document.createElement('style');
    st.textContent =
      '.cur{position:fixed;left:0;top:0;width:22px;height:22px;transform:translate(-999px,-999px);transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .2s;opacity:0;filter:drop-shadow(0 2px 4px rgba(0,0,0,.35));}' +
      '.ring{position:fixed;left:0;top:0;width:28px;height:28px;border-radius:999px;border:2px solid #3987e5;background:rgba(57,135,229,.18);transform:translate(-999px,-999px) scale(.6);opacity:0;transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .25s;}' +
      '.pill{position:fixed;left:0;top:0;transform:translate(-999px,-999px);transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .2s;opacity:0;padding:4px 10px;border-radius:999px;background:rgba(20,24,33,.9);color:#fff;font:500 12px/1.3 -apple-system,BlinkMacSystemFont,sans-serif;white-space:nowrap;box-shadow:0 4px 14px rgba(0,0,0,.25);border:1px solid rgba(255,255,255,.14);}' +
      '.dot{display:inline-block;width:6px;height:6px;border-radius:999px;background:#4fa3ff;margin-right:6px;vertical-align:middle;}';
    root.appendChild(st);
    ringEl = document.createElement('div');
    ringEl.className = 'ring';
    cursorEl = document.createElement('div');
    cursorEl.className = 'cur';
    cursorEl.innerHTML = '<svg viewBox="0 0 24 24" width="22" height="22"><path d="M4 2l15 10.5-6.6 1.3-3.2 6.2z" fill="#3987e5" stroke="#fff" stroke-width="1.8" stroke-linejoin="round"/></svg>';
    pillEl = document.createElement('div');
    pillEl.className = 'pill';
    root.appendChild(ringEl);
    root.appendChild(cursorEl);
    root.appendChild(pillEl);
    document.documentElement.appendChild(host);
    return true;
  };
  window.__crewbaseSetOverlay = (label, x, y, showCursor) => {
    if (!ensureOverlay()) return;
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!label && !showCursor) {
      cursorEl.style.opacity = '0';
      ringEl.style.opacity = '0';
      pillEl.style.opacity = '0';
      return;
    }
    const cx = typeof x === 'number' && x > 0 ? x : Math.round(innerWidth * 0.5);
    const cy = typeof y === 'number' && y > 0 ? y : Math.round(innerHeight * 0.2);
    if (showCursor) {
      cursorEl.style.transform = 'translate(' + cx + 'px,' + cy + 'px)';
      cursorEl.style.opacity = '1';
      ringEl.style.transform = 'translate(' + (cx - 14) + 'px,' + (cy - 14) + 'px) scale(1)';
      ringEl.style.opacity = '1';
      setTimeout(() => { if (ringEl) ringEl.style.opacity = '0'; }, 380);
    }
    if (label) {
      pillEl.innerHTML = '<span class="dot"></span>' + String(label).replace(/[&<>]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;'}[c]));
      const px = Math.min(Math.max(12, cx + 16), Math.max(12, innerWidth - 240));
      const py = Math.min(Math.max(12, cy + 18), Math.max(12, innerHeight - 44));
      pillEl.style.transform = 'translate(' + px + 'px,' + py + 'px)';
      pillEl.style.opacity = '1';
      hideTimer = setTimeout(() => { if (pillEl) pillEl.style.opacity = '0'; }, 6000);
    }
  };
})();`

type builtinTab struct {
	id      string
	owner   string // "agent" | "user"
	agentID string // "" for user tabs
	wv      *mygo.WebView

	mu       sync.Mutex
	url      string
	title    string
	loading  bool
	loadDone chan struct{}

	// Only the UI thread publishes to these bindings.
	caption ui.Signal[string]
	busy    ui.Signal[bool]
}

func (t *builtinTab) publish() {
	t.mu.Lock()
	title, raw, loading := strings.TrimSpace(t.title), t.url, t.loading
	t.mu.Unlock()
	if title == "" {
		title = shortHostTitle(raw)
	}
	// Zero-value signals notify on every Set.
	if title != t.caption.Peek() {
		t.caption.Set(title)
	}
	if loading != t.busy.Peek() {
		t.busy.Set(loading)
	}
}

func (t *builtinTab) info(activeID string) browser.TabInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return browser.TabInfo{
		ID:      t.id,
		URL:     t.url,
		Title:   t.title,
		Active:  t.id == activeID,
		Loading: t.loading,
		Agent:   t.agentID,
		Owner:   t.owner,
	}
}

// builtinBrowser is the desktop native side-panel browser backed by MyGo 1.0
// ui.WebView and persistent mygo.Session stores (zero external Chrome needed).
type builtinBrowser struct {
	s       *shell
	ctl     *browser.Control
	changed func(browser.State)

	// Reactive UI signals driving the native right-hand side panel.
	panelOpen  *ui.Signal[bool]
	panelWidth *ui.Signal[float32]
	urlText    *ui.Signal[string]
	tabsSig    *ui.Signal[[]*builtinTab]
	activeID   *ui.Signal[string]
	activeWV   *ui.Signal[*mygo.WebView]
	bannerText *ui.Signal[string]
	bannerMode *ui.Signal[string] // "" | "agent" | "waiting" | "takeover"
	bannerAg   *ui.Signal[string]
	oauthHint  *ui.Signal[string] // non-empty when a WebView-blocked OAuth flow (e.g. Google) is detected

	mu            sync.Mutex
	uiQueued      bool
	tabsDirty     bool
	dirtyTab      *builtinTab
	onUIFn        func(func()) // optional test hook overriding win.Update/RunOnMain
	hasChrome     bool
	handoffChrome func(agentID, rawURL string) error
	nextTabSeq    atomic.Uint64
	tabs          []*builtinTab
	active        string
	lastURLTab    string
	lastURLVal    string
	agentTabs     map[string]string            // agentID → active tab ID
	filters       map[string]func(string) bool // agentID → host allowlist
	stepLabels    map[string]string            // agentID → latest step pill
	sessions      map[string]*mygo.Session     // sessionName → persistent session
	pendingPopups []*popupCtx                  // FIFO queue for App.OnWindowCreated popup wiring
	popups        map[*mygo.Window]struct{}    // open popup windows for cleanup on Chrome handoff
	offWinCreated func()
}

type popupCtx struct {
	owner         string
	agentID       string
	sess          *mygo.Session
	userInitiated bool
}

// builtinBrowserUserAgent returns a standard desktop browser User-Agent so
// OAuth providers (Google Sign-In, Apple, X, GitHub, Cloudflare) do not reject
// the built-in WebView as an unsupported embedded webview.
func builtinBrowserUserAgent() string {
	switch runtime.GOOS {
	case "windows":
		return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36 Edg/134.0.0.0"
	case "linux":
		return "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15"
	default:
		return "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Safari/605.1.15"
	}
}

func newBuiltinBrowser(s *shell, d kernel.Dispatcher, changed func(browser.State)) *builtinBrowser {
	if changed == nil {
		changed = func(browser.State) {}
	}
	b := &builtinBrowser{
		s:          s,
		ctl:        browser.NewControl(d),
		changed:    changed,
		panelOpen:  ui.NewSignal(false),
		panelWidth: ui.NewSignal[float32](defaultBrowserWidth),
		urlText:    ui.NewSignal(""),
		tabsSig:    ui.NewSignalFunc([]*builtinTab(nil), slices.Equal),
		activeID:   ui.NewSignal(""),
		activeWV:   ui.NewSignal[*mygo.WebView](nil),
		bannerText: ui.NewSignal(""),
		bannerMode: ui.NewSignal(""),
		bannerAg:   ui.NewSignal(""),
		oauthHint:  ui.NewSignal(""),
		agentTabs:  map[string]string{},
		filters:    map[string]func(string) bool{},
		stepLabels: map[string]string{},
		sessions:   map[string]*mygo.Session{},
		popups:     map[*mygo.Window]struct{}{},
	}
	// MyGo clears WindowOptions.URL for window.open() child windows, leaving
	// child.origin == "" — which causes untrusted pages without an explicit
	// OnWillNavigate listener to reject every navigation (including OAuth
	// popups). App.OnWindowCreated fires synchronously inside newWindow before
	// WebKit starts loading, so we wire OnWillNavigate/Title/nested popups here.
	b.offWinCreated = mygo.App.OnWindowCreated(b.handleWindowCreated)
	return b
}

func (b *builtinBrowser) closeListeners() {
	if b.offWinCreated != nil {
		b.offWinCreated()
		b.offWinCreated = nil
	}
}

func (b *builtinBrowser) setChromeHandoff(avail bool, fn func(agentID, rawURL string) error) {
	b.mu.Lock()
	b.hasChrome = avail
	b.handoffChrome = fn
	b.mu.Unlock()
}

func (b *builtinBrowser) chromeAvailable() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasChrome && b.handoffChrome != nil
}

func (b *builtinBrowser) clearOAuthHint() {
	b.onUI(func() { b.oauthHint.Set("") })
}

func (b *builtinBrowser) noteWebViewBlockedAuth(rawURL string) {
	if !isWebViewBlockedAuthURL(rawURL) || !b.chromeAvailable() {
		return
	}
	b.onUI(func() {
		b.oauthHint.Set("Google 禁止在嵌入式浏览器登录，点右侧一键切到真实 Chrome 完成认证")
	})
}

func (b *builtinBrowser) closePopups() {
	b.mu.Lock()
	list := make([]*mygo.Window, 0, len(b.popups))
	for w := range b.popups {
		list = append(list, w)
	}
	b.popups = map[*mygo.Window]struct{}{}
	b.mu.Unlock()
	for _, w := range list {
		w.Close()
	}
}

func (b *builtinBrowser) triggerChromeHandoff() {
	b.mu.Lock()
	fn := b.handoffChrome
	b.mu.Unlock()
	if fn == nil {
		return
	}
	var ag, u string
	if t := b.activeTab(); t != nil {
		t.mu.Lock()
		ag = t.agentID
		u = t.url
		t.mu.Unlock()
		if t.wv != nil {
			if cur := strings.TrimSpace(t.wv.Page().URL()); strings.HasPrefix(cur, "http://") || strings.HasPrefix(cur, "https://") {
				u = cur
			}
		}
	}
	if ag == "" {
		ag = b.bannerAg.Peek()
	}
	if err := fn(ag, u); err != nil {
		slog.Warn("desktop builtin browser: handoff to chrome failed", "agent", ag, "url", u, "err", err)
	}
}

func (b *builtinBrowser) sessionFor(owner, agentID string) *mygo.Session {
	name := "crewbase-shared"
	if owner == "agent" && agentID != "" && b.s.prefs.browserProfile() == "per-agent" {
		name = "crewbase-agent-" + agentID
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if ss := b.sessions[name]; ss != nil {
		return ss
	}
	ss := mygo.NewSession(name)
	b.sessions[name] = ss
	return ss
}

func (b *builtinBrowser) createTab(owner, agentID, rawURL string, activate bool) (*builtinTab, error) {
	win := b.s.window()
	if win == nil {
		return nil, errors.New("desktop window is not ready yet")
	}
	if rawURL == "" {
		rawURL = "about:blank"
	}
	sess := b.sessionFor(owner, agentID)
	wv, err := win.NewWebView(mygo.WebViewOptions{
		URL: rawURL,
		Page: mygo.PageOptions{
			Untrusted:            true,
			Session:              sess,
			UserAgent:            builtinBrowserUserAgent(),
			PreloadScript:        builtinPreloadJS,
			BackgroundThrottling: mygo.ThrottlingOff,
			SwipeNavigation:      false,
		},
	})
	if err != nil {
		return nil, err
	}
	id := fmt.Sprintf("tab-%d", b.nextTabSeq.Add(1))
	tab := &builtinTab{
		id:       id,
		owner:    owner,
		agentID:  agentID,
		wv:       wv,
		url:      rawURL,
		title:    shortHostTitle(rawURL),
		loadDone: make(chan struct{}),
	}
	close(tab.loadDone)

	pg := wv.Page()
	pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		b.noteWebViewBlockedAuth(e.URL)
		u, err := url.Parse(e.URL)
		if err != nil {
			e.PreventDefault()
			return
		}
		if u.Scheme == "about" {
			return
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			e.PreventDefault()
			return
		}
		if owner == "agent" && agentID != "" && !b.isHumanAllowed(agentID) && !e.UserInitiated {
			b.mu.Lock()
			allow := b.filters[agentID]
			b.mu.Unlock()
			if allow != nil && !allow(u.Hostname()) {
				e.PreventDefault()
				return
			}
		}
	})
	pg.OnWillDownload(func(e *mygo.DownloadEvent) {
		u, err := url.Parse(e.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			e.PreventDefault()
			return
		}
		ext := strings.ToLower(filepath.Ext(e.SuggestedName))
		if dangerousDownloadExts[ext] {
			slog.Warn("desktop builtin browser: blocked dangerous download", "name", e.SuggestedName, "url", e.URL)
			e.PreventDefault()
			return
		}
		if owner == "agent" && agentID != "" && !b.isHumanAllowed(agentID) {
			b.mu.Lock()
			allow := b.filters[agentID]
			b.mu.Unlock()
			if allow != nil && !allow(u.Hostname()) {
				e.PreventDefault()
			}
		}
	})
	pg.SetWindowOpenHandler(b.makeWindowOpenHandler(owner, agentID, sess))
	pg.OnDidNavigate(func(u string) {
		tab.mu.Lock()
		tab.url = u
		tab.loading = true
		tab.mu.Unlock()
		b.syncTabUI(tab)
		if agentID != "" {
			b.changed(b.State(agentID))
		}
	})
	pg.OnDidFinishLoad(func() {
		tab.mu.Lock()
		tab.loading = false
		if u := pg.URL(); u != "" {
			tab.url = u
		}
		if tab.loadDone != nil {
			select {
			case <-tab.loadDone:
			default:
				close(tab.loadDone)
			}
		}
		tab.mu.Unlock()
		b.syncTabUI(tab)
		if agentID != "" {
			b.changed(b.State(agentID))
		}
	})
	pg.OnDidFailLoad(func(_ *mygo.LoadError) {
		tab.mu.Lock()
		tab.loading = false
		if tab.loadDone != nil {
			select {
			case <-tab.loadDone:
			default:
				close(tab.loadDone)
			}
		}
		tab.mu.Unlock()
		b.syncTabUI(tab)
	})
	pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		tab.mu.Lock()
		if e.Title == tab.title || strings.TrimSpace(e.Title) == "" {
			tab.mu.Unlock()
			return
		}
		tab.title = e.Title
		tab.mu.Unlock()
		b.syncTabUI(tab)
		if agentID != "" {
			b.changed(b.State(agentID))
		}
	})

	b.mu.Lock()
	b.tabs = append(b.tabs, tab)
	if owner == "agent" && agentID != "" {
		b.agentTabs[agentID] = id
	}
	// Foreground tab protection: if user is actively browsing their own tab
	// while an agent opens a tab, keep user's tab focused unless panel was closed.
	wasOpen := b.panelOpen.Peek()
	curActive := b.findTabLocked(b.active)
	if activate || b.active == "" || !wasOpen || curActive == nil || curActive.owner == "agent" {
		b.active = id
	}
	b.mu.Unlock()

	b.onUI(func() { b.panelOpen.Set(true) })
	b.syncUI()
	if agentID != "" {
		b.changed(b.State(agentID))
	}
	return tab, nil
}

func (b *builtinBrowser) findTabLocked(id string) *builtinTab {
	for _, t := range b.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (b *builtinBrowser) activeTabForAgentLocked(agentID string) *builtinTab {
	if tid := b.agentTabs[agentID]; tid != "" {
		if t := b.findTabLocked(tid); t != nil {
			return t
		}
	}
	for _, t := range b.tabs {
		if t.owner == "agent" && t.agentID == agentID {
			b.agentTabs[agentID] = t.id
			return t
		}
	}
	return nil
}

func (b *builtinBrowser) isTakenOver(agentID string) bool {
	if agentID == "" {
		return false
	}
	holder, _ := b.ctl.Holder(agentID)
	return holder != ""
}

func (b *builtinBrowser) isHumanAllowed(agentID string) bool {
	if agentID == "" {
		return true
	}
	if b.isTakenOver(agentID) {
		return true
	}
	b.mu.Lock()
	lbl := b.stepLabels[agentID]
	b.mu.Unlock()
	return strings.HasPrefix(lbl, "waiting:")
}

func (b *builtinBrowser) makeWindowOpenHandler(owner, agentID string, sess *mygo.Session) func(mygo.WindowOpenRequest) *mygo.WindowOptions {
	return func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		// OAuth / SSO sign-in popups (Google, Apple, GitHub, etc.) rely on
		// window.opener, postMessage(), window.close(), and shared cookies.
		// Returning *mygo.WindowOptions lets WebKit create a real child popup
		// window in the opener's Session with window.opener intact.
		if shouldOpenAsPopup(req) {
			if !req.UserInitiated && owner == "agent" && !b.isHumanAllowed(agentID) {
				return nil
			}
			b.noteWebViewBlockedAuth(req.URL)
			w := clampPopupDim(req.Width, 480, 960, 540)
			h := clampPopupDim(req.Height, 540, 860, 680)
			b.mu.Lock()
			b.pendingPopups = append(b.pendingPopups, &popupCtx{
				owner:         owner,
				agentID:       agentID,
				sess:          sess,
				userInitiated: req.UserInitiated,
			})
			b.mu.Unlock()
			return &mygo.WindowOptions{
				Title:  "登录",
				Width:  w,
				Height: h,
				Page: mygo.PageOptions{
					Untrusted:       true,
					Session:         sess,
					UserAgent:       builtinBrowserUserAgent(),
					SwipeNavigation: false,
				},
			}
		}
		if u, err := url.Parse(req.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			go func() {
				_, _ = b.createTab(owner, agentID, req.URL, true)
			}()
		}
		return nil
	}
}

func (b *builtinBrowser) handleWindowCreated(w *mygo.Window) {
	b.mu.Lock()
	if len(b.pendingPopups) == 0 {
		b.mu.Unlock()
		return
	}
	pctx := b.pendingPopups[0]
	b.pendingPopups = b.pendingPopups[1:]
	b.mu.Unlock()
	b.wirePopupWindow(w, pctx)
}

func (b *builtinBrowser) wirePopupWindow(popupWin *mygo.Window, pctx *popupCtx) {
	if popupWin == nil {
		return
	}
	pg := popupWin.Page()
	if pg == nil {
		return
	}
	b.mu.Lock()
	b.popups[popupWin] = struct{}{}
	b.mu.Unlock()
	popupWin.OnClosed(func() {
		b.mu.Lock()
		delete(b.popups, popupWin)
		b.mu.Unlock()
	})
	pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		b.noteWebViewBlockedAuth(e.URL)
		u, err := url.Parse(e.URL)
		if err != nil {
			e.PreventDefault()
			return
		}
		if u.Scheme == "about" || u.Scheme == "blob" || u.Scheme == "data" {
			return
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			e.PreventDefault()
			return
		}
		if !pctx.userInitiated && pctx.owner == "agent" && pctx.agentID != "" && !b.isHumanAllowed(pctx.agentID) {
			b.mu.Lock()
			allow := b.filters[pctx.agentID]
			b.mu.Unlock()
			if allow != nil && !allow(u.Hostname()) {
				e.PreventDefault()
			}
		}
	})
	pg.OnWillDownload(func(e *mygo.DownloadEvent) {
		u, err := url.Parse(e.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			e.PreventDefault()
			return
		}
		ext := strings.ToLower(filepath.Ext(e.SuggestedName))
		if dangerousDownloadExts[ext] {
			slog.Warn("desktop builtin browser popup: blocked dangerous download", "name", e.SuggestedName, "url", e.URL)
			e.PreventDefault()
		}
	})
	pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if t := strings.TrimSpace(e.Title); t != "" {
			popupWin.SetTitle(t)
		}
	})
	pg.SetWindowOpenHandler(b.makeWindowOpenHandler(pctx.owner, pctx.agentID, pctx.sess))
}

func clampPopupDim(v, lo, hi, def int) int {
	if v <= 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func shouldOpenAsPopup(req mygo.WindowOpenRequest) bool {
	if req.Width > 0 || req.Height > 0 {
		return true
	}
	raw := strings.TrimSpace(req.URL)
	if raw == "" || raw == "about:blank" {
		return true
	}
	if fn := strings.TrimSpace(req.FrameName); fn != "" && fn != "_blank" && fn != "_self" {
		return true
	}
	return isAuthPopupURL(raw)
}

func isAuthPopupURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "accounts.google.com",
		"appleid.apple.com",
		"login.microsoftonline.com",
		"login.live.com",
		"auth0.com",
		"open.weixin.qq.com":
		return true
	}
	if strings.HasSuffix(host, ".auth0.com") ||
		strings.HasSuffix(host, ".okta.com") ||
		strings.HasSuffix(host, ".clerk.accounts.dev") ||
		strings.HasSuffix(host, ".firebaseapp.com") {
		return true
	}
	p := strings.ToLower(u.Path)
	if strings.Contains(p, "/oauth") ||
		strings.Contains(p, "/authorize") ||
		strings.Contains(p, "/sso/") ||
		strings.Contains(p, "/saml") ||
		strings.Contains(p, "/oidc") ||
		strings.Contains(p, "/gsi/") ||
		strings.Contains(p, "/auth/") ||
		strings.Contains(p, "/flow/login") {
		return true
	}
	q := u.Query()
	if q.Has("client_id") && (q.Has("redirect_uri") || q.Has("response_type")) {
		return true
	}
	switch host {
	case "api.twitter.com", "x.com", "github.com":
		return strings.Contains(p, "/login") || strings.Contains(p, "/signin")
	}
	return false
}

// isWebViewBlockedAuthURL reports whether raw targets an OAuth identity
// provider (such as Google Accounts) that enforces RFC 8252 and refuses
// sign-in inside embedded WKWebViews.
func isWebViewBlockedAuthURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "accounts.google.com" || host == "accounts.youtube.com"
}

func (b *builtinBrowser) onUI(fn func()) {
	if b.onUIFn != nil {
		b.onUIFn(fn)
		return
	}
	if win := b.s.window(); win != nil {
		win.Update(fn)
		return
	}
	mygo.RunOnMain(fn)
}

// Coalesce WebView callbacks until the window processes the update.
// A single page can change title many times without changing the tab list.
func (b *builtinBrowser) syncUI()                 { b.queueUI(true, nil) }
func (b *builtinBrowser) syncActiveUI()           { b.queueUI(false, nil) }
func (b *builtinBrowser) syncTabUI(t *builtinTab) { b.queueUI(false, t) }

func (b *builtinBrowser) queueUI(tabsChanged bool, tab *builtinTab) {
	b.mu.Lock()
	b.tabsDirty = b.tabsDirty || tabsChanged
	if tab != nil {
		// Fall back to a full snapshot if multiple pages changed in one batch.
		if b.dirtyTab != nil && b.dirtyTab != tab {
			b.tabsDirty = true
		}
		b.dirtyTab = tab
	}
	if b.uiQueued {
		b.mu.Unlock()
		return
	}
	b.uiQueued = true
	b.mu.Unlock()
	b.onUI(b.applyUI)
}

func (b *builtinBrowser) applyUI() {
	b.mu.Lock()
	refresh, dirty := b.tabsDirty, b.dirtyTab
	b.uiQueued, b.tabsDirty, b.dirtyTab = false, false, nil
	activeID := b.active
	act := b.findTabLocked(activeID)
	var list []*builtinTab
	if refresh {
		list = slices.Clone(b.tabs)
	}
	var wv *mygo.WebView
	var curURL, bMode, bText, bAgent string
	if act != nil {
		wv = act.wv
		act.mu.Lock()
		curURL = act.url
		act.mu.Unlock()
		if act.owner == "agent" && act.agentID != "" {
			bAgent = act.agentID
			if holder, _ := b.ctl.Holder(act.agentID); holder != "" {
				bMode = "takeover"
				bText = "你正在控制浏览器 · 完成后交还给 Agent"
			} else if lbl := b.stepLabels[act.agentID]; strings.HasPrefix(lbl, "waiting:") {
				bMode = "waiting"
				reason := strings.TrimSpace(strings.TrimPrefix(lbl, "waiting:"))
				if reason == "" {
					bText = "Agent 正在等待你接管此页面"
				} else {
					bText = "等待你接管：" + reason
				}
			} else {
				bMode = "agent"
				if lbl == "" {
					lbl = "Agent 正在使用内置浏览器"
				}
				bText = lbl
			}
		}
	}
	updateURL := false
	shownURL := ""
	if activeID != b.lastURLTab || curURL != b.lastURLVal {
		updateURL = true
		b.lastURLTab = activeID
		b.lastURLVal = curURL
		if curURL != "" && curURL != "about:blank" {
			shownURL = curURL
		}
	}
	b.mu.Unlock()

	if refresh {
		for _, tab := range list {
			tab.publish()
		}
		b.tabsSig.Set(list)
	} else if dirty != nil {
		dirty.publish()
	}
	b.activeID.Set(activeID)
	b.activeWV.Set(wv)
	if updateURL {
		b.urlText.Set(shownURL)
	}
	b.bannerMode.Set(bMode)
	b.bannerText.Set(bText)
	b.bannerAg.Set(bAgent)
}

func shortHostTitle(raw string) string {
	if raw == "" || raw == "about:blank" {
		return "新标签页"
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}

// ---- browser.Browser implementation ----

func (b *builtinBrowser) SetHostFilter(agentID string, allow func(host string) bool) {
	b.mu.Lock()
	if allow == nil {
		delete(b.filters, agentID)
	} else {
		b.filters[agentID] = allow
	}
	b.mu.Unlock()
}

func (b *builtinBrowser) ensureAgentTab(agentID string) (*builtinTab, error) {
	b.mu.Lock()
	tab := b.activeTabForAgentLocked(agentID)
	b.mu.Unlock()
	if tab != nil {
		return tab, nil
	}
	return b.createTab("agent", agentID, "about:blank", false)
}

func (b *builtinBrowser) Session(_ context.Context, agentID string) (*browser.Session, error) {
	if by, _ := b.ctl.Holder(agentID); by != "" {
		return nil, browser.ErrTakenOver
	}
	tab, err := b.ensureAgentTab(agentID)
	if err != nil {
		return nil, err
	}
	b.onUI(func() {
		if !b.panelOpen.Peek() {
			b.panelOpen.Set(true)
		}
	})
	return browser.NewSession(agentID, &builtinPage{b: b, tab: tab}, b.ctl, nil), nil
}

func (b *builtinBrowser) Release(agentID string) {
	_ = b.ctl.End(agentID)
	b.mu.Lock()
	var kept []*builtinTab
	var removed []*builtinTab
	for _, t := range b.tabs {
		if t.owner == "agent" && t.agentID == agentID {
			removed = append(removed, t)
		} else {
			kept = append(kept, t)
		}
	}
	b.tabs = kept
	delete(b.agentTabs, agentID)
	delete(b.stepLabels, agentID)
	if b.findTabLocked(b.active) == nil {
		if len(b.tabs) > 0 {
			b.active = b.tabs[len(b.tabs)-1].id
		} else {
			b.active = ""
		}
	}
	empty := len(b.tabs) == 0
	b.mu.Unlock()
	for _, t := range removed {
		t.wv.Destroy()
	}
	if empty {
		b.onUI(func() { b.panelOpen.Set(false) })
	}
	b.syncUI()
	b.changed(b.State(agentID))
}

func (b *builtinBrowser) Takeover(agentID, by string) error {
	if _, err := b.ensureAgentTab(agentID); err != nil {
		return err
	}
	started, err := b.ctl.Begin(agentID, by)
	if err != nil {
		return err
	}
	b.mu.Lock()
	if t := b.activeTabForAgentLocked(agentID); t != nil {
		b.active = t.id
		// Hide the virtual cursor immediately so the human has a clean native page.
		go func(wv *mygo.WebView) {
			_, _ = wv.Page().Eval(`window.__crewbaseSetOverlay && window.__crewbaseSetOverlay('', 0, 0, false)`)
		}(t.wv)
	}
	b.mu.Unlock()
	b.onUI(func() { b.panelOpen.Set(true) })
	b.syncActiveUI()
	if started {
		b.changed(b.State(agentID))
	}
	return nil
}

func (b *builtinBrowser) Handback(agentID string) error {
	if err := b.ctl.End(agentID); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.stepLabels, agentID)
	b.mu.Unlock()
	b.syncActiveUI()
	b.changed(b.State(agentID))
	return nil
}

func (b *builtinBrowser) State(agentID string) browser.State {
	by, since := b.ctl.Holder(agentID)
	b.mu.Lock()
	tab := b.activeTabForAgentLocked(agentID)
	count := 0
	for _, t := range b.tabs {
		if t.owner == "agent" && t.agentID == agentID {
			count++
		}
	}
	step := b.stepLabels[agentID]
	b.mu.Unlock()
	st := browser.State{
		Agent:       agentID,
		Running:     tab != nil,
		TakenOverBy: by,
		Since:       since,
		Headless:    false,
		View:        "window", // real 60fps native WebView inside Crewbase side panel
		Engine:      "builtin",
		TabCount:    count,
		StepLabel:   step,
	}
	if tab != nil {
		tab.mu.Lock()
		st.URL, st.Title = tab.url, tab.title
		tab.mu.Unlock()
	}
	return st
}

func (b *builtinBrowser) Screenshot(agentID string) ([]byte, error) {
	b.mu.Lock()
	tab := b.activeTabForAgentLocked(agentID)
	b.mu.Unlock()
	if tab == nil {
		return nil, browser.ErrNotRunning
	}
	return tab.wv.CapturePage()
}

func (b *builtinBrowser) Input(agentID, by string, in browser.Input) error {
	holder, _ := b.ctl.Holder(agentID)
	if holder == "" {
		return browser.ErrNotTakenOver
	}
	if holder != by {
		return browser.ErrNotController
	}
	b.mu.Lock()
	tab := b.activeTabForAgentLocked(agentID)
	b.mu.Unlock()
	if tab == nil {
		return browser.ErrNotRunning
	}
	p := &builtinPage{b: b, tab: tab}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch in.Type {
	case browser.InputClick:
		return p.Click(ctx, in.X, in.Y)
	case browser.InputScroll:
		return p.Scroll(ctx, in.X, in.Y, in.DY)
	case browser.InputNavigate:
		return p.Navigate(ctx, in.URL)
	case browser.InputKey:
		if isSpecialKey(in.Text) {
			return p.Key(ctx, in.Text)
		}
		return p.InsertText(ctx, in.Text)
	default:
		return fmt.Errorf("unsupported input type %q", in.Type)
	}
}

func (b *builtinBrowser) AwaitHandback(ctx context.Context, agentID string) (browser.State, error) {
	if err := b.ctl.Await(ctx, agentID); err != nil {
		return browser.State{}, err
	}
	return b.State(agentID), nil
}

// ---- browser.TabbedBrowser implementation ----

func (b *builtinBrowser) Tabs(agentID string) []browser.TabInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	act := b.agentTabs[agentID]
	out := make([]browser.TabInfo, 0, len(b.tabs))
	for _, t := range b.tabs {
		if t.owner == "agent" && t.agentID == agentID {
			out = append(out, t.info(act))
		}
	}
	return out
}

func (b *builtinBrowser) OpenTab(_ context.Context, agentID, rawURL string) (browser.TabInfo, error) {
	if by, _ := b.ctl.Holder(agentID); by != "" {
		return browser.TabInfo{}, browser.ErrTakenOver
	}
	tab, err := b.createTab("agent", agentID, rawURL, false)
	if err != nil {
		return browser.TabInfo{}, err
	}
	return tab.info(tab.id), nil
}

func (b *builtinBrowser) SwitchTab(_ context.Context, agentID, tabID string) error {
	if by, _ := b.ctl.Holder(agentID); by != "" {
		return browser.ErrTakenOver
	}
	b.mu.Lock()
	tab := b.findTabLocked(tabID)
	if tab == nil || tab.owner != "agent" || tab.agentID != agentID {
		b.mu.Unlock()
		return fmt.Errorf("tab %q does not belong to this agent", tabID)
	}
	b.agentTabs[agentID] = tabID
	b.active = tabID
	b.mu.Unlock()
	b.syncActiveUI()
	return nil
}

func (b *builtinBrowser) CloseTab(_ context.Context, agentID, tabID string) error {
	if by, _ := b.ctl.Holder(agentID); by != "" {
		return browser.ErrTakenOver
	}
	b.mu.Lock()
	idx := -1
	for i, t := range b.tabs {
		if t.id == tabID && t.owner == "agent" && t.agentID == agentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		b.mu.Unlock()
		return fmt.Errorf("tab %q does not belong to this agent", tabID)
	}
	tab := b.tabs[idx]
	b.tabs = append(b.tabs[:idx], b.tabs[idx+1:]...)
	if b.agentTabs[agentID] == tabID {
		delete(b.agentTabs, agentID)
		b.activeTabForAgentLocked(agentID)
	}
	if b.active == tabID {
		if len(b.tabs) > 0 {
			b.active = b.tabs[len(b.tabs)-1].id
		} else {
			b.active = ""
		}
	}
	empty := len(b.tabs) == 0
	b.mu.Unlock()
	tab.wv.Destroy()
	if empty {
		b.onUI(func() { b.panelOpen.Set(false) })
	}
	b.syncUI()
	b.changed(b.State(agentID))
	return nil
}

// ---- User-facing side-panel controls ----

func (b *builtinBrowser) OpenUserTab(rawURL string) error {
	if rawURL == "" {
		rawURL = "https://www.google.com"
	}
	_, err := b.createTab("user", "", rawURL, true)
	return err
}

func (b *builtinBrowser) SetSidePanelOpen(open bool) {
	b.onUI(func() { b.panelOpen.Set(open) })
	if open {
		b.mu.Lock()
		empty := len(b.tabs) == 0
		b.mu.Unlock()
		if empty {
			go func() { _ = b.OpenUserTab("about:blank") }()
		}
	}
}

func (b *builtinBrowser) SidePanelOpen() bool { return b.panelOpen.Peek() }

func (b *builtinBrowser) ClearHistory() error {
	b.mu.Lock()
	sessList := make([]*mygo.Session, 0, len(b.sessions))
	for _, ss := range b.sessions {
		sessList = append(sessList, ss)
	}
	b.mu.Unlock()
	var firstErr error
	for _, ss := range sessList {
		if err := ss.ClearData(mygo.SiteDataAll); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *builtinBrowser) activateTab(id string) {
	b.mu.Lock()
	if id == b.active || b.findTabLocked(id) == nil {
		b.mu.Unlock()
		return
	}
	b.active = id
	b.mu.Unlock()
	b.syncActiveUI()
}

func (b *builtinBrowser) closeTabByUser(id string) {
	b.mu.Lock()
	idx := -1
	for i, t := range b.tabs {
		if t.id == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		b.mu.Unlock()
		return
	}
	tab := b.tabs[idx]
	b.tabs = append(b.tabs[:idx], b.tabs[idx+1:]...)
	if tab.owner == "agent" && tab.agentID != "" && b.agentTabs[tab.agentID] == id {
		delete(b.agentTabs, tab.agentID)
		b.activeTabForAgentLocked(tab.agentID)
	}
	if b.active == id {
		if len(b.tabs) > 0 {
			b.active = b.tabs[max(0, idx-1)].id
		} else {
			b.active = ""
		}
	}
	empty := len(b.tabs) == 0
	b.mu.Unlock()
	tab.wv.Destroy()
	if empty {
		b.onUI(func() { b.panelOpen.Set(false) })
	}
	b.syncUI()
}

func (b *builtinBrowser) activeTab() *builtinTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.findTabLocked(b.active)
}

func (b *builtinBrowser) sendActivePageToChat() {
	tab := b.activeTab()
	if tab == nil {
		return
	}
	go func() {
		pg := tab.wv.Page()
		var meta struct {
			URL       string   `json:"url"`
			Title     string   `json:"title"`
			Selection string   `json:"selection"`
			Errors    []string `json:"errors"`
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if raw, err := evalJSON(ctx, pg, `(() => {
			const sel = (window.getSelection ? String(window.getSelection()) : '').trim().slice(0, 1500);
			const d = window.__crewbaseDrainDiag ? window.__crewbaseDrainDiag() : {console:[], network:[]};
			const errs = [];
			for (const c of (d.console || []).slice(-6)) errs.push('[console.' + c.level + '] ' + c.text);
			for (const n of (d.network || []).slice(-6)) errs.push('[net ' + n.status + '] ' + n.method + ' ' + n.url + (n.reason ? ' (' + n.reason + ')' : ''));
			return { url: location.href, title: document.title, selection: sel, errors: errs };
		})()`); err == nil {
			_ = json.Unmarshal(raw, &meta)
		}
		if meta.URL == "" {
			tab.mu.Lock()
			meta.URL, meta.Title = tab.url, tab.title
			tab.mu.Unlock()
		}
		var shotB64 string
		if img, err := tab.wv.CapturePage(); err == nil && len(img) > 0 {
			shotB64 = base64.StdEncoding.EncodeToString(img)
		}
		payload := browserContextPayload{
			URL:        meta.URL,
			Title:      meta.Title,
			Selection:  meta.Selection,
			Errors:     meta.Errors,
			Screenshot: shotB64,
		}
		if mainPg := b.s.mainPage(); mainPg != nil {
			_ = browserContextEvent.EmitPage(mainPg, payload)
		}
	}()
}

// ---- Native GPU Side-Panel UI (mygo/ui) ----

const (
	defaultBrowserWidth = 520
	minAppPaneWidth     = 480
	// Split honors both minima even if they overflow. Leave room for its
	// one-point divider so the rightmost controls stay inside the window.
	minBrowserWidth = minWindowWidth - minAppPaneWidth - 1
)

// Keep the main WebView mounted when the side panel opens or closes. Defer
// building the browser controls until the first open, then let Split hide
// them and its divider together without discarding the user's layout.
func (b *builtinBrowser) workspaceView(appPane func()) {
	mounted := false
	ui.Split(b.panelWidth, appPane, func() {
		ui.Show(func() bool { return mounted || b.panelOpen.Get() }, func() {
			mounted = true
			b.sideBrowserView()
		})
	}).
		Second().
		LimitsFunc(func(room float32) ui.SplitLimits {
			// A tiled window or a scaled desktop can give the content less
			// than the requested minimum. Keep the browser toolbar reachable.
			return ui.SplitLimits{FirstMin: min(minAppPaneWidth, room-1-minBrowserWidth), SecondMin: minBrowserWidth}
		}).
		Reset(defaultBrowserWidth).
		Collapsed(func() bool { return !b.panelOpen.Get() }).
		Style(style.Width(style.Fill), style.Height(style.Fill))
}

func (b *builtinBrowser) sideBrowserView() {
	tbSig := ui.Current().TitleBar()
	ui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(cbSurface),
	).Children(func() {
		// 1. Native Tab Strip — exact 44px height aligning seamlessly with
		// Crewbase's 44px conversation header (.chead), keeping clear of
		// Windows/Linux top-right window controls when present.
		ui.Row().Style(
			style.Width(style.Fill),
			style.Height(titleBarHeight),
			style.Padding(0, 10),
			style.PaddingRight(func() float32 { return 10 + tbSig.Get().Right }),
			style.Gap(4),
			style.Align(style.Center),
			style.Background(cbPageBg),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(cbBorder),
		).Children(func() {
			// Tabs + new-tab button inside a flex container so many tabs never
			// push the right-side collapse button off-screen.
			ui.Row().Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Height(titleBarHeight),
				style.Gap(4),
				style.Align(style.Center),
				style.Overflow(style.ClipX),
			).Children(func() {
				selected := ui.NewSelector(b.activeID)
				ui.For(b.tabsSig, func(t *builtinTab) string { return t.id }, func(tab *builtinTab) {
					id := tab.id
					isAct := func() bool { return selected.Is(id) }
					ui.Row().Style(
						style.Height(28),
						style.MinWidth(76),
						// Keep the other tabs in place when a page changes title.
						style.Basis(200),
						style.Shrink(1),
						style.Padding(0, 6, 0, 10),
						style.Gap(6),
						style.Align(style.Center),
						style.Radius(8),
						style.Cursor(style.CursorPointer),
						style.BorderWidth(1),
						style.Background(func() style.Color {
							if isAct() {
								return cbTabActiveBg
							}
							return style.Transparent
						}),
						style.BorderColor(func() style.Color {
							if isAct() {
								return cbBorder
							}
							return style.Transparent
						}),
						style.Shadow(func() style.BoxShadow {
							if isAct() {
								return cbTabShadow
							}
							return style.BoxShadow{}
						}),
						style.Hover(style.Background(cbHover)),
					).OnClick(func() {
						b.activateTab(id)
					}).Children(func() {
						ui.DynamicOn(tab.busy.Get, func(loading bool) {
							if loading {
								ui.Spinner().Style(style.Width(12), style.Height(12))
							} else if tab.owner == "agent" {
								dotColor := func() style.Color {
									switch b.bannerMode.Get() {
									case "takeover":
										return cbOk
									case "waiting":
										return cbAmber
									default:
										return cbAccent
									}
								}
								ui.Box().Style(
									style.Width(7),
									style.Height(7),
									style.Radius(4),
									style.NoShrink(true),
									style.Background(dotColor),
								)
							} else {
								ui.Icon(icoGlobe).Style(style.Width(13), style.Height(13), style.NoShrink(true), style.TextColor(cbMuted))
							}
						})
						ui.Text(&tab.caption).Style(
							style.Basis(0),
							style.Grow(1),
							style.FontSize(12),
							// Keep text metrics stable when switching tabs. Selection
							// changes paint only, without reshaping every clipped title.
							style.FontWeight(style.Medium),
							style.TextColor(func() style.Color {
								if isAct() {
									return cbText
								}
								return cbText2
							}),
							style.SingleLine(true),
							style.Ellipsis("…"),
							style.MinWidth(0),
							style.Shrink(1),
						).TooltipTruncated().
							TooltipPlacement(ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: 4})
						ui.ButtonBase().
							Label("关闭标签页").
							Style(
								style.Width(18),
								style.Height(18),
								style.HitSlop(4, 2),
								style.Radius(5),
								style.NoShrink(true),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Background(style.Transparent),
								style.TextColor(cbMuted),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(cbHover), style.TextColor(cbText)),
							).
							OnClick(func() {
								b.closeTabByUser(id)
							}).
							Children(func() {
								ui.Icon(icoClose).Style(style.Width(11), style.Height(11))
							})
					})
				})
				ghostIconButton(icoPlus, 14, "新建标签页", func() {
					go func() { _ = b.OpenUserTab("about:blank") }()
				})
				ui.Spacer().DragWindow()
			})
			ghostIconButton(icoPanelClose, 15, "收起内置浏览器", func() {
				b.panelOpen.Set(false)
			})
		})

		// 2. Navigation & URL Bar — borderless ghost icons + Safari/Arc capsule field.
		ui.Row().Style(
			style.Width(style.Fill),
			style.Height(40),
			style.Padding(0, 10),
			style.Gap(4),
			style.Align(style.Center),
			style.Background(cbSurface),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(cbBorder),
		).Children(func() {
			ghostIconButton(icoBack, 15, "后退", func() {
				if t := b.activeTab(); t != nil {
					t.wv.Page().GoBack()
				}
			})
			ghostIconButton(icoForward, 15, "前进", func() {
				if t := b.activeTab(); t != nil {
					t.wv.Page().GoForward()
				}
			})
			ghostIconButton(icoReload, 13.5, "刷新页面", func() {
				if t := b.activeTab(); t != nil {
					t.wv.Page().Reload()
				}
			})

			// Sleek capsule URL input
			ui.Row().Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Height(28),
				style.Padding(0, 10),
				style.Gap(6),
				style.Align(style.Center),
				style.Radius(8),
				style.Overflow(style.Clip),
				style.Background(cbFieldBg),
				style.BorderWidth(1),
				style.BorderColor(style.Transparent),
				style.FocusWithin(
					style.Background(cbSurface),
					style.BorderColor(cbAccent),
				),
			).Children(func() {
				ui.Icon(func() *ui.SVG {
					if strings.HasPrefix(b.urlText.Get(), "https://") {
						return icoLock
					}
					return icoGlobe
				}).Style(style.Width(12), style.Height(12), style.NoShrink(true), style.TextColor(cbMuted))
				ui.TextInputBase(b.urlText).
					Placeholder("输入网址…").
					OnSubmit(func() {
						raw := strings.TrimSpace(b.urlText.Get())
						if raw == "" {
							return
						}
						if !strings.Contains(raw, "://") {
							raw = "https://" + raw
						}
						if t := b.activeTab(); t != nil {
							_ = t.wv.Page().LoadURL(raw)
						} else {
							go func() { _ = b.OpenUserTab(raw) }()
						}
					}).
					Style(
						style.Grow(1),
						style.MinWidth(0),
						style.FontSize(12),
						style.LineHeight(1.25),
						style.TextColor(cbText),
						style.PlaceholderColor(cbMuted),
						style.Background(style.Transparent),
						style.BorderWidth(0),
						style.Padding(0),
					)
			})

			// Send current page context & screenshot to chat composer
			ui.ButtonBase().
				Label("引用到对话").
				Tooltip("将当前页面上下文与截图引用到对话").
				Style(
					style.Height(28),
					style.Padding(0, 10),
					style.Gap(5),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Background(cbAccentSoft),
					style.TextColor(cbAccentText),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(cbAccentSoftHover)),
				).
				OnClick(func() {
					b.sendActivePageToChat()
				}).
				Children(func() {
					ui.Icon(icoSendChat).Style(style.Width(13), style.Height(13))
					ui.Text("引用").Style(style.FontSize(12), style.FontWeight(style.Medium), style.SingleLine(true))
				})

			ghostIconButton(icoExternal, 14, "在系统浏览器中打开", func() {
				if t := b.activeTab(); t != nil {
					if u := t.wv.Page().URL(); strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
						go mygo.Shell.OpenExternal(u)
					}
				}
			})
			ghostIconButton(icoDevTools, 14, "开发者工具", func() {
				if t := b.activeTab(); t != nil {
					t.wv.Page().ToggleDevTools()
				}
			})
		})

		// 2.5 OAuth WebView-block notice banner (shown automatically when Google
		// Sign-In is detected in WKWebView and Chrome is installed on this Mac/PC).
		ui.Dynamic(func() {
			hint := b.oauthHint.Get()
			if hint == "" || !b.chromeAvailable() {
				return
			}
			ui.Row().Style(
				style.Width(style.Fill),
				style.Height(36),
				style.Padding(0, 10),
				style.Gap(8),
				style.Align(style.Center),
				style.Background(cbAmberBg),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(cbAmberBorder),
			).Children(func() {
				ui.Box().Style(
					style.Width(7),
					style.Height(7),
					style.Radius(4),
					style.NoShrink(true),
					style.Background(cbAmber),
				)
				ui.Text(hint).Style(
					style.Grow(1),
					style.MinWidth(0),
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(cbAmberText),
					style.SingleLine(true),
					style.Ellipsis("…"),
				)
				ui.ButtonBase().
					Label("用 Chrome 登录").
					Tooltip("一键切换到真实 Chrome 窗口继续登录，完成后自动交还给 Agent").
					Style(
						style.Height(24),
						style.Padding(0, 10),
						style.Gap(4),
						style.Radius(6),
						style.NoShrink(true),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(cbAccent),
						style.TextColor(style.Hex("#FFFFFF")),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(cbAccentHover)),
					).
					OnClick(func() {
						go b.triggerChromeHandoff()
					}).
					Children(func() {
						ui.Icon(icoExternal).Style(style.Width(12), style.Height(12))
						ui.Text("用 Chrome 登录").Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.SingleLine(true))
					})
				ghostIconButton(icoClose, 12, "关闭提示", func() {
					b.oauthHint.Set("")
				})
			})
		})

		// 3. Active Native 60fps WebView
		ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.Background(cbSurface)).Children(func() {
			ui.Dynamic(func() {
				if wv := b.activeWV.Get(); wv != nil {
					ui.WebView(wv).Style(style.Width(style.Fill), style.Height(style.Fill))
				} else {
					ui.Column().Style(
						style.Width(style.Fill),
						style.Height(style.Fill),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Gap(10),
						style.Padding(24),
					).Children(func() {
						ui.Box().Style(
							style.Width(44),
							style.Height(44),
							style.Radius(12),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Background(cbPageBg),
							style.BorderWidth(1),
							style.BorderColor(cbBorder),
						).Children(func() {
							ui.Icon(icoGlobe).Style(style.Width(20), style.Height(20), style.TextColor(cbMuted))
						})
						ui.Text("Crewbase 内置浏览器").Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(cbText))
						ui.Text("输入网址直接浏览，或让 Agent 在这里实时操作页面").Style(style.FontSize(12), style.TextColor(cbMuted))
					})
				}
			})
		})

		// 4. Live Agent / Waiting / Takeover Status Strip — refined light/dark
		// native surface matching Crewbase's palette (never a harsh dark slab).
		ui.DynamicOn(b.bannerMode.Get, func(mode string) {
			if mode == "" {
				return
			}
			var bg, border, dot, txt style.Color
			switch mode {
			case "waiting":
				bg, border, dot, txt = cbAmberBg, cbAmberBorder, cbAmber, cbAmberText
			case "takeover":
				bg, border, dot, txt = cbOkBg, cbOkBorder, cbOk, cbOkText
			default:
				bg, border, dot, txt = cbPageBg, cbBorder, cbAccent, cbText2
			}
			ui.Row().Style(
				style.Width(style.Fill),
				style.Height(40),
				style.Padding(0, 12),
				style.Gap(8),
				style.Align(style.Center),
				style.Background(bg),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(border),
			).Children(func() {
				ui.Box().Style(
					style.Width(8),
					style.Height(8),
					style.Radius(4),
					style.NoShrink(true),
					style.Background(dot),
				)
				// Keep the controls mounted. Replacing just the text node
				// reuses cached layouts when switching back to a tab.
				ui.Dynamic(func() {
					ui.Text(b.bannerText.Get()).Style(
						style.Grow(1),
						style.MinWidth(0),
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(txt),
						style.SingleLine(true),
						style.Ellipsis("…"),
					)
				})
				if (mode == "waiting" || mode == "takeover") && b.chromeAvailable() {
					ui.ButtonBase().
						Label("用 Chrome 登录").
						Tooltip("切换到真实 Chrome 窗口继续（完整支持 Google / 第三方 OAuth 登录）").
						Style(
							style.Height(26),
							style.Padding(0, 9),
							style.Gap(4),
							style.Radius(7),
							style.NoShrink(true),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Background(cbSurface),
							style.TextColor(cbText),
							style.BorderWidth(1),
							style.BorderColor(cbBorder),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(cbHover)),
						).
						OnClick(func() {
							go b.triggerChromeHandoff()
						}).
						Children(func() {
							ui.Icon(icoExternal).Style(style.Width(12), style.Height(12))
							ui.Text("Chrome 登录").Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.SingleLine(true))
						})
				}
				label, icon, size := "停止并接管", icoHand, float32(13)
				fill, hover, text := cbDangerSoft, cbDangerSoftHover, cbDangerText
				padding := float32(10)
				switch mode {
				case "waiting":
					label, padding = "接管浏览器", 11
					fill, hover, text = cbAccent, cbAccentHover, style.Hex("#FFFFFF")
				case "takeover":
					label, padding = "还给 Agent", 11
					icon, size = icoPlay, 12
					fill, hover, text = cbOk, cbOkHover, style.Hex("#FFFFFF")
				}
				ui.ButtonBase().
					Label(label).
					Style(
						style.Height(26),
						style.Padding(0, padding),
						style.Gap(5),
						style.Radius(7),
						style.NoShrink(true),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(fill),
						style.TextColor(text),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(hover)),
					).
					OnClick(func() {
						// Same-mode tab switches reuse this button.
						ag := b.bannerAg.Peek()
						if ag == "" {
							return
						}
						if mode == "takeover" {
							go b.Handback(ag)
						} else {
							go b.Takeover(ag, "desktop")
						}
					}).
					Children(func() {
						ui.Icon(icon).Style(style.Width(size), style.Height(size))
						ui.Text(label).Style(style.FontSize(12), style.FontWeight(style.Medium), style.SingleLine(true))
					})
			})
		})
	})
}

// ---- builtinPage: implements browser.Page + browser.VisualPage ----

type builtinPage struct {
	b   *builtinBrowser
	tab *builtinTab
}

func evalJSON(ctx context.Context, pg *mygo.Page, expr string) (json.RawMessage, error) {
	code := "return JSON.stringify(await (async () => (" + expr + "))())"
	res, err := pg.EvalContext(ctx, code)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return json.RawMessage("null"), nil
	}
	switch v := res.(type) {
	case string:
		if v == "" || v == "undefined" {
			return json.RawMessage("null"), nil
		}
		return json.RawMessage(v), nil
	default:
		return json.Marshal(v)
	}
}

func (p *builtinPage) Navigate(ctx context.Context, rawURL string) error {
	done := make(chan struct{})
	p.tab.mu.Lock()
	p.tab.loadDone = done
	p.tab.loading = true
	p.tab.mu.Unlock()
	if err := p.tab.wv.Page().LoadURL(rawURL); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		return nil
	}
}

func (p *builtinPage) Back(ctx context.Context) error {
	pg := p.tab.wv.Page()
	if !pg.CanGoBack() {
		return errors.New("there is no previous page")
	}
	pg.GoBack()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(250 * time.Millisecond):
		return nil
	}
}

func (p *builtinPage) Eval(ctx context.Context, expr string, out any) error {
	raw, err := evalJSON(ctx, p.tab.wv.Page(), expr)
	if err != nil || out == nil {
		return err
	}
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	return json.Unmarshal(raw, out)
}

func (p *builtinPage) Click(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, button: 0, buttons: 1 };
		el.dispatchEvent(new PointerEvent('pointerdown', opts));
		el.dispatchEvent(new MouseEvent('mousedown', opts));
		if (typeof el.focus === 'function') try { el.focus(); } catch {}
		el.dispatchEvent(new PointerEvent('pointerup', opts));
		el.dispatchEvent(new MouseEvent('mouseup', opts));
		if (typeof el.click === 'function') el.click();
		else el.dispatchEvent(new MouseEvent('click', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Hover(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f };
		el.dispatchEvent(new PointerEvent('pointerover', opts));
		el.dispatchEvent(new PointerEvent('pointerenter', opts));
		el.dispatchEvent(new MouseEvent('mouseover', opts));
		el.dispatchEvent(new MouseEvent('mouseenter', opts));
		el.dispatchEvent(new MouseEvent('mousemove', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) DoubleClick(ctx context.Context, x, y float64) error {
	if err := p.Click(ctx, x, y); err != nil {
		return err
	}
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, detail: 2 };
		el.dispatchEvent(new MouseEvent('dblclick', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) RightClick(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, button: 2, buttons: 2 };
		el.dispatchEvent(new MouseEvent('mousedown', opts));
		el.dispatchEvent(new MouseEvent('mouseup', opts));
		el.dispatchEvent(new MouseEvent('contextmenu', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) InsertText(ctx context.Context, text string) error {
	b, _ := json.Marshal(text)
	expr := fmt.Sprintf(`((txt) => {
		const el = document.activeElement;
		if (!el) return false;
		if (el.isContentEditable) {
			document.execCommand('insertText', false, txt);
			return true;
		}
		if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
			const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
			const desc = Object.getOwnPropertyDescriptor(proto, 'value');
			if (desc && desc.set) desc.set.call(el, txt);
			else el.value = txt;
			el.dispatchEvent(new Event('input', { bubbles: true }));
			el.dispatchEvent(new Event('change', { bubbles: true }));
			return true;
		}
		return false;
	})(%s)`, string(b))
	return p.Eval(ctx, expr, nil)
}

func isSpecialKey(k string) bool {
	switch k {
	case "Enter", "Tab", "Backspace", "Delete", "Escape",
		"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
		"Home", "End", "PageUp", "PageDown":
		return true
	}
	return false
}

func (p *builtinPage) Key(ctx context.Context, key string) error {
	b, _ := json.Marshal(key)
	expr := fmt.Sprintf(`((k) => {
		const el = document.activeElement || document.body;
		if (!el) return false;
		const opts = { key: k, code: k, bubbles: true, cancelable: true };
		el.dispatchEvent(new KeyboardEvent('keydown', opts));
		if (k === 'Enter') {
			el.dispatchEvent(new KeyboardEvent('keypress', opts));
			if (el.form && typeof el.form.requestSubmit === 'function') {
				try { el.form.requestSubmit(); } catch {}
			}
		}
		el.dispatchEvent(new KeyboardEvent('keyup', opts));
		return true;
	})(%s)`, string(b))
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Scroll(ctx context.Context, x, y, dy float64) error {
	expr := fmt.Sprintf(`(() => {
		const el = (%f > 0 || %f > 0) ? document.elementFromPoint(%f, %f) : null;
		let target = el;
		while (target && target !== document.body && target !== document.documentElement) {
			const st = getComputedStyle(target);
			if ((st.overflowY === 'auto' || st.overflowY === 'scroll') && target.scrollHeight > target.clientHeight) {
				target.scrollBy({ top: %f, behavior: 'smooth' });
				return true;
			}
			target = target.parentElement;
		}
		window.scrollBy({ top: %f, behavior: 'smooth' });
		return true;
	})()`, x, y, x, y, dy, dy)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Screenshot(_ context.Context) ([]byte, error) {
	return p.tab.wv.CapturePage()
}

func (p *builtinPage) Location(ctx context.Context) (string, string, error) {
	var v []string
	if err := p.Eval(ctx, `[location.href, document.title]`, &v); err == nil && len(v) == 2 {
		return v[0], v[1], nil
	}
	p.tab.mu.Lock()
	defer p.tab.mu.Unlock()
	return p.tab.url, p.tab.title, nil
}

func (p *builtinPage) SetViewport(_ context.Context, width, _ int) error {
	if width >= 320 && width <= 1200 {
		p.b.onUI(func() { p.b.panelWidth.Set(float32(width)) })
	}
	return nil
}

func (p *builtinPage) Diagnostics(ctx context.Context) (browser.Diagnostics, error) {
	var d browser.Diagnostics
	if err := p.Eval(ctx, `window.__crewbaseDrainDiag ? window.__crewbaseDrainDiag() : {}`, &d); err != nil {
		return browser.Diagnostics{}, nil
	}
	return d, nil
}

func (p *builtinPage) SetAgentStatus(ctx context.Context, label string, x, y float64, showCursor bool) {
	if p.tab.agentID != "" && label != "" {
		p.b.mu.Lock()
		changed := p.b.stepLabels[p.tab.agentID] != label
		p.b.stepLabels[p.tab.agentID] = label
		p.b.mu.Unlock()
		if changed {
			p.b.syncActiveUI()
		}
	}
	overlayLabel := label
	if strings.HasPrefix(label, "waiting:") {
		overlayLabel = ""
		showCursor = false
	}
	b, _ := json.Marshal(overlayLabel)
	expr := fmt.Sprintf(`window.__crewbaseSetOverlay && window.__crewbaseSetOverlay(%s, %f, %f, %t)`, string(b), x, y, showCursor)
	_ = p.Eval(ctx, expr, nil)
}

var _ browser.Browser = (*builtinBrowser)(nil)
var _ browser.HostFilter = (*builtinBrowser)(nil)
var _ browser.TabbedBrowser = (*builtinBrowser)(nil)
var _ browser.VisualPage = (*builtinPage)(nil)
