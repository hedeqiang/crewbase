package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/capabilities/browser"
)

func TestBuiltinBrowserIconsSupported(t *testing.T) {
	icons := map[string]*ui.SVG{
		"back":       icoBack,
		"forward":    icoForward,
		"reload":     icoReload,
		"plus":       icoPlus,
		"close":      icoClose,
		"panelClose": icoPanelClose,
		"lock":       icoLock,
		"globe":      icoGlobe,
		"sendChat":   icoSendChat,
		"external":   icoExternal,
		"devTools":   icoDevTools,
		"hand":       icoHand,
		"play":       icoPlay,
	}
	for name, svg := range icons {
		if svg == nil {
			t.Fatalf("icon %q is nil", name)
		}
		if u := svg.Unsupported(); len(u) > 0 {
			t.Errorf("icon %q has unsupported SVG elements: %v", name, u)
		}
	}
}

func setBrowserTestTabs(sb *builtinBrowser, items []browser.TabInfo) {
	for _, item := range items {
		sb.tabs = append(sb.tabs, &builtinTab{
			id: item.ID, owner: item.Owner, agentID: item.Agent,
			title: item.Title, url: item.URL, loading: item.Loading,
		})
	}
	sb.onUIFn = func(fn func()) { fn() }
	sb.syncUI()
}

func TestBuiltinBrowserChromeRender(t *testing.T) {
	dumpDir := os.Getenv("CREWBASE_DUMP_UI_DIR")
	cases := []struct {
		name  string
		mode  string
		text  string
		url   string
		tabs  []browser.TabInfo
		theme *ui.Theme
	}{
		{
			name:  "light-waiting",
			mode:  "waiting",
			text:  "等待你接管：X 登录页已打开，请登录后交还控制",
			url:   "https://x.com/i/flow/login",
			theme: ui.LightTheme(),
			tabs: []browser.TabInfo{
				{ID: "t1", Title: "X - The Everything App", URL: "https://x.com/i/flow/login", Active: true, Owner: "agent"},
				{ID: "t2", Title: "GitHub · crewbase", URL: "https://github.com/hedeqiang/crewbase", Active: false, Owner: "user"},
			},
		},
		{
			name:  "light-takeover",
			mode:  "takeover",
			text:  "你正在控制浏览器 · 完成后交还给 Agent",
			url:   "https://x.com/i/flow/login",
			theme: ui.LightTheme(),
			tabs: []browser.TabInfo{
				{ID: "t1", Title: "X - The Everything App", URL: "https://x.com/i/flow/login", Active: true, Owner: "agent"},
			},
		},
		{
			name:  "light-agent",
			mode:  "agent",
			text:  "正在打开 https://x.com/i/flow/login",
			url:   "https://x.com/i/flow/login",
			theme: ui.LightTheme(),
			tabs: []browser.TabInfo{
				{ID: "t1", Title: "X - The Everything App", URL: "https://x.com/i/flow/login", Active: true, Owner: "agent"},
			},
		},
		{
			name:  "dark-waiting",
			mode:  "waiting",
			text:  "等待你接管：X 登录页已打开，请登录后交还控制",
			url:   "https://x.com/i/flow/login",
			theme: ui.DarkTheme(),
			tabs: []browser.TabInfo{
				{ID: "t1", Title: "X - The Everything App", URL: "https://x.com/i/flow/login", Active: true, Owner: "agent"},
				{ID: "t2", Title: "GitHub · crewbase", URL: "https://github.com/hedeqiang/crewbase", Active: false, Owner: "user"},
			},
		},
		{
			name:  "light-many-tabs",
			mode:  "agent",
			text:  "正在浏览文档页",
			url:   "https://antigravity.google/docs/browser/",
			theme: ui.LightTheme(),
			tabs: []browser.TabInfo{
				{ID: "t1", Title: "X - The Everything App", URL: "https://x.com", Active: true, Owner: "agent"},
				{ID: "t2", Title: "GitHub · hedeqiang/crewbase", URL: "https://github.com", Active: false, Owner: "user"},
				{ID: "t3", Title: "Antigravity Browser Docs", URL: "https://antigravity.google/docs/browser/", Active: false, Owner: "user"},
				{ID: "t4", Title: "MyGo 1.0 Release Notes", URL: "https://mygo.run", Active: false, Owner: "user"},
				{ID: "t5", Title: "Tailwind / CSS Reference", URL: "https://developer.mozilla.org", Active: false, Owner: "user"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
			defer sb.closeListeners()
			setBrowserTestTabs(sb, tc.tabs)
			if len(tc.tabs) > 0 {
				sb.activeID.Set(tc.tabs[0].ID)
			}
			sb.urlText.Set(tc.url)
			sb.bannerMode.Set(tc.mode)
			sb.bannerText.Set(tc.text)
			sb.bannerAg.Set("nova")

			img := ui.Render(func() {
				ui.Themed(tc.theme).Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					sb.sideBrowserView()
				})
			}, 520, 420, 2)
			if img == nil || img.Bounds().Dx() == 0 {
				t.Fatalf("empty render for %s", tc.name)
			}
			if dumpDir != "" {
				_ = os.MkdirAll(dumpDir, 0o755)
				p := filepath.Join(dumpDir, "browser-"+tc.name+".png")
				f, err := os.Create(p)
				if err != nil {
					t.Fatalf("create %s: %v", p, err)
				}
				if err := png.Encode(f, img); err != nil {
					_ = f.Close()
					t.Fatalf("encode %s: %v", p, err)
				}
				_ = f.Close()
			}
		})
	}
}

