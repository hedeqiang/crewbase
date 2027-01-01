package main

import (
	"net/http"
	"net/http/httptest"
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
