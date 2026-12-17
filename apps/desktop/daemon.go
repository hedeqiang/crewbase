package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedeqiang/crewbase/apps/internal/keychain"
	"github.com/hedeqiang/crewbase/apps/launch"
	"github.com/hedeqiang/crewbase/apps/web"
	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/sshwork"
	"github.com/hedeqiang/crewbase/kernel"
)

// defaultAddr is where the desktop profile's gateway listens; CREWBASE_ADDR
// overrides it (development, tests, a second profile).
func defaultAddr() string {
	if v := os.Getenv("CREWBASE_ADDR"); v != "" {
		return v
	}
	return "127.0.0.1:7788"
}

// daemon is the crewd the window talks to: one started in this process
// (host != nil), or one already running that the shell attached to.
type daemon struct {
	root  string // ${CREWBASE_HOME:-~/.crewbase}
	addr  string // host:port of the gateway
	token string // desktop token (${root}/token)

	host      *kernel.Host // in-process mode only
	closeFn   func()       // optional test hook overriding host.Close
	closeOnce sync.Once
	closeDone chan struct{}
	closed    atomic.Bool
	stopping  atomic.Bool // a quit is closing the host

	// signals to the shell; never block the sender (kernel goroutines must
	// not wait on the UI thread, see closeHost).
	changed chan struct{}            // the "needs you" set may have changed
	notes   chan notify.Notification // native notifications to show
}

func (d *daemon) attached() bool { return d.host == nil }

func (d *daemon) baseURL() string { return "http://" + d.addr }

func (d *daemon) poke() {
	select {
	case d.changed <- struct{}{}:
	default:
	}
}

func (d *daemon) post(n notify.Notification) {
	select {
	case d.notes <- n:
	default: // the shell is behind: drop rather than block a plugin
	}
}

// startDaemon attaches to a running crewd that accepts our token on
// 127.0.0.1:7788 (CREWBASE_ADDR), or starts the host in this process: on 7788 when the port
// is free, else on a free port (the address comes from gateway.Listening).
func startDaemon(s *shell) (*daemon, error) {
	d := &daemon{
		root:    launch.DefaultRoot(),
		changed: make(chan struct{}, 1),
		notes:   make(chan notify.Notification, 64),
	}
	if b, err := os.ReadFile(filepath.Join(d.root, "token")); err == nil {
		d.token = strings.TrimSpace(string(b))
	}
	want := defaultAddr()
	if d.token != "" && healthy(want, d.token) {
		d.addr = want
		slog.Info("desktop: attached to running crewd", "addr", d.addr, "root", d.root)
		go d.watchEvents()
		return d, nil
	}
	addr := want
	if ln, err := net.Listen("tcp", want); err != nil {
		slog.Warn("desktop: the port is taken by something that does not accept our token; using a free port", "addr", want, "err", err)
		addr = "127.0.0.1:0"
	} else {
		ln.Close()
	}
	if err := d.startHost(s, addr); err != nil {
		return nil, err
	}
	slog.Info("desktop: started crewd in-process", "addr", d.addr, "root", d.root)
	return d, nil
}

// loopbackClient talks directly to the local crewd without any proxy and
// reuses connections across health checks, proxy polling, and SSE streams.
var loopbackClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        10,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	},
}

