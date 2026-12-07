package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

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
			sb.tabsSig.Set(tc.tabs)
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
