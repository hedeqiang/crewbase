package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

// stallingServer answers the first event ("" = not even headers), then
// holds the connection open with nothing more (a half-open connection or
// a stuck proxy) until the test ends.
func stallingServer(t *testing.T, first string) *httptest.Server {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if first != "" {
			sse(w, first)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	return srv
}

func hi() llm.Request {
	return llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
}

// streamWithin streams req and fails the test when it takes over limit.
func streamWithin(t *testing.T, a *Adapter, req llm.Request, limit time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	start := time.Now()
	_, err := a.Stream(ctx, req, func(llm.Chunk) error { return nil })
	if d := time.Since(start); d > limit {
		t.Fatalf("stream returned after %s", d)
	}
	return err
}

func wantFailover(t *testing.T, err error) {
	t.Helper()
	if llm.KindOf(err) != llm.ErrUnavailable || !llm.ShouldFailover(err) {
		t.Fatalf("err = %v, want unavailable (fail over)", err)
	}
}

func TestStalledChatStreamFailsOver(t *testing.T) {
	for _, mode := range []string{"authenticated", "keyless"} {
		t.Run(mode, func(t *testing.T) {
			srv := stallingServer(t, `{"choices":[{"delta":{"content":"Hel"}}]}`)
			a := newAdapter(t, srv.URL, func(pc *ProviderConfig) {
				pc.IdleTimeout = "200ms"
				if mode == "keyless" {
					pc.Kind, pc.APIKey = "local", ""
				}
			})
			wantFailover(t, streamWithin(t, a, hi(), 3*time.Second))
		})
	}
}

func TestStalledResponsesStreamFailsOver(t *testing.T) {
	srv := stallingServer(t, `{"type":"response.created","response":{"id":"r1"}}`)
	a := newAdapter(t, srv.URL, func(pc *ProviderConfig) { pc.Responses = ResponsesAlways; pc.IdleTimeout = "200ms" })
	wantFailover(t, streamWithin(t, a, hi(), 3*time.Second))
}

func TestNoHeadersFailsOver(t *testing.T) {
	srv := stallingServer(t, "")
	a := newAdapter(t, srv.URL, func(pc *ProviderConfig) { pc.HeaderTimeout = "200ms" })
	wantFailover(t, streamWithin(t, a, hi(), 3*time.Second))
}

func TestSlowSteadyChatStreamCompletes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, e := range []string{
			`{"choices":[{"delta":{"reasoning_content":"hmm"}}]}`,
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
			`[DONE]`,
		} {
			time.Sleep(150 * time.Millisecond)
			sse(w, e)
		}
	}))
	defer srv.Close()
	// the whole reply (~600ms) is longer than both limits; no single gap is
	a := newAdapter(t, srv.URL, func(pc *ProviderConfig) { pc.IdleTimeout = "400ms"; pc.HeaderTimeout = "400ms" })
	resp, err := a.Stream(context.Background(), hi(), func(llm.Chunk) error { return nil })
	if err != nil || resp.Message.Text() != "Hello" {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
}

func TestLocalKindGetsLongerLimits(t *testing.T) {
	lim := func(a *Adapter) common.Timeouts { return a.httpClient.Transport.(*common.Transport).Timeouts }
	api := newAdapter(t, "http://x", nil)
	local := newAdapter(t, "http://x", func(pc *ProviderConfig) { pc.Kind = "local" })
	if lim(api) != common.DefaultTimeouts || lim(local) != common.LocalTimeouts {
		t.Fatalf("api %+v local %+v", lim(api), lim(local))
	}
	tuned := newAdapter(t, "http://x", func(pc *ProviderConfig) { pc.IdleTimeout = "45s"; pc.RequestTimeout = "0" })
	if l := lim(tuned); l.Idle != 45*time.Second || l.Request != 0 || l.Header != common.DefaultTimeouts.Header {
		t.Fatalf("tuned %+v", l)
	}
}
