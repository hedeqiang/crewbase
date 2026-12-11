package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	web "github.com/hedeqiang/crewbase/apps/web"
	"github.com/hedeqiang/crewbase/features/relay"
)

const proxyTokenSentinel = "crewbase-mobile-keychain"

// LocalProxy runs on 127.0.0.1:<ephemeral> inside the mobile app process:
//   - Serves the embedded Crewbase React SPA (apps/web/dist) with 0ms latency.
//   - Proxies /api/* (including SSE /api/events) to the active paired host over
//     LAN HTTP(S) or an E2E-encrypted Relay WebSocket tunnel, injecting the
//     Keychain Bearer token in Go so the real token never touches WebKit storage.
type LocalProxy struct {
	store  *HostStore
	static fs.FS

	ln     net.Listener
	srv    *http.Server
	origin string

	mu          sync.Mutex
	relayHostID string
	relayClient *relay.Client
}

func startLocalProxy(store *HostStore, staticFS fs.FS) (*LocalProxy, error) {
	if staticFS == nil && web.Available() {
		staticFS = web.Dist
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &LocalProxy{
		store:  store,
		static: staticFS,
		ln:     ln,
		origin: "http://" + ln.Addr().String(),
	}
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("mobile proxy stopped", "err", err)
		}
	}()
	return p, nil
}

func (p *LocalProxy) Origin() string { return p.origin }

func (p *LocalProxy) Close() {
	p.ResetRelay()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(ctx)
}

// ResetRelay tears down any cached E2E relay tunnel (called on host switch or network change).
func (p *LocalProxy) ResetRelay() {
	p.mu.Lock()
	cl := p.relayClient
	p.relayClient = nil
	p.relayHostID = ""
	p.mu.Unlock()
	if cl != nil {
		cl.Close()
	}
}

func (p *LocalProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Proxy all Crewbase API & health endpoints to the active remote host.
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/healthz" {
		p.serveAPI(w, r)
		return
	}
	p.serveStatic(w, r)
}

func (p *LocalProxy) serveStatic(w http.ResponseWriter, r *http.Request) {
	if p.static == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:system-ui;padding:24px"><h3>Crewbase Mobile</h3><p>Web assets not embedded. Run <code>pnpm --dir apps/web run build</code> first.</p></body></html>`))
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" {
		clean = "index.html"
	}
	if f, err := p.static.Open(clean); err == nil {
		st, statErr := f.Stat()
		_ = f.Close()
		if statErr == nil && !st.IsDir() {
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(http.FS(p.static)).ServeHTTP(w, r)
			return
		}
	}
	// SPA fallback to index.html
	b, err := fs.ReadFile(p.static, "index.html")
	if err != nil {
		http.Error(w, "UI unavailable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func (p *LocalProxy) serveAPI(w http.ResponseWriter, r *http.Request) {
	host, ok := p.store.Active()
	if !ok {
		writeProxyJSONError(w, http.StatusServiceUnavailable, "no_host", "尚未连接 Crewbase 主机，请先扫码配对或添加主机。")
		return
	}
	token := p.store.Token(host.ID)
	if host.Mode == "relay" {
		p.serveRelayAPI(w, r, host, token)
		return
	}
	p.serveLANAPI(w, r, host, token)
}

func (p *LocalProxy) serveLANAPI(w http.ResponseWriter, r *http.Request, host HostProfile, token string) {
	target, err := url.Parse(host.URL)
	if err != nil {
		writeProxyJSONError(w, http.StatusBadGateway, "bad_host", "主机地址无效："+err.Error())
		return
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			// Replace sentinel query/header token with the real Keychain Bearer token.
			if token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+token)
				if q := pr.Out.URL.Query(); q.Get("token") == proxyTokenSentinel {
					q.Set("token", token)
					pr.Out.URL.RawQuery = q.Encode()
				}
			}
		},
		FlushInterval: -1, // instant chunk flush for SSE (/api/events)
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			writeProxyJSONError(rw, http.StatusBadGateway, "host_unreachable", "无法连接主机："+err.Error())
		},
	}
	rp.ServeHTTP(w, r)
}

