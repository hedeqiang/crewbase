package main

import (
	"log/slog"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	builtinPopupInitialTitle = "登录"
	pendingPopupTTL          = 10 * time.Second
)

// dangerousDownloadExts are blocked automatically on untrusted pages.
var dangerousDownloadExts = map[string]bool{
	".dmg": true, ".pkg": true, ".app": true, ".exe": true, ".msi": true,
	".bat": true, ".cmd": true, ".com": true, ".scr": true, ".vbs": true,
	".vbe": true, ".js": true, ".jse": true, ".mjs": true, ".sh": true,
	".command": true, ".ps1": true, ".svg": true, ".html": true, ".htm": true,
}

type popupCtx struct {
	owner         string
	agentID       string
	sess          *mygo.Session
	userInitiated bool
	createdAt     time.Time
}

func (b *builtinBrowser) prunePendingPopupsLocked(now time.Time) {
	if len(b.pendingPopups) == 0 {
		return
	}
	kept := b.pendingPopups[:0]
	for _, p := range b.pendingPopups {
		if now.Sub(p.createdAt) <= pendingPopupTTL {
			kept = append(kept, p)
		}
	}
	clear(b.pendingPopups[len(kept):])
	b.pendingPopups = kept
}

func (b *builtinBrowser) isPendingPopupWindow(w *mygo.Window) bool {
	if w == nil {
		return false
	}
	if b.s != nil && w == b.s.window() {
		return false
	}
	pg := w.Page()
	if pg == nil {
		return false
	}
	if w.Title() != builtinPopupInitialTitle {
		return false
	}
	if ua := pg.UserAgent(); ua != "" && ua != builtinBrowserUserAgent() {
		return false
	}
	return true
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
			now := time.Now()
			b.mu.Lock()
			b.prunePendingPopupsLocked(now)
			b.pendingPopups = append(b.pendingPopups, &popupCtx{
				owner:         owner,
				agentID:       agentID,
				sess:          sess,
				userInitiated: req.UserInitiated,
				createdAt:     now,
			})
			b.mu.Unlock()
			return &mygo.WindowOptions{
				Title:  builtinPopupInitialTitle,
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
	if !b.isPendingPopupWindow(w) {
		return
	}
	now := time.Now()
	b.mu.Lock()
	b.prunePendingPopupsLocked(now)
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
