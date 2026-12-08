package artideck

// Local loopback reverse proxy for embedding Artideck inside Crewbase's
// Settings › Artideck pane and Right Preview panel.
//
// Artideck's HTTP server sends `Content-Security-Policy: ... frame-ancestors 'none'`
// by default, which prevents direct iframe framing. This proxy binds to an
// ephemeral 127.0.0.1 port, forwards HTTP/SSE/WebSocket traffic strictly to
// Artideck's loopback server (resolved live from <serverHome>/server-info),
// and rewrites only `frame-ancestors` to allow loopback origins.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const frameAncestorsDirective = "frame-ancestors 'self' http://127.0.0.1:* http://localhost:*"

// serverInfo is the JSON written by Artideck to <serverHome>/server-info.
type serverInfo struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	Port      int    `json:"port"`
	BoardPort int    `json:"boardPort"`
	Version   string `json:"version"`
	PID       int    `json:"pid"`
	Host      string `json:"host"`
	URLHost   string `json:"urlHost"`
}

func (i serverInfo) upstreamHost() string {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(i.Host)), "[]")
	if h == "" || h == "localhost" {
		return "127.0.0.1"
	}
	return h
}

func (i serverInfo) validLoopback() bool {
	if i.Port < 1 || i.Port > 65535 || i.PID <= 0 {
		return false
	}
	h := strings.Trim(strings.ToLower(strings.TrimSpace(i.Host)), "[]")
	switch h {
	case "", "127.0.0.1", "localhost", "::1":
	default:
		return false
	}
	return pidAlive(i.PID)
}

func (i serverInfo) externalBase() string {
	if i.URL != "" {
		return strings.TrimRight(i.URL, "/")
	}
	uh := strings.Trim(strings.ToLower(strings.TrimSpace(i.URLHost)), "[]")
	if uh == "" {
		uh = "localhost"
	}
	return fmt.Sprintf("http://%s:%d", uh, i.Port)
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func readServerInfo(serverHome string) (serverInfo, bool) {
	b, err := os.ReadFile(filepath.Join(serverHome, "server-info"))
	if err != nil {
		return serverInfo{}, false
	}
	var info serverInfo
	if json.Unmarshal(b, &info) != nil || !info.validLoopback() {
		return serverInfo{}, false
	}
	return info, true
}

// embedProxy is a loopback HTTP reverse proxy rewriting CSP frame-ancestors.
type embedProxy struct {
	ln   net.Listener
	srv  *http.Server
	addr string // http://127.0.0.1:<port>
}

func startEmbedProxy(resolve func() (serverInfo, bool)) (*embedProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &embedProxy{
		ln:   ln,
		addr: "http://" + ln.Addr().String(),
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLoopbackOrigin(r.Header.Get("Origin")) {
			http.Error(w, "Forbidden origin", http.StatusForbidden)
			return
		}
		info, ok := resolve()
		if !ok {
			http.Error(w, "Artideck server is not running", http.StatusServiceUnavailable)
			return
		}
		target := &url.URL{
			Scheme: "http",
			Host:   net.JoinHostPort(info.upstreamHost(), strconv.Itoa(info.Port)),
		}
		upstreamOrigin := target.Scheme + "://" + target.Host
		rp := &httputil.ReverseProxy{
			FlushInterval: -1, // stream SSE events immediately
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				// Preserve Host matching the upstream loopback address so Artideck
				// accepts the request and builds consistent internal URLs.
				pr.Out.Host = target.Host
				if orig := pr.In.Header.Get("Origin"); orig != "" {
					if rw := rewriteLoopbackOrigin(orig, upstreamOrigin); rw != "" {
						pr.Out.Header.Set("Origin", rw)
					}
				}
				if ref := pr.In.Header.Get("Referer"); ref != "" {
					if rw := rewriteLoopbackReferer(ref, upstreamOrigin); rw != "" {
						pr.Out.Header.Set("Referer", rw)
					}
				}
				// Artideck rejects cross-port iframe loads when it sees
				// Sec-Fetch-Site: same-site / Sec-Fetch-Dest: iframe. Since we
				// already validated Origin is loopback, normalize Sec-Fetch-* to
				// match Artideck's own sidecar same-origin framing contract.
				if pr.In.Header.Get("Sec-Fetch-Site") != "" {
					pr.Out.Header.Set("Sec-Fetch-Site", "same-origin")
				}
				if strings.EqualFold(pr.In.Header.Get("Sec-Fetch-Dest"), "iframe") {
					pr.Out.Header.Set("Sec-Fetch-Dest", "document")
				}
			},
			ModifyResponse: func(resp *http.Response) error {
				resp.Header.Del("X-Frame-Options")
				if csps := resp.Header.Values("Content-Security-Policy"); len(csps) > 0 {
					resp.Header.Del("Content-Security-Policy")
					for _, v := range csps {
						if rw := rewriteCSP(v); rw != "" {
							resp.Header.Add("Content-Security-Policy", rw)
						}
					}
				}
				if loc := resp.Header.Get("Location"); loc != "" {
					if rw := rewriteLocation(loc, info, p.addr); rw != loc {
						resp.Header.Set("Location", rw)
					}
				}
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				http.Error(w, "Artideck upstream error: "+err.Error(), http.StatusBadGateway)
			},
		}
		rp.ServeHTTP(w, r)
	})
	p.srv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

func (p *embedProxy) close() {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(ctx)
}

// embedURL converts an Artideck local URL (e.g. http://localhost:27319/document/abc)
// or relative path into a proxy URL frameable inside Crewbase.
func (p *embedProxy) embedURL(raw string) string {
	if p == nil {
		return raw
	}
	if raw == "" || raw == "/" {
		return p.addr + "/"
	}
	if strings.HasPrefix(raw, "/") {
		return p.addr + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	h := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return raw
	}
	out := p.addr + u.EscapedPath()
	if u.EscapedPath() == "" {
		out += "/"
	}
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out
}

func rewriteCSP(csp string) string {
	parts := strings.Split(csp, ";")
	out := make([]string, 0, len(parts))
	seen := false
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		fields := strings.Fields(part)
		if len(fields) > 0 && strings.EqualFold(fields[0], "frame-ancestors") {
			if !seen {
				out = append(out, frameAncestorsDirective)
				seen = true
			}
			continue
		}
		out = append(out, part)
	}
	if !seen && len(out) > 0 {
		out = append(out, frameAncestorsDirective)
	}
	return strings.Join(out, "; ")
}

func rewriteLocation(loc string, info serverInfo, proxyBase string) string {
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "http" {
		return loc
	}
	port, _ := strconv.Atoi(u.Port())
	if port != info.Port {
		return loc
	}
	h := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return loc
	}
	out := strings.TrimRight(proxyBase, "/") + u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out
}

func isLoopbackHTTPURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return nil, false
	}
	h := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return nil, false
	}
	return u, true
}

func isAllowedLoopbackOrigin(origin string) bool {
	if origin == "" || origin == "null" {
		return true
	}
	u, ok := isLoopbackHTTPURL(origin)
	return ok && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func rewriteLoopbackOrigin(origin, upstreamOrigin string) string {
	if origin == "" || origin == "null" {
		return origin
	}
	if _, ok := isLoopbackHTTPURL(origin); ok {
		return upstreamOrigin
	}
	return origin
}

func rewriteLoopbackReferer(referer, upstreamOrigin string) string {
	u, ok := isLoopbackHTTPURL(referer)
	if !ok {
		return referer
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	out := upstreamOrigin + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out
}