func TestBrowserPanelCollapse(t *testing.T) {
	const width, drag = 1200, 80
	const openWidth = width - defaultBrowserWidth - 1 // split divider
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	builds := 0
	workspace := &ui.TestWebView{}
	tt := ui.NewTester(func() {
		sb.workspaceView(func() {
			builds++
			ui.WebView(workspace).Label("Workspace").Style(style.Width(style.Fill), style.Height(style.Fill))
		})
	}, width, 780)
	defer tt.Close()
	checkWidth := func(want float32) {
		t.Helper()
		tt.Frame()
		if r, ok := tt.Find("Workspace"); !ok || r.W != want {
			t.Fatalf("workspace bounds = %+v, want width %v", r, want)
		}
		// Check the embedded page's input region too. A stale placement
		// could let it intercept clicks meant for the browser panel.
		if tt.WebViewAt(ui.Point{X: want - 10, Y: 300}) != workspace {
			t.Fatalf("workspace no longer receives input at width %v", want)
		}
		if sb.panelOpen.Peek() && tt.WebViewAt(ui.Point{X: want + 10, Y: 300}) == workspace {
			t.Fatalf("workspace overlaps browser at width %v", want)
		}
	}
	checkWidth(width)
	sb.panelOpen.Set(true)
	checkWidth(openWidth)
	divider, ok := tt.Find("Divider")
	if !ok {
		t.Fatal("no divider in open workspace")
	}
	from := divider.Center()
	tt.Drag(from, ui.Point{X: from.X + drag, Y: from.Y})
	checkWidth(openWidth + drag)
	if err := tt.Focus("输入网址…"); err != nil {
		t.Fatal(err)
	}
	sb.panelOpen.Set(false)
	checkWidth(width)
	if _, ok := tt.Find("输入网址…"); ok || tt.Focused("输入网址…") || tt.Focused("Divider") {
		t.Fatal("collapsed browser still visible or focused")
	}
	tt.Type("x")
	if got := sb.urlText.Peek(); got != "" {
		t.Fatalf("hidden address bar accepted input %q", got)
	}
	tt.Resize(minWindowWidth, 780)
	sb.panelOpen.Set(true)
	checkWidth(480) // minimum main pane width
	for _, label := range []string{"收起内置浏览器", "开发者工具"} {
		if r, ok := tt.Find(label); !ok || r.X+r.W > minWindowWidth {
			t.Errorf("%s clipped at minimum window width: %+v", label, r)
		}
	}
	// Tiling and display scaling can constrain the content below the
	// nominal minimum. The browser controls must stay on screen.
	const tiled = minWindowWidth - 60
	tt.Resize(tiled, 780)
	checkWidth(tiled - minBrowserWidth - 1)
	if r, ok := tt.Find("收起内置浏览器"); !ok || r.X+r.W > tiled {
		t.Fatalf("browser controls outside tiled window: %+v", r)
	}
	tt.Resize(width, 780)
	checkWidth(openWidth + drag)
	if err := tt.Click("收起内置浏览器"); err != nil {
		t.Fatal(err)
	}
	checkWidth(width)
	if builds != 1 {
		t.Fatalf("workspace built %d times, want once", builds)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reactive reads in workspace: %v", u)
	}
}

