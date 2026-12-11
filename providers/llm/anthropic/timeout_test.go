package anthropic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

// stallingServer sends events (none: not even headers), then holds the
// connection open with nothing more until the test ends.
func stallingServer(t *testing.T, events ...[2]string) *httptest.Server {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if len(events) > 0 {
			sse(w, events...)
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	return srv
}

func streamTimed(t *testing.T, a *Adapter) error {
	t.Helper()
	start := time.Now()
	_, err := a.Stream(context.Background(), llm.Request{Model: "claude-sonnet-5-5", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
		func(llm.Chunk) error { return nil })
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stream returned after %s", d)
	}
	if llm.KindOf(err) != llm.ErrUnavailable || !llm.ShouldFailover(err) {
		t.Fatalf("err = %v, want unavailable (fail over)", err)
	}
	return err
}

func TestStalledStreamFailsOver(t *testing.T) {
	// thinking pings came, then the connection went silent
	srv := stallingServer(t, textStream[:3]...)
	a := New(nil, ProviderConfig{ID: "anthropic", BaseURL: srv.URL, APIKey: "k", TimeoutConfig: TimeoutConfig{IdleTimeout: "200ms"}})
	streamTimed(t, a)
}

func TestNoHeadersFailsOver(t *testing.T) {
	srv := stallingServer(t)
	a := New(nil, ProviderConfig{ID: "anthropic", BaseURL: srv.URL, APIKey: "k", TimeoutConfig: TimeoutConfig{HeaderTimeout: "200ms"}})
	streamTimed(t, a)
}
