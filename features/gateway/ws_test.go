package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestValidateWSOrigin(t *testing.T) {
	tests := []struct {
		name       string
		host       string
		remoteAddr string
		origin     string
		extra      []string
		wantOK     bool
	}{
		{name: "no origin native client", host: "127.0.0.1:7788", origin: "", wantOK: true},
		{name: "same origin loopback", host: "127.0.0.1:7788", origin: "http://127.0.0.1:7788", wantOK: true},
		{name: "same origin domain", host: "crew.example.com", origin: "https://crew.example.com", wantOK: true},
		{name: "same origin default https port", host: "crew.example.com:443", origin: "https://crew.example.com", wantOK: true},
		{name: "loopback localhost dev port", host: "127.0.0.1:7788", origin: "http://localhost:5173", wantOK: true},
		{name: "loopback subdomain localhost", host: "127.0.0.1:7788", origin: "http://app.localhost:3000", wantOK: true},
		{name: "loopback ipv6", host: "127.0.0.1:7788", origin: "http://[::1]:5173", wantOK: true},
		{name: "relay tunneled relay.local", host: "relay.local", remoteAddr: "relay:host1", origin: "http://relay.local", wantOK: true},
		{name: "extra relay url exact", host: "127.0.0.1:7788", origin: "https://relay.example.org", extra: []string{"https://relay.example.org"}, wantOK: true},
		{name: "extra relay url wrong scheme", host: "127.0.0.1:7788", origin: "http://relay.example.org", extra: []string{"https://relay.example.org"}, wantOK: false},
		{name: "extra bare host", host: "127.0.0.1:7788", origin: "https://relay.example.org:8443", extra: []string{"relay.example.org"}, wantOK: true},
		{name: "extra host:443 matches https default port", host: "127.0.0.1:7788", origin: "https://relay.example.org", extra: []string{"relay.example.org:443"}, wantOK: true},
		{name: "extra host:443 rejects http default port", host: "127.0.0.1:7788", origin: "http://relay.example.org", extra: []string{"relay.example.org:443"}, wantOK: false},
		{name: "evil third party", host: "127.0.0.1:7788", origin: "https://evil.example", wantOK: false},
		{name: "evil localhost suffix spoof", host: "127.0.0.1:7788", origin: "http://localhost.evil.example", wantOK: false},
		{name: "evil userinfo spoof", host: "127.0.0.1:7788", origin: "http://localhost@evil.example", wantOK: false},
		{name: "null origin", host: "127.0.0.1:7788", origin: "null", wantOK: false},
		{name: "file scheme", host: "127.0.0.1:7788", origin: "file:///etc/passwd", wantOK: false},
		{name: "javascript scheme", host: "127.0.0.1:7788", origin: "javascript:alert(1)", wantOK: false},
		{name: "malformed path in origin", host: "127.0.0.1:7788", origin: "http://localhost:5173/evil", wantOK: false},
		{name: "same domain different port", host: "crew.example.com:8443", origin: "https://crew.example.com:9000", wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://"+tc.host+"/ws/test", nil)
			r.Host = tc.host
			if tc.remoteAddr != "" {
				r.RemoteAddr = tc.remoteAddr
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			err := gateway.ValidateWSOrigin(r, tc.extra...)
			if (err == nil) != tc.wantOK {
				t.Fatalf("ValidateWSOrigin(origin=%q, host=%q, extra=%v) err=%v, wantOK=%v", tc.origin, tc.host, tc.extra, err, tc.wantOK)
			}
		})
	}
}

func TestAcceptWSOriginEnforcement(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "tok"}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	relayScope := h.Root().Fork("relay")
	g.AllowWSOrigin(relayScope, "https://relay.example.org")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := gateway.AcceptWS(w, r, g.WSOrigins()...)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_ = conn.Write(r.Context(), websocket.MessageText, []byte("ok"))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dial := func(origin string) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var opts *websocket.DialOptions
		if origin != "" {
			opts = &websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{origin}}}
		}
		conn, resp, err := websocket.Dial(ctx, wsURL, opts)
		if err != nil {
			code := 0
			if resp != nil {
				code = resp.StatusCode
			}
			return code, err
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_, msg, err := conn.Read(ctx)
		if err != nil || string(msg) != "ok" {
			t.Fatalf("read after accept: msg=%q err=%v", string(msg), err)
		}
		return http.StatusSwitchingProtocols, nil
	}

	// Native client (no Origin), same-origin, IPv4/IPv6 loopback, and registered relay origin succeed.
	for _, origin := range []string{"", srv.URL, "http://localhost:5173", "http://[::1]:5173", "https://relay.example.org"} {
		if code, err := dial(origin); err != nil {
			t.Fatalf("origin %q rejected: code=%d err=%v", origin, code, err)
		}
	}

	// Untrusted third-party web origins are rejected with 403.
	for _, origin := range []string{"https://evil.example", "null", "http://localhost.evil.example"} {
		if code, err := dial(origin); err == nil || code != http.StatusForbidden {
			t.Fatalf("origin %q: code=%d err=%v, want 403", origin, code, err)
		}
	}

	// Once the relay plugin context disposes, its extra origin is revoked.
	relayScope.Dispose()
	if code, err := dial("https://relay.example.org"); err == nil || code != http.StatusForbidden {
		t.Fatalf("revoked relay origin: code=%d err=%v, want 403", code, err)
	}
}