func (p *LocalProxy) dialRelay(ctx context.Context, host HostProfile) (*relay.Client, error) {
	p.mu.Lock()
	if p.relayClient != nil && p.relayHostID == host.ID && !p.relayClient.Closed() {
		cl := p.relayClient
		p.mu.Unlock()
		return cl, nil
	}
	old := p.relayClient
	p.relayClient = nil
	p.relayHostID = ""
	p.mu.Unlock()
	if old != nil {
		old.Close()
	}

	pub, err := decodeB64URL(host.HostKey)
	if err != nil {
		return nil, fmt.Errorf("无效的中继公钥：%w", err)
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := relay.Connect(dctx, host.URL, host.HostID, pub)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.relayClient = cl
	p.relayHostID = host.ID
	p.mu.Unlock()
	return cl, nil
}

func (p *LocalProxy) serveRelayAPI(w http.ResponseWriter, r *http.Request, host HostProfile, token string) {
	cl, err := p.dialRelay(r.Context(), host)
	if err != nil {
		writeProxyJSONError(w, http.StatusBadGateway, "relay_unreachable", "中继隧道连接失败："+err.Error())
		return
	}
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(r.Body, 50<<20))
	}
	hdrs := map[string]string{}
	for _, k := range []string{"Content-Type", "Accept", "Last-Event-ID"} {
		if v := r.Header.Get(k); v != "" {
			hdrs[k] = v
		}
	}
	if token != "" {
		hdrs["Authorization"] = "Bearer " + token
	}
	reqPath := r.URL.Path
	if rawQ := r.URL.RawQuery; rawQ != "" {
		if q, err := url.ParseQuery(rawQ); err == nil && q.Get("token") == proxyTokenSentinel && token != "" {
			q.Set("token", token)
			rawQ = q.Encode()
		}
		reqPath += "?" + rawQ
	}

	flusher, _ := w.(http.Flusher)
	headSent := false
	err = cl.DoStream(r.Context(), r.Method, reqPath, hdrs, body, func(status int, rh map[string]string) {
		headSent = true
		for k, v := range rh {
			if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
				continue
			}
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		if flusher != nil {
			flusher.Flush()
		}
	}, func(chunk []byte) error {
		if _, werr := w.Write(chunk); werr != nil {
			return werr
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	})
	if err != nil && !headSent && !errors.Is(err, context.Canceled) {
		p.ResetRelay()
		writeProxyJSONError(w, http.StatusBadGateway, "relay_error", "中继请求中断："+err.Error())
	}
}

// ProbeActive checks reachability and round-trip latency against the active host.
func (p *LocalProxy) ProbeActive(ctx context.Context) (ok bool, latencyMs int64, tier string, errMsg string) {
	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, "GET", p.origin+"/api/whoami", nil)
	if err != nil {
		return false, 0, "", err.Error()
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return false, 0, "", err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	ms := time.Since(t0).Milliseconds()
	if resp.StatusCode >= 400 {
		return false, ms, "", extractAPIError(b)
	}
	var who struct {
		Tier string `json:"tier"`
	}
	_ = json.Unmarshal(b, &who)
	return true, ms, who.Tier, ""
}

// FetchPendingApprovals reads currently waiting approval requests from the active host
// so the native mobile shell can update the app badge and show local alerts.
func (p *LocalProxy) FetchPendingApprovals(ctx context.Context) (count int, latestTitle string, latestID string, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", p.origin+"/api/approvals", nil)
	if err != nil {
		return 0, "", "", err
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body struct {
		Approvals []struct {
			ID     string `json:"id"`
			Tool   string `json:"tool"`
			Reason string `json:"reason"`
			Agent  string `json:"agent"`
		} `json:"approvals"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return 0, "", "", err
	}
	count = len(body.Approvals)
	if count > 0 {
		a := body.Approvals[0]
		latestID = a.ID
		latestTitle = strings.TrimSpace(a.Agent + " · " + a.Tool)
		if a.Reason != "" {
			latestTitle = a.Reason
		}
	}
	return count, latestTitle, latestID, nil
}

func writeProxyJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}
