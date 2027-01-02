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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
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

type builtinTab struct {
	id      string
	owner   string // "agent" | "user"
	agentID string // "" for user tabs
	wv      *mygo.WebView

	mu       sync.Mutex
	url      string
	title    string
	loading  bool
	closed   bool
	loadDone chan struct{}

	// Only the UI thread publishes to these bindings.
	caption ui.Signal[string]
	busy    ui.Signal[bool]
	mode    ui.Signal[string] // "" | "agent" | "waiting" | "takeover"
}

func (t *builtinTab) closeForDestroy() {
	t.mu.Lock()
	t.closed = true
	t.loading = false
	if t.loadDone != nil {
		select {
		case <-t.loadDone:
		default:
			close(t.loadDone)
		}
	}
	t.mu.Unlock()
}

func (t *builtinTab) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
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

	mu             sync.Mutex
	uiQueued       bool
	tabsDirty      bool
	dirtyTab       *builtinTab
	panelOpenVal   bool
	panelOpenDirty bool
	bannerAgVal    string
	onUIFn         func(func()) // optional test hook overriding win.Update/RunOnMain
	hasChrome      bool
	handoffChrome  func(agentID, rawURL string) error
	nextTabSeq     atomic.Uint64
	tabs           []*builtinTab
	active         string
	lastURLTab     string
	lastURLVal     string
	agentTabs      map[string]string            // agentID → active tab ID
	filters        map[string]func(string) bool // agentID → host allowlist
	stepLabels     map[string]string            // agentID → latest step pill
	sessions       map[string]*mygo.Session     // sessionName → persistent session
	pendingPopups  []*popupCtx                  // FIFO queue for App.OnWindowCreated popup wiring
	popups         map[*mygo.Window]struct{}    // open popup windows for cleanup on Chrome handoff
	offWinCreated  func()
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

func (b *builtinBrowser) setPanelOpenOnUI(open bool) {
	b.mu.Lock()
	b.panelOpenVal = open
	b.panelOpenDirty = false
	b.mu.Unlock()
	if b.panelOpen.Peek() != open {
		b.panelOpen.Set(open)
	}
}