func TestBrowserCoalescesQueuedUpdates(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	var pending []func()
	sb.onUIFn = func(fn func()) { pending = append(pending, fn) }
	flush := func() {
		t.Helper()
		if len(pending) != 1 {
			t.Fatalf("queued %d window updates, want one", len(pending))
		}
		pending[0]()
		pending = nil
	}
	sb.tabs = []*builtinTab{
		{id: "a", owner: "user", url: "https://a.example"},
		{id: "b", owner: "user", url: "https://b.example"},
	}
	sb.active = "a"
	sb.syncUI()
	sb.activateTab("b")
	sb.tabs[1].title = "B"
	sb.syncTabUI(sb.tabs[1])
	flush()
	items := sb.tabsSig.Peek()
	if len(items) != 2 || items[1].caption.Peek() != "B" || sb.activeID.Peek() != "b" || sb.urlText.Peek() != sb.tabs[1].url {
		t.Fatal("queued update lost the latest tab metadata or selection")
	}
	sb.urlText.Set("draft")
	sb.syncActiveUI()
	flush()
	if sb.urlText.Peek() != "draft" {
		t.Fatal("status update replaced the address being edited")
	}
	sb.activateTab("a")
	flush()
	if sb.activeID.Peek() != "a" || &sb.tabsSig.Peek()[0] != &items[0] {
		t.Fatal("selecting a tab rebuilt the tab list")
	}
	sb.activateTab("b")
	sb.tabs[0].title = "A"
	sb.syncTabUI(sb.tabs[0])
	flush()
	if items[0].caption.Peek() != "A" || sb.activeID.Peek() != "b" {
		t.Fatal("a pending selection suppressed a metadata update")
	}
	if &sb.tabsSig.Peek()[0] != &items[0] {
		t.Fatal("a title update replaced the tab list")
	}

	sb.urlText.Set("draft")
	a, b := sb.tabs[0], sb.tabs[1]
	a.loading = true
	sb.syncTabUI(a)
	b.title = "New title"
	sb.syncTabUI(b)
	flush()
	if !a.busy.Peek() || b.caption.Peek() != "New title" || sb.urlText.Peek() != "draft" {
		t.Fatal("concurrent tab updates lost changes or replaced the address being edited")
	}

	// A late event from a closed tab must not restore it.
	sb.tabs = sb.tabs[1:]
	sb.syncUI()
	sb.syncTabUI(a)
	flush()
	if got := sb.tabsSig.Peek(); len(got) != 1 || got[0] != b {
		t.Fatal("a queued event restored a closed tab")
	}
}

func TestBrowserTabTitleTooltip(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	const long = "Documentation for managing agents and tools in the workspace"
	setBrowserTestTabs(sb, []browser.TabInfo{
		{ID: "one", Title: long, Owner: "user"},
		{ID: "two", Title: "Go", Owner: "user"},
	})
	sb.activeID.Set("one")
	tt := ui.NewTester(sb.sideBrowserView, defaultBrowserWidth, 420)
	defer tt.Close()
	tt.Frame()
	hover := func(title string, want int) {
		t.Helper()
		r, ok := tt.Find(title)
		if !ok {
			t.Fatalf("missing tab %q", title)
		}
		tt.MoveTo(r.Center())
		tt.Advance(time.Second)
		if n := strings.Count(strings.Join(tt.Texts(), "\n"), title); n != want {
			t.Fatalf("title %q appears %d times on hover, want %d", title, n, want)
		}
	}
	hover(long, 2) // tab and tooltip
	hover("Go", 1)
	before, _ := tt.Find("Go")
	sb.tabs[0].title = "Docs"
	sb.syncTabUI(sb.tabs[0])
	tt.Frame()
	if after, ok := tt.Find("Go"); !ok || after != before {
		t.Fatal("changing one page title moved the next tab")
	}
	hover("Docs", 1)
}

