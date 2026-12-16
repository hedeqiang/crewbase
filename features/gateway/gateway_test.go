package gateway_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestGatewayJSONGzipCompression(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	const tok = "desktop-token-0123456789abcdef0123456789"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": tok}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	bigPayload := map[string]string{"text": strings.Repeat("crewbase-json-payload-", 200)}
	g.Handle(h.Root(), gateway.Route{
		Method: "GET",
		Path:   "/api/big",
		Handle: func(context.Context, *gateway.Request) (any, error) { return bigPayload, nil },
	})
	g.Handle(h.Root(), gateway.Route{
		Method: "GET",
		Path:   "/api/tiny",
		Handle: func(context.Context, *gateway.Request) (any, error) { return map[string]bool{"ok": true}, nil },
	})

	call := func(path, acceptEnc string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://127.0.0.1"+path, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+tok)
		if acceptEnc != "" {
			req.Header.Set("Accept-Encoding", acceptEnc)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}

	// Large JSON with Accept-Encoding: gzip is compressed.
	rec := call("/api/big", "gzip, br")
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("big gzip headers: code=%d hdr=%v", rec.Code, rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil || got["text"] != bigPayload["text"] {
		t.Fatalf("gunzipped mismatch: err=%v len=%d", err, len(got["text"]))
	}
	if rec.Body.Len() >= len(raw) {
		t.Fatalf("expected compressed body smaller than %d, got %d", len(raw), rec.Body.Len())
	}

	// Large JSON without Accept-Encoding (or gzip;q=0) stays uncompressed.
	for _, ae := range []string{"", "gzip;q=0"} {
		rec := call("/api/big", ae)
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("ae=%q unexpectedly compressed: %v", ae, rec.Header())
		}
		var plain map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &plain); err != nil || plain["text"] != bigPayload["text"] {
			t.Fatalf("ae=%q plain decode failed: %v", ae, err)
		}
	}

	// Small JSON (< 1024 bytes) is never compressed.
	rec = call("/api/tiny", "gzip")
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("tiny response should not be compressed: %v", rec.Header())
	}
}

func TestGatewayCloseEndsSSEImmediately(t *testing.T) {
	h := kernel.NewHost(nil)
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "test-token-012345678901234567890123"}}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "http://"+addr+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer test-token-012345678901234567890123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}
	// Closing the host while an SSE stream is open must return well under
	// the 2s http.Server.Shutdown timeout.
	start := time.Now()
	h.Close()
	if took := time.Since(start); took > 800*time.Millisecond {
		t.Fatalf("host.Close() with open SSE took %v (expected < 800ms)", took)
	}
}

func TestGatewayCapsHeaderSize(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	const tok = "test-token-012345678901234567890123"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": tok}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	g.Handle(h.Root(), gateway.Route{Method: "GET", Path: "/api/ok", Handle: func(context.Context, *gateway.Request) (any, error) { return nil, nil }})
	get := func(pad int) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/ok", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Pad", strings.Repeat("a", pad))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(8 << 10); code != 200 {
		t.Fatalf("8 KiB of headers: %d", code)
	}
	if code := get(200 << 10); code != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("200 KiB of headers: %d", code)
	}
}

func TestLocalOwner(t *testing.T) {
	for _, tc := range []struct {
		device, id, addr, forwarded string
		want                        bool
	}{
		{"desktop", "", "127.0.0.1:1234", "", true},
		{"desktop", "", "[::1]:2222", "", true},
		{"desktop", "", "127.0.0.1:1234", "192.0.2.1", false},
		{"desktop", "", "relay:demo", "", false},
		{"desktop", "paired", "127.0.0.1:1234", "", false},
		{"mobile", "", "127.0.0.1:1234", "", false},
		{"desktop", "", "192.0.2.1:1234", "", false},
	} {
		r := httptest.NewRequest("POST", "/api/agents/agent/ssh", nil)
		r.RemoteAddr = tc.addr
		r.Header.Set("X-Forwarded-For", tc.forwarded)
		req := gateway.Request{Device: tc.device, DeviceID: tc.id, HTTP: r}
		if req.LocalOwner() != tc.want {
			t.Errorf("%+v", tc)
		}
	}
}