func (b *builtinBrowser) setPanelOpen(open bool) {
	b.mu.Lock()
	b.panelOpenVal = open
	b.panelOpenDirty = true
	b.mu.Unlock()
	b.onUI(func() {
		b.mu.Lock()
		want := b.panelOpenVal
		syncOpen := b.panelOpenDirty
		b.panelOpenDirty = false
		b.mu.Unlock()
		if syncOpen && b.panelOpen.Peek() != want {
			b.panelOpen.Set(want)
		}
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
	if len(list) == 0 {
		return
	}
	b.onUI(func() {
		for _, w := range list {
			w.Close()
		}
	})
}

func (b *builtinBrowser) triggerChromeHandoff() {
	b.mu.Lock()
	fn := b.handoffChrome
	fallbackAg := b.bannerAgVal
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
		ag = fallbackAg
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
	wasOpen := b.panelOpenVal
	curActive := b.findTabLocked(b.active)
	if activate || b.active == "" || !wasOpen || curActive == nil || curActive.owner == "agent" {
		b.active = id
	}
	b.panelOpenVal = true
	b.panelOpenDirty = true
	b.mu.Unlock()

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

func (b *builtinBrowser) agentModeLocked(agentID string) string {
	if agentID == "" {
		return ""
	}
	if holder, _ := b.ctl.Holder(agentID); holder != "" {
		return "takeover"
	}
	if strings.HasPrefix(b.stepLabels[agentID], "waiting:") {
		return "waiting"
	}
	return "agent"
}

func (b *builtinBrowser) destroyTabs(tabs ...*builtinTab) {
	for _, t := range tabs {
		if t != nil {
			t.closeForDestroy()
		}
	}
	b.mu.Lock()
	b.tabsDirty = true
	if len(b.tabs) == 0 {
		b.panelOpenVal = false
		b.panelOpenDirty = true
	}
	b.mu.Unlock()
	// Detach activeWV and tab list on the UI thread before destroying any WebView.
	b.onUI(func() {
		b.applyUI()
		for _, t := range tabs {
			if t != nil && t.wv != nil {
				t.wv.Destroy()
			}
		}
	})
}

func (b *builtinBrowser) applyUI() {
	type tabModePair struct {
		tab  *builtinTab
		mode string
	}
	b.mu.Lock()
	refresh, dirty := b.tabsDirty, b.dirtyTab
	syncPanelOpen, wantPanelOpen := b.panelOpenDirty, b.panelOpenVal
	b.uiQueued, b.tabsDirty, b.dirtyTab, b.panelOpenDirty = false, false, nil, false
	activeID := b.active
	act := b.findTabLocked(activeID)
	var list []*builtinTab
	if refresh {
		list = slices.Clone(b.tabs)
	}
	tabModes := make([]tabModePair, 0, len(b.tabs))
	for _, t := range b.tabs {
		if t.owner == "agent" && t.agentID != "" {
			tabModes = append(tabModes, tabModePair{tab: t, mode: b.agentModeLocked(t.agentID)})
		}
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
			bMode = b.agentModeLocked(act.agentID)
			switch bMode {
			case "takeover":
				bText = "你正在控制浏览器 · 完成后交还给 Agent"
			case "waiting":
				reason := strings.TrimSpace(strings.TrimPrefix(b.stepLabels[act.agentID], "waiting:"))
				if reason == "" {
					bText = "Agent 正在等待你接管此页面"
				} else {
					bText = "等待你接管：" + reason
				}
			default:
				lbl := b.stepLabels[act.agentID]
				if lbl == "" {
					lbl = "Agent 正在使用内置浏览器"
				}
				bText = lbl
			}
		}
	}
	b.bannerAgVal = bAgent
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
	if syncPanelOpen && wantPanelOpen != b.panelOpen.Peek() {
		b.panelOpen.Set(wantPanelOpen)
	}
	for _, tm := range tabModes {
		if tm.mode != tm.tab.mode.Peek() {
			tm.tab.mode.Set(tm.mode)
		}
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
	b.setPanelOpen(true)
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
	b.mu.Unlock()
	b.destroyTabs(removed...)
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
		if t.wv != nil {
			go func(wv *mygo.WebView) {
				_, _ = wv.Page().Eval(`window.__crewbaseSetOverlay && window.__crewbaseSetOverlay('', 0, 0, false)`)
			}(t.wv)
		}
	}
	b.mu.Unlock()
	b.setPanelOpen(true)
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
	}
	if b.activeTabForAgentLocked(agentID) == nil {
		delete(b.stepLabels, agentID)
	}
	if b.active == tabID {
		if len(b.tabs) > 0 {
			b.active = b.tabs[len(b.tabs)-1].id
		} else {
			b.active = ""
		}
	}
	b.mu.Unlock()
	b.destroyTabs(tab)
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
	b.setPanelOpen(open)
	if open {
		b.mu.Lock()
		empty := len(b.tabs) == 0
		b.mu.Unlock()
		if empty {
			go func() { _ = b.OpenUserTab("about:blank") }()
		}
	}
}

func (b *builtinBrowser) SidePanelOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.panelOpenVal
}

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
	var agentID string
	var lastForAgent bool
	if tab.owner == "agent" && tab.agentID != "" {
		agentID = tab.agentID
		if b.agentTabs[agentID] == id {
			delete(b.agentTabs, agentID)
		}
		if b.activeTabForAgentLocked(agentID) == nil {
			lastForAgent = true
			delete(b.stepLabels, agentID)
		}
	}
	if b.active == id {
		if len(b.tabs) > 0 {
			b.active = b.tabs[max(0, idx-1)].id
		} else {
			b.active = ""
		}
	}
	b.mu.Unlock()
	if lastForAgent {
		_ = b.ctl.End(agentID)
	}
	b.destroyTabs(tab)
	if agentID != "" {
		b.changed(b.State(agentID))
	}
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

var _ browser.Browser = (*builtinBrowser)(nil)
var _ browser.HostFilter = (*builtinBrowser)(nil)
var _ browser.TabbedBrowser = (*builtinBrowser)(nil)
