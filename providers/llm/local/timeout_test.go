package local

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

func TestOllamaStalledStreamFailsOver(t *testing.T) {
	release := make(chan struct{})
	_, srv := newFake(func(w http.ResponseWriter) {
		ndjson(w, `{"message":{"role":"assistant","thinking":"hmm"},"done":false}`)
		w.(http.Flusher).Flush()
		<-release
	})
	t.Cleanup(func() { close(release); srv.Close() })
	o := NewOllama(nil, ServerConfig{BaseURL: srv.URL, TimeoutConfig: TimeoutConfig{IdleTimeout: "200ms"}})
	start := time.Now()
	_, err := o.Stream(context.Background(), llm.Request{Model: "m"}, func(llm.Chunk) error { return nil })
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stream returned after %s", d)
	}
	if llm.KindOf(err) != llm.ErrUnavailable || !llm.ShouldFailover(err) {
		t.Fatalf("err = %v, want unavailable (fail over)", err)
	}
}

func TestLocalServersGetLocalLimits(t *testing.T) {
	lim := func(c *http.Client) common.Timeouts { return c.Transport.(*common.Transport).Timeouts }
	if l := lim(NewOllama(nil, ServerConfig{BaseURL: "http://x"}).http); l != common.LocalTimeouts {
		t.Fatalf("ollama limits %+v", l)
	}
	l := lim(NewOllama(nil, ServerConfig{BaseURL: "http://x", TimeoutConfig: TimeoutConfig{IdleTimeout: "1m"}}).http)
	if l.Idle != time.Minute || l.Header != common.LocalTimeouts.Header {
		t.Fatalf("tuned ollama limits %+v", l)
	}
}
