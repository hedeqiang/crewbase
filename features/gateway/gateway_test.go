package gateway_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestGatewaySecurityChecks(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	const desktopTok = "desktop-token-0123456789abcdef0123456789"
	const imTok = "im-token-0123456789abcdef012345678901234"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": desktopTok}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	g.AddToken(imTok, "im")
	g.Handle(h.Root(), gateway.Route{
		Method:  "POST",
		Path:    "/api/small",
		MaxBody: 4 << 10,
		Handle: func(context.Context, *gateway.Request) (any, error) {
			return nil, errors.New("secret-internal-db-dsn")
		},
	})

	// DNS rebinding Host header must be rejected on loopback listener.
	req := httptest.NewRequest("POST", "http://evil.example.com/api/small", strings.NewReader("{}"))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+desktopTok)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding host returned %d, want 403", rec.Code)
	}

	// Relay-proxied request is allowed.
	req = httptest.NewRequest("POST", "http://relay.local/api/small", strings.NewReader("{}"))
	req.RemoteAddr = "relay:host123"
	req.Header.Set("Authorization", "Bearer "+desktopTok)
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret-internal-db-dsn") {
		t.Fatalf("500 response leaked internal error: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Sub-1MB MaxBody formats KiB rather than "0 MB".
	req = httptest.NewRequest("POST", "http://127.0.0.1/api/small", strings.NewReader(strings.Repeat("a", 5000)))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+desktopTok)
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || strings.Contains(rec.Body.String(), "0 MB") || !strings.Contains(rec.Body.String(), "4 KiB") {
		t.Fatalf("MaxBody error = %d %s", rec.Code, rec.Body.String())
	}

	// IM token must be blocked from /api/events.
	req = httptest.NewRequest("GET", "http://127.0.0.1/api/events", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+imTok)
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("im token on /api/events returned %d, want 403", rec.Code)
	}
}
