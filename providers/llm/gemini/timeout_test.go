package gemini

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestStalledStreamFailsOver(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		sse(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"thinking...","thought":true}]}}]}`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	a := New(nil, ProviderConfig{ID: "gemini", BaseURL: srv.URL, APIKey: "k", TimeoutConfig: TimeoutConfig{IdleTimeout: "200ms"}})
	start := time.Now()
	_, err := a.Stream(context.Background(), llm.Request{Model: "gemini-3-pro", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(llm.Chunk) error { return nil })
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stream returned after %s", d)
	}
	if llm.KindOf(err) != llm.ErrUnavailable || !llm.ShouldFailover(err) {
		t.Fatalf("err = %v, want unavailable (fail over)", err)
	}
}