func BenchmarkBrowserPanelToggle(b *testing.B) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	setBrowserTestTabs(sb, []browser.TabInfo{
		{ID: "one", Title: "Workspace", Owner: "user"},
		{ID: "two", Title: "Documentation for agents and tools", Owner: "agent"},
	})
	sb.activeID.Set("one")
	tt := ui.NewTester(func() {
		sb.workspaceView(func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
		})
	}, 1200, 780)
	defer tt.Close()
	tt.Frame()
	b.ReportAllocs()
	for b.Loop() {
		sb.panelOpen.Set(true)
		tt.Frame()
		sb.panelOpen.Set(false)
		tt.Frame()
	}
}

// Exercise the native tab strip with a full row of open tabs. Include
// signal publication and layout, but no network or WebKit navigation.
func BenchmarkBrowserTabTitle(b *testing.B) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	sb.onUIFn = func(fn func()) { fn() }
	for i := range 12 {
		id := fmt.Sprintf("tab-%d", i)
		sb.tabs = append(sb.tabs, &builtinTab{id: id, owner: "user", title: id})
	}
	sb.active = sb.tabs[0].id
	sb.syncUI()
	tt := ui.NewTester(sb.sideBrowserView, 1200, 780)
	defer tt.Close()
	tt.Frame()

	tab := sb.tabs[1]
	titles := [...]string{"Inbox (1)", "Inbox (2)"}
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i ^= 1
		tab.title = titles[i]
		sb.syncTabUI(tab)
		tt.Frame()
	}
	if _, ok := tt.Find(titles[i]); !ok {
		b.Fatal("background tab title did not update")
	}
}

func BenchmarkBrowserTabSwitch(b *testing.B) {
	benchmarkBrowserTabSwitch(b, "user")
}

func BenchmarkBrowserAgentTabSwitch(b *testing.B) {
	benchmarkBrowserTabSwitch(b, "agent")
}

func benchmarkBrowserTabSwitch(b *testing.B, owner string) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	sb.onUIFn = func(fn func()) { fn() }
	for i := range 12 {
		id := fmt.Sprintf("tab-%d", i)
		tab := &builtinTab{id: id, owner: owner, title: id, url: "https://example.com/" + id}
		if owner == "agent" {
			tab.agentID = id
			sb.stepLabels[id] = "正在浏览 " + id
		}
		sb.tabs = append(sb.tabs, tab)
	}
	sb.active = sb.tabs[0].id
	sb.syncUI()
	tt := ui.NewTester(sb.sideBrowserView, 1200, 780)
	defer tt.Close()
	tt.Frame()
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i = (i + 1) % len(sb.tabs)
		sb.activateTab(sb.tabs[i].id)
		tt.Frame()
	}
	if sb.activeID.Peek() != sb.tabs[i].id || sb.urlText.Peek() != sb.tabs[i].url {
		b.Fatal("active tab or address was not updated")
	}
}

