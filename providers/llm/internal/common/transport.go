package common

// HTTP time limits shared by every model provider. A half-open connection
// or a stuck proxy must not leave a turn "running" forever: the request is
// cancelled and fails as llm.ErrUnavailable, which the router fails over.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

// Timeouts bound one provider's HTTP calls. Zero turns a limit off.
type Timeouts struct {
	// Header: a streaming request must get its response headers within
	// this long. Streaming endpoints answer headers before the model
	// produces anything, so this only waits for queueing and connection
	// set-up; generous for proxies that hold headers back.
	Header time.Duration
	// Idle: the longest a read of a response body may wait for the next
	// byte. Any byte counts (SSE pings, keep-alive comments, thinking
	// deltas), so a slow but steady stream is never cut.
	Idle time.Duration
	// Request: any other (non-streaming) request must get its response
	// headers within this long. A non-streaming reply's headers come
	// after the whole generation, so this is the call's overall time;
	// reading the body afterwards is bounded by Idle.
	Request time.Duration
}

// DefaultTimeouts are for hosted APIs (and gateways in front of them).
var DefaultTimeouts = Timeouts{Header: 3 * time.Minute, Idle: 2 * time.Minute, Request: 10 * time.Minute}

// LocalTimeouts are for models served on this machine or the LAN, where
// loading a model and evaluating a long prompt can take many minutes
// before the first byte, and a half-open connection is unlikely.
var LocalTimeouts = Timeouts{Header: 15 * time.Minute, Idle: 5 * time.Minute, Request: 15 * time.Minute}

// TimeoutConfig is the JSON form of Timeouts, embedded in the provider
// configs. Values are Go durations ("90s", "3m"); "0" or "off" turns a
// limit off; empty (or unparsable) keeps the default.
type TimeoutConfig struct {
	// HeaderTimeout: wait for a streaming response to start (default 3m;
	// 15m for local servers).
	HeaderTimeout string `json:"headerTimeout,omitempty"`
	// IdleTimeout: longest silence inside a response, streaming or not
	// (default 2m; 5m for local servers).
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// RequestTimeout: wait for a non-streaming response (default 10m;
	// 15m for local servers).
	RequestTimeout string `json:"requestTimeout,omitempty"`
}

// Resolve applies c over def.
func (c TimeoutConfig) Resolve(def Timeouts) Timeouts {
	return Timeouts{
		Header:  ParseDuration(c.HeaderTimeout, def.Header),
		Idle:    ParseDuration(c.IdleTimeout, def.Idle),
		Request: ParseDuration(c.RequestTimeout, def.Request),
	}
}

// ParseDuration reads a config duration: "" (or an unparsable value) is
// def, "0" / "off" is 0 (off), negative values are 0.
func ParseDuration(s string, def time.Duration) time.Duration {
	s = strings.TrimSpace(s)
	switch s {
	case "":
		return def
	case "0", "off":
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return max(d, 0)
}

type streamingKey struct{}

// Streaming marks ctx: requests made with it are streaming ones (Header
// applies instead of Request).
func Streaming(ctx context.Context) context.Context {
	return context.WithValue(ctx, streamingKey{}, true)
}

func isStreaming(ctx context.Context) bool {
	v, _ := ctx.Value(streamingKey{}).(bool)
	return v
}

// NewHTTPClient returns the HTTP client a provider uses: the default
// transport (dial and TLS handshake time limits, keep-alives, and the proxy
// of Settings › 网络代理 through internal/netproxy, which is what
// http.DefaultTransport follows) behind the time limits of t.
func NewHTTPClient(provider string, t Timeouts) *http.Client {
	return &http.Client{Transport: &Transport{Provider: provider, Timeouts: t}}
}

// Transport enforces Timeouts around Base.
type Transport struct {
	// Base does the requests; nil is http.DefaultTransport, looked up per
	// request so proxy changes (which reset its connections) apply.
	Base     http.RoundTripper
	Provider string
	Timeouts Timeouts
}

var (
	errNoHeaders = errors.New("no response headers in time")
	errStalled   = errors.New("stream stalled")
)

func (t *Transport) base() http.RoundTripper {
	if t.Base != nil {
		return t.Base
	}
	return http.DefaultTransport
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.WithTimeouts(req, t.base().RoundTrip)
}

// WithTimeouts also lets SDK middleware enforce the same limits when the
// SDK supplies its own transport for an endpoint.
func (t *Transport) WithTimeouts(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	parent := req.Context()
	wait := t.Timeouts.Request
	if isStreaming(parent) {
		wait = t.Timeouts.Header
	}
	if wait <= 0 && t.Timeouts.Idle <= 0 {
		return next(req)
	}
	ctx, cancel := context.WithCancelCause(parent)
	var timer *time.Timer
	if wait > 0 {
		timer = time.AfterFunc(wait, func() { cancel(errNoHeaders) })
	}
	resp, err := next(req.WithContext(ctx))
	fired := timer != nil && !timer.Stop()
	if err == nil && fired {
		// headers arrived just as the limit passed; the request context
		// is cancelled, so the body would fail anyway
		resp.Body.Close()
		resp, err = nil, errNoHeaders
	}
	if err != nil {
		cancel(nil)
		if fired && parent.Err() == nil {
			return nil, &llm.Error{Kind: llm.ErrUnavailable, Provider: t.Provider,
				Message: fmt.Sprintf("no response from %s within %s (connection or proxy stuck?)", req.URL.Host, wait)}
		}
		return nil, err
	}
	if resp.Body == nil || resp.Body == http.NoBody {
		cancel(nil)
		return resp, nil
	}
	b := &watchedBody{rc: resp.Body, ctx: ctx, parent: parent, cancel: cancel, idle: t.Timeouts.Idle, provider: t.Provider}
	if b.idle > 0 {
		b.timer = time.AfterFunc(b.idle, func() { cancel(errStalled) })
		b.timer.Stop() // runs only while a Read waits
	}
	resp.Body = b
	return resp, nil
}

// watchedBody cancels the request when one Read waits longer than idle.
// Only time spent inside Read counts: a consumer that is slow to read
// (busy handling a chunk) is not a stalled server.
type watchedBody struct {
	rc       io.ReadCloser
	ctx      context.Context
	parent   context.Context
	cancel   context.CancelCauseFunc
	idle     time.Duration
	provider string
	timer    *time.Timer // nil when idle is off
}

func (b *watchedBody) Read(p []byte) (int, error) {
	if b.timer != nil {
		b.timer.Reset(b.idle)
	}
	n, err := b.rc.Read(p)
	if b.timer != nil {
		b.timer.Stop()
	}
	if err != nil && err != io.EOF && b.parent.Err() == nil && errors.Is(context.Cause(b.ctx), errStalled) {
		err = &llm.Error{Kind: llm.ErrUnavailable, Provider: b.provider,
			Message: fmt.Sprintf("stream stalled: no data for %s", b.idle)}
	}
	return n, err
}

func (b *watchedBody) Close() error {
	if b.timer != nil {
		b.timer.Stop()
	}
	err := b.rc.Close()
	b.cancel(nil)
	return err
}
