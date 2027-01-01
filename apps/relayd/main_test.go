package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/relay"
)

func TestParseFlags(t *testing.T) {
	// Defaults.
	cfg, err := parseFlags(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != "127.0.0.1:8080" || cfg.maxHosts != 1000 || cfg.noWeb || cfg.noHooks || len(cfg.origins) != 0 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Custom flags including whitespace/empty entries in --origins.
	cfg, err = parseFlags([]string{
		"--addr", "0.0.0.0:9443",
		"--tls-cert", "/tmp/cert.pem",
		"--tls-key", "/tmp/key.pem",
		"--origins", " app.example.com , , mobile.example.com ",
		"--max-hosts", "42",
		"--no-web",
		"--no-hooks",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != "0.0.0.0:9443" || cfg.tlsCert != "/tmp/cert.pem" || cfg.tlsKey != "/tmp/key.pem" ||
		cfg.maxHosts != 42 || !cfg.noWeb || !cfg.noHooks {
		t.Fatalf("unexpected parsed cfg: %+v", cfg)
	}
	if len(cfg.origins) != 2 || cfg.origins[0] != "app.example.com" || cfg.origins[1] != "mobile.example.com" {
		t.Fatalf("unexpected origins: %+v", cfg.origins)
	}

	// Invalid flag returns error.
	var errBuf bytes.Buffer
	if _, err := parseFlags([]string{"--does-not-exist"}, &errBuf); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestNewRelayServerHardening(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	rs, srv := newRelayServer(config{
		addr:     "127.0.0.1:0",
		maxHosts: 10,
		noWeb:    true,
		noHooks:  true,
		origins:  []string{"relay.example.org"},
	}, log)
	defer rs.Close()

	if srv.MaxHeaderBytes != defaultMaxHeaderBytes {
		t.Fatalf("MaxHeaderBytes = %d, want %d", srv.MaxHeaderBytes, defaultMaxHeaderBytes)
	}
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 120*time.Second {
		t.Fatalf("unexpected timeouts: readHeader=%v idle=%v", srv.ReadHeaderTimeout, srv.IdleTimeout)
	}

	// /healthz answers 200 ok.
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("/healthz: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// --no-hooks turns off /v1/hooks/{token}.
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/hooks/"+strings.Repeat("a", 48), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/v1/hooks with noHooks: code=%d, want 404", rec.Code)
	}
}

func TestRelaydStartAndGracefulShutdown(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, config{addr: "127.0.0.1:0", maxHosts: 16, noWeb: true}, log, func(a string) {
			addrCh <- a
		})
	}()

	var addr string
	select {
	case addr = <-addrCh:
	case err := <-done:
		t.Fatalf("run exited prematurely: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relayd to listen")
	}
	baseURL := "http://" + addr

	// Oversized request headers must be rejected by MaxHeaderBytes.
	req, _ := http.NewRequest("GET", baseURL+"/healthz", nil)
	req.Header.Set("X-Pad", strings.Repeat("a", 200<<10))
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatalf("oversized header request failed unexpectedly: %v", err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("oversized header status = %d, want 431", resp.StatusCode)
		}
	}

	// Connect an active relay host + paired client over WebSocket.
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, err := relay.NewHost(id, baseURL, http.NotFoundHandler(), nil)
	if err != nil {
		t.Fatal(err)
	}
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	go h.Run(hctx)

	deadline := time.Now().Add(4 * time.Second)
	for {
		resp, err := http.Get(baseURL + "/v1/status?host=" + id.HostID())
		if err == nil {
			var st struct {
				Online bool `json:"online"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&st)
			resp.Body.Close()
			if st.Online {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("host did not come online on relayd")
		}
		time.Sleep(25 * time.Millisecond)
	}

	cctx, ccancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer ccancel()
	cl, err := relay.Connect(cctx, baseURL, id.HostID(), id.Public())
	if err != nil {
		t.Fatalf("relay.Connect: %v", err)
	}
	defer cl.Close()

	// Trigger graceful shutdown (as on SIGTERM). Active WS links must be closed
	// promptly so run() exits well before the 5s shutdown timeout.
	stopStart := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned error on graceful shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relayd graceful shutdown stalled on active WebSocket connections")
	}
	if took := time.Since(stopStart); took > 2*time.Second {
		t.Fatalf("graceful shutdown took %v, expected < 2s", took)
	}

	// Subsequent client request fails because the relay closed the active link.
	postCtx, postCancel := context.WithTimeout(context.Background(), time.Second)
	defer postCancel()
	if _, err := cl.Do(postCtx, "GET", "/api/health", nil, nil); err == nil {
		t.Fatal("client request unexpectedly succeeded after relayd shutdown")
	}
}
