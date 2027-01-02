package main

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPClientsTimeoutPolicy(t *testing.T) {
	if apiClient.Timeout <= 0 {
		t.Fatalf("apiClient.Timeout = %v, want > 0", apiClient.Timeout)
	}
	if sseClient.Timeout != 0 {
		t.Fatalf("sseClient.Timeout = %v, want 0 (SSE exempt from whole-request read timeout)", sseClient.Timeout)
	}
	if tr, ok := sseClient.Transport.(*http.Transport); !ok || tr.Proxy == nil || tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("sseClient.Transport must clone DefaultTransport (preserve Proxy) and bound response headers: %+v", sseClient.Transport)
	}

	unblock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(unblock)
		srv.Close()
	}()

	prevAddr := addr
	prevClient := apiClient
	t.Cleanup(func() {
		addr = prevAddr
		apiClient = prevClient
	})
	addr = srv.URL
	apiClient = &http.Client{Timeout: 80 * time.Millisecond}

	start := time.Now()
	err := call("GET", "/api/health", nil, nil)
	if err == nil {
		t.Fatal("expected timeout error from hanging server")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("call() took %v despite 80ms client timeout", took)
	}
}

func TestCLIScopedPluginEscapeSplitFlagsAndSSEEof(t *testing.T) {
	// 1. splitFlags handles "-" and "--" without infinite looping.
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flagA := fs.Bool("a", false, "")
	pos := splitFlags(fs, []string{"-", "-a", "pos1", "--", "-b"})
	if !*flagA || strings.Join(pos, ",") != "-,pos1,-b" {
		t.Fatalf("unexpected splitFlags result: a=%v pos=%v", *flagA, pos)
	}

	// 2. Scoped plugin names (@scope/name) are URL-path-escaped; non-JSON error returns non-empty error.
	var mu sync.Mutex
	var rawPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rawPaths = append(rawPaths, r.URL.EscapedPath())
		mu.Unlock()
		switch {
		case r.URL.Path == "/api/events":
			// Close SSE stream immediately before turn/end.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			return
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"in_1"}`))
			return
		case r.URL.Path == "/api/bad":
			http.Error(w, "plain gateway error", http.StatusBadGateway)
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"@scope/plug","version":"1.0.0","state":"active"}`))
		}
	}))
	defer srv.Close()

	prevAddr := addr
	t.Cleanup(func() { addr = prevAddr })
	addr = srv.URL

	if err := pluginCmd([]string{"enable", "@scope/plug"}); err != nil {
		t.Fatalf("plugin enable failed: %v", err)
	}
	if err := pluginCmd([]string{"remove", "@scope/plug"}); err != nil {
		t.Fatalf("plugin remove failed: %v", err)
	}
	mu.Lock()
	paths := append([]string(nil), rawPaths...)
	mu.Unlock()
	if len(paths) < 2 || paths[0] != "/api/plugins/@scope%2Fplug/enable" || paths[1] != "/api/plugins/@scope%2Fplug" {
		t.Fatalf("scoped plugin paths not escaped: %v", paths)
	}

	if err := call("GET", "/api/bad", nil, nil); err == nil || !strings.Contains(err.Error(), "plain gateway error") {
		t.Fatalf("expected non-empty plain-text HTTP error, got %v", err)
	}

	if err := chat([]string{"kai", "hello"}); err == nil || !strings.Contains(err.Error(), "closed before turn completed") {
		t.Fatalf("expected error on premature SSE EOF, got %v", err)
	}
}
