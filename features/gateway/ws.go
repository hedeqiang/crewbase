package gateway

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/coder/websocket"
)

// AcceptWS upgrades an HTTP connection to a WebSocket after validating the
// Origin header. Requests without an Origin header (native desktop/mobile/CLI
// clients), same-origin requests, loopback local origins, relay-tunneled
// requests, and explicitly allowlisted extraOrigins are permitted; untrusted
// third-party web origins are rejected with 403 Forbidden.
func AcceptWS(w http.ResponseWriter, r *http.Request, extraOrigins ...string) (*websocket.Conn, error) {
	if err := ValidateWSOrigin(r, extraOrigins...); err != nil {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return nil, err
	}
	var opts *websocket.AcceptOptions
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if u, err := url.Parse(origin); err == nil && !strings.EqualFold(r.Host, u.Host) {
			opts = &websocket.AcceptOptions{
				OriginPatterns: []string{escapeOriginPattern(u.Scheme + "://" + u.Host)},
			}
		}
	}
	return websocket.Accept(w, r, opts)
}

// ValidateWSOrigin checks whether r's Origin header is permitted to establish a
// WebSocket connection.
func ValidateWSOrigin(r *http.Request, extraOrigins ...string) error {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Native clients (desktop app, mobile app, CLI) do not send Origin.
		return nil
	}
	u, err := url.Parse(origin)
	if err != nil {
		return fmt.Errorf("gateway: invalid websocket origin %q: %w", origin, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("gateway: unsupported websocket origin scheme %q", u.Scheme)
	}
	if u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("gateway: malformed websocket origin %q", origin)
	}
	// Same-origin check (exact host match or matching host with normalized default ports).
	if strings.EqualFold(u.Host, r.Host) || sameHostPort(u.Host, scheme, r.Host) {
		return nil
	}
	// Loopback/local web origins (local desktop webview, Vite dev server, mobile local proxy).
	originHostname := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if isLoopbackHostname(originHostname) {
		return nil
	}
	// Relay-tunneled requests targeting relay.local.
	if strings.HasPrefix(r.RemoteAddr, "relay:") && originHostname == "relay.local" {
		return nil
	}
	// Explicit allowlist (e.g., configured relay origin).
	for _, entry := range extraOrigins {
		for _, item := range strings.Split(entry, ",") {
			if matchExtraOrigin(strings.TrimSpace(item), scheme, u.Host, originHostname) {
				return nil
			}
		}
	}
	return fmt.Errorf("gateway: websocket origin %q is not allowed for host %q", origin, r.Host)
}

func isLoopbackHostname(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sameHostPort(originHost, originScheme, reqHost string) bool {
	if reqHost == "" {
		return false
	}
	oh := normalizeHostPort(originHost, originScheme)
	rh := normalizeHostPort(reqHost, originScheme)
	return oh != "" && strings.EqualFold(oh, rh)
}

func normalizeHostPort(hostport, scheme string) string {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		// No explicit port.
		host = strings.Trim(hostport, "[]")
		switch strings.ToLower(scheme) {
		case "https":
			port = "443"
		default:
			port = "80"
		}
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func matchExtraOrigin(allowed, scheme, originHost, originHostname string) bool {
	if allowed == "" {
		return false
	}
	if strings.Contains(allowed, "://") {
		eu, err := url.Parse(allowed)
		if err != nil || eu.Host == "" {
			return false
		}
		es := strings.ToLower(eu.Scheme)
		if es != scheme {
			return false
		}
		return strings.EqualFold(normalizeHostPort(eu.Host, es), normalizeHostPort(originHost, scheme))
	}
	// Bare host or host:port.
	if _, _, err := net.SplitHostPort(allowed); err == nil {
		return strings.EqualFold(normalizeHostPort(allowed, scheme), normalizeHostPort(originHost, scheme))
	}
	allowedHost := strings.TrimSuffix(strings.ToLower(strings.Trim(allowed, "[]")), ".")
	return allowedHost != "" && allowedHost == originHostname
}

func escapeOriginPattern(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '*', '?', '[', ']':
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
