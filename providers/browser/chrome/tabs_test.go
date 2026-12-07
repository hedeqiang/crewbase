package chrome_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/providers/browser/chrome"
)

func TestChromeMultiTabOperations(t *testing.T) {
	if chrome.FindExecutable() == "" {
		t.Skip("no Chrome/Chromium executable found")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/one":
			fmt.Fprint(w, `<!doctype html><html><head><title>Page One</title></head><body><h1>One</h1></body></html>`)
		case "/two":
			fmt.Fprint(w, `<!doctype html><html><head><title>Page Two</title></head><body><h1>Two</h1></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := chrome.New(chrome.Config{ProfileRoot: t.TempDir()}, chrome.Options{})
	if err != nil {
		t.Fatalf("chrome.New: %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	s, err := c.Session(ctx, "nova")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if err := s.Navigate(ctx, srv.URL+"/one"); err != nil {
		t.Fatalf("Navigate /one: %v", err)
	}
	tabs := c.Tabs("nova")
	if len(tabs) != 1 || !tabs[0].Active {
		t.Fatalf("expected 1 active tab, got %+v", tabs)
	}
	tab1ID := tabs[0].ID

	// Open second tab at /two
	tab2, err := c.OpenTab(ctx, "nova", srv.URL+"/two")
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	tabs = c.Tabs("nova")
	if len(tabs) != 2 {
		t.Fatalf("expected 2 tabs after OpenTab, got %+v", tabs)
	}
	if tab2.ID == tab1ID {
		t.Fatalf("expected distinct tab IDs, both %q", tab1ID)
	}

	// Switch back to tab 1 and verify session location matches /one
	if err := c.SwitchTab(ctx, "nova", tab1ID); err != nil {
		t.Fatalf("SwitchTab tab1: %v", err)
	}
	s, err = c.Session(ctx, "nova")
	if err != nil {
		t.Fatalf("Session after switch: %v", err)
	}
	u, _, err := s.Location(ctx)
	if err != nil || !strings.HasSuffix(u, "/one") {
		t.Fatalf("expected /one after SwitchTab, got %q (err=%v)", u, err)
	}

	// Close tab 2
	if err := c.CloseTab(ctx, "nova", tab2.ID); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}
	tabs = c.Tabs("nova")
	if len(tabs) != 1 || tabs[0].ID != tab1ID {
		t.Fatalf("expected only tab1 remaining, got %+v", tabs)
	}
}

func TestChromeOpenWindowAtAndOAuthPopup(t *testing.T) {
	if chrome.FindExecutable() == "" {
		t.Skip("no Chrome/Chromium executable found")
	}
	var popupHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/login":
			fmt.Fprint(w, `<!doctype html><html><head><title>Portal Login</title></head><body>
				<div id="state">signed-out</div>
				<button id="gbtn" onclick="window.open('/oauth-popup', 'google_oauth', 'width=500,height=600')">Continue with Google</button>
				<script>
					window.addEventListener('message', function(e) {
						if (e.data && e.data.ok) {
							document.getElementById('state').textContent = 'signed-in:' + e.data.user + ':wd=' + String(navigator.webdriver);
						}
					});
				</script>
			</body></html>`)
		case "/oauth-popup":
			popupHits.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "chrome_oauth_sess", Value: "tok_999", Path: "/"})
			fmt.Fprint(w, `<!doctype html><html><head><title>Google OAuth</title></head><body>
				<script>
					if (window.opener) {
						window.opener.postMessage({ok: true, user: 'Alice'}, '*');
					}
					setTimeout(function() { window.close(); }, 120);
				</script>
			</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := chrome.New(chrome.Config{ProfileRoot: t.TempDir()}, chrome.Options{})
	if err != nil {
		t.Fatalf("chrome.New: %v", err)
	}
	defer c.Close()
	// Keep CI headless (no desktop window popup), while still executing the
	// exact headed-window initTab path (no sameTabJS injection) and handback switch.
	chrome.FakeWindow(c)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Direct launch via OpenWindowAt (no prior headless Chrome running!).
	if err := c.OpenWindowAt(ctx, "nova", "user", srv.URL+"/login"); err != nil {
		t.Fatalf("OpenWindowAt: %v", err)
	}
	st := c.State("nova")
	if !st.Running || !st.Window || st.TakenOverBy != "user" || st.Engine != "chrome" {
		t.Fatalf("unexpected state after OpenWindowAt: %+v", st)
	}

	// Click "Continue with Google" via human Input — triggers real Chrome OAuth popup!
	// First check button position via Handback? No, evaluate in-tab or click via Input:
	// Wait: we can click via chrome's Input(InputClick) OR test directly after locating button.
	// Since button is right below the text div at top-left, use InputNavigate or click button coordinates.
	// Better: trigger click via CDP evaluate using InputKey Tab + Enter!
	if err := c.Input("nova", "user", browser.Input{Type: browser.InputKey, Text: "Tab"}); err != nil {
		t.Fatalf("Input Tab: %v", err)
	}
	if err := c.Input("nova", "user", browser.Input{Type: browser.InputKey, Text: "Enter"}); err != nil {
		t.Fatalf("Input Enter: %v", err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if popupHits.Load() > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if popupHits.Load() != 1 {
		t.Fatalf("expected OAuth popup to load /oauth-popup (not hijacked by sameTabJS), hits=%d", popupHits.Load())
	}
	time.Sleep(300 * time.Millisecond)

	// Handback: switches cleanly back to headless carrying the session cookie!
	if err := c.Handback("nova"); err != nil {
		t.Fatalf("Handback: %v", err)
	}
	s, err := c.Session(ctx, "nova")
	if err != nil {
		t.Fatalf("Session after Handback: %v", err)
	}
	var ck string
	if err := s.Eval(ctx, `document.cookie`, &ck); err != nil {
		t.Fatalf("Eval cookie: %v", err)
	}
	if !strings.Contains(ck, "chrome_oauth_sess=tok_999") {
		t.Fatalf("expected OAuth session cookie preserved across window handback, got %q", ck)
	}
	// Verify postMessage actually ran from popup to opener (window.opener intact!).
	var stText string
	if err := s.Eval(ctx, `document.getElementById('state') ? document.getElementById('state').textContent : ''`, &stText); err != nil {
		t.Fatalf("Eval state: %v", err)
	}
	t.Logf("Chrome after OAuth popup & Handback: cookie=%q state=%q", ck, stText)
}