func TestBuiltinBrowserTabSwitchingAndHitTargets(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()

	// Wire synchronous UI updates for ui.NewTester (no live NSWindow).
	var tester *ui.Tester
	sb.onUIFn = func(fn func()) {
		fn()
		if tester != nil {
			tester.Frame()
		}
	}

	sb.tabs = []*builtinTab{
		{id: "tab-1", owner: "agent", agentID: "nova", url: "https://x.com/i/flow/login", title: "X Login"},
		{id: "tab-2", owner: "user", url: "https://github.com/hedeqiang/crewbase", title: "GitHub"},
		{id: "tab-3", owner: "user", url: "about:blank", title: "新标签页"},
	}
	sb.active = "tab-1"
	sb.syncUI()

	tester = ui.NewTester(func() {
		ui.Themed(ui.LightTheme()).Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sb.sideBrowserView()
		})
	}, 520, 420)

	// Guard against style.LineHeight multiplier regression: URL TextInput must
	// stay strictly inside the toolbar (height <= 32px, Y >= 36px) and never
	// overlap the tab strip above it.
	if ub, ok := tester.Find("输入网址…"); ok {
		if ub.H > 32 || ub.Y < 36 {
			t.Fatalf("URL input bounds overlap tab strip: %+v (expected Y>=36, H<=32)", ub)
		}
	}

	// Click Tab 2 -> switches active tab and updates URL bar.
	// Tester.Click also verifies hit-testing (fails if anything overlaps the tab).
	if err := tester.Click("GitHub"); err != nil {
		t.Fatalf("click Tab 2: %v", err)
	}
	if got := sb.activeID.Peek(); got != "tab-2" {
		t.Fatalf("after clicking Tab 2: activeID = %q, want tab-2", got)
	}
	if got := sb.urlText.Peek(); got != "https://github.com/hedeqiang/crewbase" {
		t.Fatalf("after clicking Tab 2: urlText = %q", got)
	}

	// Click Tab 3 (about:blank) -> switches active tab and clears URL bar.
	if err := tester.Click("新标签页"); err != nil {
		t.Fatalf("click Tab 3: %v", err)
	}
	if got := sb.activeID.Peek(); got != "tab-3" {
		t.Fatalf("after clicking Tab 3: activeID = %q, want tab-3", got)
	}
	if got := sb.urlText.Peek(); got != "" {
		t.Fatalf("after clicking blank Tab 3: urlText = %q, want empty", got)
	}

	// Click Tab 1 -> switches back and restores X Login URL.
	if err := tester.Click("X Login"); err != nil {
		t.Fatalf("click Tab 1: %v", err)
	}
	if got := sb.activeID.Peek(); got != "tab-1" {
		t.Fatalf("after clicking Tab 1: activeID = %q, want tab-1", got)
	}
	if got := sb.urlText.Peek(); got != "https://x.com/i/flow/login" {
		t.Fatalf("after clicking Tab 1: urlText = %q", got)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reactive reads in sideBrowserView: %v", u)
	}
}

func TestBrowserBannerFollowsActiveAgent(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	sb.onUIFn = func(fn func()) { fn() }
	for _, id := range []string{"one", "two"} {
		sb.tabs = append(sb.tabs, &builtinTab{id: id, owner: "agent", agentID: id, title: id})
		if _, err := sb.ctl.Begin(id, "desktop"); err != nil {
			t.Fatal(err)
		}
	}
	sb.active = "one"
	sb.syncUI()
	tt := ui.NewTester(sb.sideBrowserView, 560, 420)
	defer tt.Close()
	tt.Frame()
	before, ok := tt.AccessNamed("还给 Agent")
	if !ok {
		t.Fatal("missing handback button")
	}
	sb.activateTab("two")
	tt.Frame()
	if after, ok := tt.AccessNamed("还给 Agent"); !ok || after.ID != before.ID {
		t.Fatal("switching between agents in the same mode rebuilt the handback button")
	}

	// Handback runs in a goroutine. Apply its UI update on the test thread.
	updates := make(chan func(), 1)
	sb.onUIFn = func(fn func()) { updates <- fn }
	if err := tt.Click("还给 Agent"); err != nil {
		t.Fatal(err)
	}
	select {
	case apply := <-updates:
		apply()
		tt.Frame()
	case <-time.After(2 * time.Second):
		t.Fatal("handback did not update the banner")
	}
	if sb.State("one").TakenOverBy != "desktop" || sb.State("two").TakenOverBy != "" {
		t.Fatal("handback targeted the wrong agent")
	}
	if _, ok := tt.AccessNamed("停止并接管"); !ok {
		t.Fatal("missing takeover button after handback")
	}
	sb.bannerText.Set("正在查看文档")
	tt.Frame()
	if _, ok := tt.Find("正在查看文档"); !ok {
		t.Fatal("agent progress did not update in place")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reactive reads in the banner: %v", u)
	}
}

