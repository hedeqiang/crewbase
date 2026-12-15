package common

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

// flushWrite writes s and pushes it to the client.
func flushWrite(w http.ResponseWriter, s string) {
	_, _ = io.WriteString(w, s)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func get(t *testing.T, ctx context.Context, c *http.Client, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c.Do(req)
}

func wantUnavailable(t *testing.T, err error, sub string) {
	t.Helper()
	var le *llm.Error
	if !errors.As(err, &le) || le.Kind != llm.ErrUnavailable || !llm.ShouldFailover(err) {
		t.Fatalf("err = %v (%T), want a failover-able unavailable error", err, err)
	}
	if le.Provider != "p" || !strings.Contains(le.Message, sub) {
		t.Fatalf("err = %+v, want provider p and %q", le, sub)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v must not read as a cancellation (callers return those as-is)", err)
	}
}

func TestStreamStallsAfterHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flushWrite(w, "data: one\n\n")
		<-r.Context().Done() // half-open: nothing more, ever
	}))
	defer srv.Close()
	c := NewHTTPClient("p", Timeouts{Header: time.Second, Idle: 200 * time.Millisecond})
	resp, err := get(t, Streaming(context.Background()), c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	b, err := io.ReadAll(resp.Body)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stall noticed after %s", d)
	}
	if string(b) != "data: one\n\n" {
		t.Fatalf("body = %q", b)
	}
	wantUnavailable(t, err, "stalled")
}

func TestNoHeadersStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewHTTPClient("p", Timeouts{Header: 200 * time.Millisecond, Idle: time.Minute, Request: time.Hour})
	start := time.Now()
	_, err := get(t, Streaming(context.Background()), c, srv.URL)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("header timeout after %s", d)
	}
	wantUnavailable(t, err, "no response")
}

func TestNoHeadersNonStreamingUsesRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	// Header is for streaming requests only: a plain request waits Request
	c := NewHTTPClient("p", Timeouts{Header: time.Hour, Request: 200 * time.Millisecond})
	start := time.Now()
	_, err := get(t, context.Background(), c, srv.URL)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("request timeout after %s", d)
	}
	wantUnavailable(t, err, "within 200ms")
}

func TestSlowButSteadyStreamIsNotCut(t *testing.T) {
	// Use the real HTTP transport over a pipe. With the clock controlled,
	// scheduler delays on a busy host cannot turn a 100ms gap into a stall.
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go func() {
			defer server.Close()
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				t.Error(err)
				return
			}
			defer req.Body.Close()
			if _, err := io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nConnection: close\r\n\r\n: ping\n\n"); err != nil {
				t.Error(err)
				return
			}
			for range 8 {
				time.Sleep(100 * time.Millisecond)
				if _, err := io.WriteString(server, "data: x\n\n"); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		c := NewHTTPClient("p", Timeouts{Header: 300 * time.Millisecond, Idle: 300 * time.Millisecond})
		c.Transport.(*Transport).Base = &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil },
		}
		start := time.Now()
		resp, err := get(t, Streaming(t.Context()), c, "http://localhost/events")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("steady stream cut: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 800*time.Millisecond || string(b) != ": ping\n\n"+strings.Repeat("data: x\n\n", 8) {
			t.Fatalf("elapsed %s, body = %q", elapsed, b)
		}
	})
}

func TestSlowConsumerIsNotAStall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 3 {
			flushWrite(w, "data: x\n\n")
		}
	}))
	defer srv.Close()
	c := NewHTTPClient("p", Timeouts{Idle: 100 * time.Millisecond})
	resp, err := get(t, Streaming(context.Background()), c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 9)
	var got []byte
	for {
		time.Sleep(150 * time.Millisecond) // busy with the last chunk
		n, err := resp.Body.Read(buf)
		got = append(got, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("slow reader cut: %v", err)
		}
	}
	if string(got) != strings.Repeat("data: x\n\n", 3) {
		t.Fatalf("body = %q", got)
	}
}

func TestCallerCancelStaysACancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flushWrite(w, "data: one\n\n")
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewHTTPClient("p", Timeouts{Header: time.Minute, Idle: time.Minute})
	ctx, cancel := context.WithCancel(Streaming(context.Background()))
	resp, err := get(t, ctx, c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err = io.ReadAll(resp.Body)
	if llm.KindOf(err) != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the caller's cancellation", err)
	}
	if got := TransportError(ctx, "p", err, ""); !errors.Is(got, context.Canceled) {
		t.Fatalf("TransportError = %v", got)
	}
}

func TestClassifiedErrorsPassThrough(t *testing.T) {
	stall := &llm.Error{Kind: llm.ErrUnavailable, Provider: "p", Message: "stream stalled: no data for 1s"}
	wrapped := &wrapErr{stall}
	if got := TransportError(context.Background(), "p", wrapped, ""); got != stall {
		t.Fatalf("TransportError = %v", got)
	}
	if got := StreamReadError(context.Background(), "p", wrapped); got != stall {
		t.Fatalf("StreamReadError = %v", got)
	}
}

type wrapErr struct{ err error }

func (w *wrapErr) Error() string { return "Post \"x\": " + w.err.Error() }
func (w *wrapErr) Unwrap() error { return w.err }

func TestTimeoutConfigResolve(t *testing.T) {
	got := TimeoutConfig{HeaderTimeout: "90s", IdleTimeout: "off", RequestTimeout: "nonsense"}.Resolve(DefaultTimeouts)
	want := Timeouts{Header: 90 * time.Second, Idle: 0, Request: DefaultTimeouts.Request}
	if got != want {
		t.Fatalf("Resolve = %+v want %+v", got, want)
	}
	if (TimeoutConfig{}).Resolve(LocalTimeouts) != LocalTimeouts {
		t.Fatal("empty config must keep the defaults")
	}
	if ParseDuration("-5s", time.Minute) != 0 || ParseDuration("0", time.Minute) != 0 {
		t.Fatal("negative and zero durations turn the limit off")
	}
}