// healthy reports whether a crewd answers /api/health at addr with token.
func healthy(addr, token string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/health", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := loopbackClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// startHost is launch.Start with two hooks it has no room for: listeners on
// the host before the entries apply (gateway.Listening is emitted while the
// gateway plugin applies, so it must be observed from the start), and the
// desktop-native notify channel, loaded as a plugin so it follows the
// notify service through reloads.
func (d *daemon) startHost(s *shell, addr string) error {
	if web.Available() {
		gateway.Static = web.Dist
	} else {
		slog.Warn("desktop: built without the web UI (run `make web`); the window will show the API only")
	}
	o := launch.Options{Profile: "desktop", Root: d.root, Addr: addr}
	if err := os.MkdirAll(o.Root, 0o700); err != nil {
		return err
	}
	entries, err := launch.Resolve(o)
	if err != nil {
		return err
	}
	// Replace the standalone Chrome browser entry with our desktop dual-engine
	// provider (MyGo 1.0 native side-panel Built-in Browser + optional Chrome CDP).
	filtered := make([]kernel.Entry, 0, len(entries))
	for _, e := range entries {
		if e.ID == "browser" && e.Name == "@crewbase/browser-chrome" {
			continue
		}
		filtered = append(filtered, e)
	}
	h := kernel.NewHost(nil)
	h.Root().MustProvide(sshwork.LoginsKey, sshwork.NewLogins(o.Root, keychain.Service(sshwork.KeychainService)))
	var listening atomic.Value
	gateway.Listening.Listen(h.Root(), func(a string) { listening.Store(a) })
	approval.Changed.Listen(h.Root(), func(struct{}) { d.poke() })
	agent.StatusChanged.Listen(h.Root(), func(agent.StatusEvent) { d.poke() })
	if _, err := h.Load(kernel.Spec{
		Name:        "@crewbase/browser-desktop",
		Optional:    []string{agent.ServiceKey},
		Description: "Desktop dual-engine browser (MyGo 1.0 built-in native WebView + Chrome CDP).",
		Apply: func(c *kernel.Context) error {
			db := newDualBrowser(s, c, d.root)
			s.mu.Lock()
			s.browser = db
			s.mu.Unlock()
			agent.Deleted.Listen(c, func(id string) { db.Release(id) })
			return c.Provide(browser.ServiceKey, browser.Browser(db))
		},
	}, kernel.LoadOptions{ID: "browser"}); err != nil {
		return err
	}
	if _, err := h.Load(kernel.Spec{
		Name:        "@crewbase/desktop-native",
		Inject:      []string{notify.ServiceKey},
		Description: "Native desktop notifications (Crewbase.app).",
		Apply: func(c *kernel.Context) error {
			kernel.Use[*notify.Service](c, notify.ServiceKey).AddChannel(c, nativeChannel{d})
			return nil
		},
	}, kernel.LoadOptions{ID: "desktop-native"}); err != nil {
		return err
	}
	if err := h.ApplyEntries(filtered); err != nil {
		h.Log().Warn("some plugins failed", "err", err)
	}
	for _, p := range h.Plugins() {
		if p.State != kernel.StateActive {
			slog.Warn("plugin not active", "id", p.ID, "state", p.State, "missing", p.Missing, "err", p.Error)
		}
	}
	a, _ := listening.Load().(string)
	if a == "" {
		h.Close()
		return errors.New("the gateway did not start (see the log)")
	}
	tok, err := gateway.LoadOrCreateToken(filepath.Join(d.root, "token"))
	if err != nil {
		h.Close()
		return fmt.Errorf("token: %w", err)
	}
	d.host, d.addr, d.token = h, a, tok
	return nil
}

// closeHostAsync begins stopping the in-process host at most once (on a
// background goroutine) and returns a channel closed when it finishes.
// Unlike blocking inside sync.Once.Do, calling closeHostAsync or
// closeHostWithin a second time after a timeout NEVER deadlocks waiting on
// a stuck first close.
func (d *daemon) closeHostAsync() <-chan struct{} {
	if d.host == nil && d.closeFn == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	d.closeOnce.Do(func() {
		d.closeDone = make(chan struct{})
		fn := d.closeFn
		if fn == nil {
			fn = d.host.Close
		}
		go func() {
			defer close(d.closeDone)
			start := time.Now()
			fn()
			d.closed.Store(true)
			slog.Info("desktop: host closed", "took", time.Since(start).Round(time.Millisecond))
		}()
	})
	return d.closeDone
}

// closeHostWithin stops the in-process host, giving up after timeout.
// Reports true if the host finished closing before the deadline.
func (d *daemon) closeHostWithin(timeout time.Duration) bool {
	done := d.closeHostAsync()
	if timeout <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		slog.Warn("desktop: host close timed out; quitting anyway", "timeout", timeout)
		return false
	}
}

// nativeChannel is the notify channel "desktop-native": it hands the
// notification to the shell, which shows it with the system.
type nativeChannel struct{ d *daemon }

func (nativeChannel) Name() string { return "desktop-native" }

// Follows: system notifications are the desktop channel's other half, set
// and tested with it (settings › 通知 shows one 桌面 column).
func (nativeChannel) Follows() string { return "desktop" }
func (c nativeChannel) Send(_ context.Context, n notify.Notification) error {
	c.d.post(n)
	return nil
}