func TestBuiltinBrowserOAuthPopupAndHumanControl(t *testing.T) {
	if ua := builtinBrowserUserAgent(); !strings.Contains(ua, "Safari/") && !strings.Contains(ua, "Chrome/") {
		t.Fatalf("unexpected desktop browser user agent: %q", ua)
	}

	popupCases := []struct {
		name string
		req  mygo.WindowOpenRequest
		want bool
	}{
		{
			name: "explicit popup dimensions",
			req:  mygo.WindowOpenRequest{URL: "https://example.com/step", Width: 500, Height: 600},
			want: true,
		},
		{
			name: "blank popup for JS location assignment",
			req:  mygo.WindowOpenRequest{URL: "about:blank"},
			want: true,
		},
		{
			name: "Google accounts sign-in",
			req:  mygo.WindowOpenRequest{URL: "https://accounts.google.com/o/oauth2/v2/auth?client_id=abc"},
			want: true,
		},
		{
			name: "Apple ID sign-in",
			req:  mygo.WindowOpenRequest{URL: "https://appleid.apple.com/auth/authorize?client_id=x"},
			want: true,
		},
		{
			name: "custom enterprise SSO with OAuth query params",
			req:  mygo.WindowOpenRequest{URL: "https://id.corp.example/login?client_id=123&redirect_uri=https://app.example/cb"},
			want: true,
		},
		{
			name: "normal external target=_blank article link",
			req:  mygo.WindowOpenRequest{URL: "https://github.com/hedeqiang/crewbase", FrameName: "_blank"},
			want: false,
		},
	}
	for _, tc := range popupCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldOpenAsPopup(tc.req); got != tc.want {
				t.Fatalf("shouldOpenAsPopup(%+v) = %v, want %v", tc.req, got, tc.want)
			}
		})
	}

	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()

	login := sb.makeWindowOpenHandler("user", "", nil)(mygo.WindowOpenRequest{URL: "about:blank", UserInitiated: true})
	if login == nil || login.Page.SwipeNavigation {
		t.Fatal("login popups must open without swipe navigation")
	}

	if sb.isHumanAllowed("nova") {
		t.Fatal("expected autonomous agent tab not to bypass host filter initially")
	}
	sb.mu.Lock()
	sb.stepLabels["nova"] = "waiting:请登录 X"
	sb.mu.Unlock()
	if !sb.isHumanAllowed("nova") {
		t.Fatal("expected waiting takeover state to allow human OAuth/navigation")
	}
	sb.mu.Lock()
	sb.stepLabels["nova"] = "正在浏览"
	sb.mu.Unlock()
	if _, err := sb.ctl.Begin("nova", "user"); err != nil {
		t.Fatalf("ctl.Begin: %v", err)
	}
	if !sb.isHumanAllowed("nova") {
		t.Fatal("expected active takeover to allow human OAuth/navigation")
	}

	if !isWebViewBlockedAuthURL("https://accounts.google.com/v3/signin/identifier") {
		t.Fatal("expected accounts.google.com to be flagged as WebView-blocked OAuth")
	}
	if isWebViewBlockedAuthURL("https://x.com/i/flow/login") {
		t.Fatal("did not expect x.com to be flagged as WebView-blocked OAuth")
	}
}

func TestBuiltinBrowserChromeHandoffBannerAndButton(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()

	var tester *ui.Tester
	sb.onUIFn = func(fn func()) {
		fn()
		if tester != nil {
			tester.Frame()
		}
	}

	gotCh := make(chan [2]string, 1)
	sb.setChromeHandoff(true, func(agentID, rawURL string) error {
		gotCh <- [2]string{agentID, rawURL}
		return nil
	})
	sb.tabs = []*builtinTab{
		{id: "tab-1", owner: "agent", agentID: "nova", url: "https://x.com/i/flow/login", title: "X Login"},
	}
	sb.active = "tab-1"
	sb.stepLabels["nova"] = "waiting:请登录 X"
	sb.syncUI()
	sb.noteWebViewBlockedAuth("https://accounts.google.com/v3/signin")

	tester = ui.NewTester(func() {
		ui.Themed(ui.LightTheme()).Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sb.sideBrowserView()
		})
	}, 560, 420)

	if sb.oauthHint.Peek() == "" {
		t.Fatal("expected oauthHint banner when accounts.google.com is detected and Chrome is available")
	}
	if err := tester.Click("用 Chrome 登录"); err != nil {
		t.Fatalf("click 用 Chrome 登录: %v", err)
	}
	got := <-gotCh
	if got[0] != "nova" || got[1] != "https://x.com/i/flow/login" {
		t.Fatalf("handoffChrome got (%q, %q), want (nova, https://x.com/i/flow/login)", got[0], got[1])
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reactive reads with OAuth banner: %v", u)
	}
}

