package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/features/computertools"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestPermissionStatusNames(t *testing.T) {
	for status, want := range map[permissionflow.Status]string{
		permissionflow.Unknown:       "unknown",
		permissionflow.NotDetermined: "not-determined",
		permissionflow.Granted:       "granted",
		permissionflow.Denied:        "denied",
		permissionflow.Restricted:    "restricted",
	} {
		if got := statusName(status); got != want {
			t.Errorf("statusName(%v) = %q, want %q", status, got, want)
		}
	}
}

func newTestDaemon(t *testing.T, h http.Handler) *daemon {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &daemon{
		addr:    strings.TrimPrefix(srv.URL, "http://"),
		token:   "tok",
		changed: make(chan struct{}, 1),
		notes:   make(chan notify.Notification, 8),
	}
}

func authed(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no", http.StatusUnauthorized)
		return false
	}
	return true
}

// Attach mode: the "needs you" list comes from /api/agents and /api/approvals.
func TestNeedsAttached(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agents", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			fmt.Fprint(w, `{"agents":[{"id":"a1","name":"Kai","status":"waiting","detail":"approval:c1","statusSession":"s1"},
				{"id":"a2","name":"Mia","status":"waiting","detail":"takeover:登录 GitHub","statusSession":"s2"}]}`)
		}
	})
	mux.HandleFunc("/api/approvals", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			fmt.Fprint(w, `{"pending":[{"callId":"c1","session":"s1","agent":"a1","summary":"git push origin main","asked":"2026-01-01T00:00:00Z"}]}`)
		}
	})
	d := newTestDaemon(t, mux)
	ns, err := d.needs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 2 {
		t.Fatalf("needs = %+v", ns)
	}
	if ns[0].ID != "takeover:a2" || ns[1].ID != "approval:c1" {
		t.Fatalf("unexpected tray IDs: %v", ns)
	}
	got := map[string]string{}
	for _, n := range ns {
		got[n.Session] = n.Label
	}
	if got["s1"] != "Kai 等你批准：git push origin main" || got["s2"] != "Mia 等你接管浏览器：登录 GitHub" {
		t.Fatalf("labels = %v", got)
	}
}

func TestTrayMenuReadsLatestState(t *testing.T) {
	s := &shell{prefs: &prefs{}}
	initial := s.trayMenu(false)
	if !initial.ItemByID("needs").Disabled || initial.ItemByID("stop") != nil {
		t.Fatal("expected an empty queue and no computer-use controls")
	}
	s.prefs.KeepRunning = true
	s.cu = &computerUI{s: s, shown: []computertools.Live{{Agent: "kai", AppName: "Notes"}}}
	s.upd = &updates{st: updateState{State: updReady}}
	for i := range maxNeedItems + 1 {
		s.needs = append(s.needs, need{ID: fmt.Sprintf("approval:%d", i), Label: fmt.Sprint(i), Session: "same"})
	}
	menu := s.trayMenu(true)
	if !menu.ItemByID("login").Checked || !menu.ItemByID("keep-running").Checked || menu.ItemByID("updates").Label != tr("updRestart") {
		t.Fatal("menu did not pick up preferences or the staged update")
	}
	if menu.ItemByID("computer:kai") == nil || menu.ItemByID("stop").Accelerator != stopHotkey {
		t.Fatal("missing live computer-use controls")
	}
	if menu.ItemByID("needs").Disabled || menu.ItemByID("needs-more") == nil || menu.ItemByID(fmt.Sprintf("approval:%d", maxNeedItems)) != nil {
		t.Fatal("expected a capped queue with an overflow item")
	}

	s.needs = s.needs[1:]
	s.cu.shown = nil
	next := s.trayMenu(false)
	if next.ItemByID("needs").Submenu[0].ID != "approval:1" || next.ItemByID("approval:0") != nil || next.ItemByID("needs-more") != nil {
		t.Fatal("queue did not retain the IDs of remaining approvals")
	}
	if next.ItemByID("stop") != nil || next.ItemByID("login").Checked {
		t.Fatal("menu retained stale computer-use or login state")
	}
}

// Attach mode: SSE "notify" events become native notifications, and
// approval/status events signal a refresh.
func TestEventStream(t *testing.T) {
	d := newTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: hello\ndata: {}\n\n")
		fmt.Fprint(w, "event: notify\ndata: {\"id\":\"n1\",\"kind\":\"needs-you\",\"title\":\"Kai 等你批准\",\"body\":\"git push\",\"session\":\"s1\"}\n\n")
		fmt.Fprint(w, ": ping\n\n")
		fmt.Fprint(w, "event: approvals.changed\ndata: {}\n\n")
	}))
	if err := d.streamOnce(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("streamOnce = %v", err)
	}
	select {
	case n := <-d.notes:
		if n.Title != "Kai 等你批准" || n.Session != "s1" {
			t.Fatalf("notification = %+v", n)
		}
	default:
		t.Fatal("no notification")
	}
	select {
	case <-d.changed:
	default:
		t.Fatal("no change signal")
	}
}

func TestClip(t *testing.T) {
	if got := clip("  a   b\nc ", 10); got != "a b c" {
		t.Fatalf("clip = %q", got)
	}
	if got := clip(strings.Repeat("长", 50), 5); got != "长长长长…" {
		t.Fatalf("clip = %q", got)
	}
}

func TestTitleBarInsetsFollowPageAndPanel(t *testing.T) {
	bar := ui.NewSignal(ui.TitleBar{Height: 44, Left: 76, Bottom: 29})
	panel, doc := ui.NewSignal(false), ui.NewSignal(0)
	var sent []ui.TitleBar
	tt := ui.NewTester(func() {
		watchTitleBar(bar, panel, doc, func(tb ui.TitleBar) { sent = append(sent, tb) })
	}, 920, 720)
	defer tt.Close()
	tt.Frame()
	if len(sent) != 0 {
		t.Fatal("sent insets before the page was ready")
	}
	doc.Set(1)
	tt.Frame()
	panel.Set(true)
	tt.Frame()
	if len(sent) != 1 || sent[0] != bar.Peek() {
		t.Fatalf("opening a panel with no right inset sent redundant updates: %v", sent)
	}
	bar.Set(ui.TitleBar{Height: 44, Right: 120})
	tt.Frame()
	if len(sent) != 2 || sent[1].Right != 0 {
		t.Fatalf("browser did not take over the right inset: %v", sent)
	}
	panel.Set(false)
	tt.Frame()
	doc.Set(2)
	tt.Frame()
	bar.Set(ui.TitleBar{})
	tt.Frame()
	if len(sent) != 5 || sent[2].Right != 120 || sent[3] != sent[2] || sent[4] != (ui.TitleBar{}) {
		t.Fatalf("collapse, reload or fullscreen lost title bar state: %v", sent)
	}
}

func TestPreloadScript(t *testing.T) {
	js := preloadScript("http://127.0.0.1:7788", "0.1.0")
	for _, want := range []string{`location.origin !== "http://127.0.0.1:7788"`, `version: "0.1.0"`, "quit:", `workbenchReady:`, `call("WorkbenchReady")`, "openExternal:", "editDocument:", "openTerminal:", "panelTerminal:", "panelFind: true", "readReply:", "setBadge:", "pickFolder:", "updateState:", "onUpdate:", `window.mygo.on("crewbase:update"`, `window.mygo.on("crewbase:titlebar"`, "checkForUpdates:", "downloadUpdate:", "restartToUpdate:", "setAutoUpdate:", "keepRunning:", "setKeepRunning:", "permissions:", "requestPermission:", "openPermissionSettings:", `"Desktop." + m`, "openInBuiltInBrowser:", "toggleBuiltInBrowser:", "onBrowserContext:"} {
		if !strings.Contains(js, want) {
			t.Errorf("preload lacks %q", want)
		}
	}
	// the old update window's calls are gone
	for _, gone := range []string{"updates:", "setUpdatePrefs:"} {
		if strings.Contains(js, gone) {
			t.Errorf("preload still has %q", gone)
		}
	}
}

// After an update is installed, quitting closes agents in place instead of
// deferring the quit: a deferred (prevented) quit drops the updater's
// relaunch, and the app would quit without coming back.
func TestQuitAfterUpdateIsNotDeferred(t *testing.T) {
	h := kernel.NewHost(nil)
	s := &shell{}
	s.d = &daemon{host: h}
	s.updateInstalled.Store(true)
	e := &mygo.QuitEvent{}
	s.beforeQuit(e)
	if e.DefaultPrevented() {
		t.Fatal("quit was deferred: the relaunch into the update would be lost")
	}
	if !s.d.closed.Load() {
		t.Fatal("agents must be stopped before the quit goes on")
	}
}

// Regression test for desktop update-restart freeze: when host.Close hangs
// past the timeout in beforeQuit, a subsequent closeHostWithin (or OnQuit)
// must NEVER deadlock waiting on sync.Once.Do.
func TestCloseHostTimeoutDoesNotDeadlock(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	d := &daemon{
		closeFn: func() { <-release },
	}
	if ok := d.closeHostWithin(30 * time.Millisecond); ok {
		t.Fatal("expected first closeHostWithin to time out")
	}
	// Second call (e.g. from OnQuit) must also respect its timeout immediately
	// instead of blocking forever on sync.Once.Do.
	start := time.Now()
	if ok := d.closeHostWithin(20 * time.Millisecond); ok {
		t.Fatal("expected second closeHostWithin to time out")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("second closeHostWithin blocked for %v", elapsed)
	}
}

func TestComputerUILabels(t *testing.T) {
	l := computertools.Live{Agent: "kai", App: "com.apple.Notes", AppName: "备忘录"}
	if got := liveLabel("Kai", l); !strings.Contains(got, "Kai") || !strings.Contains(got, "备忘录") {
		t.Fatalf("label %q", got)
	}
	u := &computerUI{borders: map[string]*borderOverlay{}}
	if u.title() != "" || u.menuItems() != nil {
		t.Fatal("nothing shown while nobody operates")
	}
	u.shown = []computertools.Live{l, {Agent: "ada", App: "com.apple.TextEdit", AppName: "文本编辑"}}
	if got := u.title(); got != "● 备忘录 +1" {
		t.Fatalf("title %q", got)
	}
}

func TestParseBorderColor(t *testing.T) {
	if got, want := parseBorderColor("#ff00aa"), style.Hex("#ff00aa"); got != want {
		t.Fatalf("parseBorderColor(#ff00aa) = %+v, want %+v", got, want)
	}
	if got := parseBorderColor("not-a-color"); got != defaultBorderColor {
		t.Fatalf("parseBorderColor(invalid) = %+v, want default %+v", got, defaultBorderColor)
	}
	if got := parseBorderColor(""); got != defaultBorderColor {
		t.Fatalf("parseBorderColor(empty) = %+v, want default %+v", got, defaultBorderColor)
	}
}

func TestPickSystemLang(t *testing.T) {
	if got := pickSystemLang([]string{"zh-Hans-CN", "en-US"}); got != "zh" {
		t.Fatalf("zh-Hans-CN = %q, want zh", got)
	}
	if got := pickSystemLang([]string{"en-GB", "zh-Hans"}); got != "en" {
		t.Fatalf("en-GB = %q, want en", got)
	}
	if got := pickSystemLang([]string{"C", "POSIX", "C.UTF-8", "ja-JP"}); got != "en" {
		t.Fatalf("C/POSIX/ja-JP = %q, want en", got)
	}
	if got := pickSystemLang([]string{"", "C"}); got != "" {
		t.Fatalf("empty/C = %q, want empty", got)
	}
	// Verify systemLang() using mygo.App.PreferredLanguages() does not block before Run().
	if got := systemLang(); got != "zh" && got != "en" {
		t.Fatalf("systemLang() = %q", got)
	}
}