func TestBuiltinBrowserCloseLastAgentTabReleasesTakeoverAndWakesLoad(t *testing.T) {
	states := make(chan browser.State, 4)
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, func(st browser.State) {
		states <- st
	})
	defer sb.closeListeners()
	sb.onUIFn = func(fn func()) { fn() }

	loadCh := make(chan struct{})
	sb.tabs = []*builtinTab{
		{
			id:       "tab-1",
			owner:    "agent",
			agentID:  "nova",
			url:      "https://example.com",
			title:    "Example",
			loadDone: loadCh,
		},
	}
	sb.agentTabs["nova"] = "tab-1"
	sb.active = "tab-1"
	sb.stepLabels["nova"] = "waiting:please sign in"
	if _, err := sb.ctl.Begin("nova", "desktop"); err != nil {
		t.Fatalf("ctl.Begin: %v", err)
	}
	sb.setPanelOpen(true)
	if !sb.SidePanelOpen() {
		t.Fatal("expected SidePanelOpen to be true")
	}

	sb.closeTabByUser("tab-1")

	select {
	case <-loadCh:
	default:
		t.Fatal("expected closing tab to close loadDone channel")
	}
	if holder, _ := sb.ctl.Holder("nova"); holder != "" {
		t.Fatalf("expected takeover lock released, still held by %q", holder)
	}
	sb.mu.Lock()
	_, hasLabel := sb.stepLabels["nova"]
	sb.mu.Unlock()
	if hasLabel {
		t.Fatal("expected stepLabels cleared when last agent tab closes")
	}
	if sb.SidePanelOpen() {
		t.Fatal("expected SidePanelOpen false after last tab closes")
	}
	select {
	case st := <-states:
		if st.Running || st.TakenOverBy != "" {
			t.Fatalf("expected Running=false and TakenOverBy='', got %+v", st)
		}
	default:
		t.Fatal("expected state change broadcast on closeTabByUser")
	}
}

func TestBuiltinBrowserPerTabModeIsolation(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()
	sb.onUIFn = func(fn func()) { fn() }

	t1 := &builtinTab{id: "t1", owner: "agent", agentID: "a1", url: "https://a.example", title: "A"}
	t2 := &builtinTab{id: "t2", owner: "agent", agentID: "a2", url: "https://b.example", title: "B"}
	t3 := &builtinTab{id: "t3", owner: "user", url: "https://c.example", title: "C"}
	sb.tabs = []*builtinTab{t1, t2, t3}
	sb.active = "t3"
	sb.stepLabels["a1"] = "waiting:login"
	if _, err := sb.ctl.Begin("a2", "desktop"); err != nil {
		t.Fatalf("ctl.Begin: %v", err)
	}
	sb.syncUI()

	if got := t1.mode.Peek(); got != "waiting" {
		t.Fatalf("t1.mode = %q, want waiting", got)
	}
	if got := t2.mode.Peek(); got != "takeover" {
		t.Fatalf("t2.mode = %q, want takeover", got)
	}
	if got := sb.bannerMode.Peek(); got != "" {
		t.Fatalf("bannerMode on user tab = %q, want empty", got)
	}
}

func TestBuiltinBrowserPendingPopupsPruningAndFiltering(t *testing.T) {
	sb := newBuiltinBrowser(&shell{prefs: &prefs{}}, nil, nil)
	defer sb.closeListeners()

	now := time.Now()
	sb.mu.Lock()
	sb.pendingPopups = []*popupCtx{
		{owner: "user", createdAt: now.Add(-pendingPopupTTL - time.Second)},
		{owner: "agent", agentID: "nova", createdAt: now},
	}
	sb.mu.Unlock()

	// nil / non-popup window must not consume pendingPopups.
	sb.handleWindowCreated(nil)

	sb.mu.Lock()
	sb.prunePendingPopupsLocked(now)
	remaining := len(sb.pendingPopups)
	var agentID string
	if remaining == 1 {
		agentID = sb.pendingPopups[0].agentID
	}
	sb.mu.Unlock()

	if remaining != 1 || agentID != "nova" {
		t.Fatalf("remaining pendingPopups = %d (agent=%q), want 1 (agent=nova)", remaining, agentID)
	}
}
