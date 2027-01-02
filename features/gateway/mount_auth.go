package gateway

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Mounted is a request to a mounted handler that a gateway token
// authorized (see AuthorizeMount).
type Mounted struct {
	*Request
	g       *Gateway
	tok     string
	route   string
	method  string
	devices []string
}

// AuthorizeMount authenticates a request to a mounted handler, such as a
// WebSocket, with a gateway token (Authorization: Bearer, or ?token=
// because a browser cannot set headers on a WebSocket) and applies what an
// /api/ route at route would: the device classes (desktop always passes)
// and the access guard. method is the one the guard judges: a socket that
// acts (types into a shell) is a write, although its upgrade is a GET.
// params are the route's path params (e.g. {"id": agentID}).
func (g *Gateway) AuthorizeMount(r *http.Request, route, method string, params map[string]string, devices ...string) (*Mounted, error) {
	tok := strings.TrimSpace(bearer(r))
	m := &Mounted{g: g, tok: tok, route: route, method: method, devices: devices}
	req, err := m.check(r, params, true)
	if err != nil {
		return nil, err
	}
	m.Request = req
	return m, nil
}

func (m *Mounted) check(r *http.Request, params map[string]string, emitFail bool) (*Request, error) {
	dev, id, ok := m.g.Verify(m.tok)
	if !ok {
		if emitFail && m.g != nil && m.g.host != nil && r != nil {
			AuthFailed.Emit(m.g.host, AuthFailure{Remote: r.RemoteAddr, Path: r.URL.Path})
		}
		return nil, &Error{Status: 401, Code: "unauthorized", Message: "missing or invalid token"}
	}
	allowed := dev == "desktop"
	for _, d := range m.devices {
		if d == dev || (dev == "viewer" && d == "mobile" && m.method == http.MethodGet) {
			allowed = true
		}
	}
	if !allowed {
		return nil, &Error{Status: 403, Code: "forbidden", Message: "not allowed from this device"}
	}
	hr := r.WithContext(r.Context())
	hr.Method = m.method
	req := &Request{HTTP: hr, Params: params, Device: dev, DeviceID: id}
	m.g.mu.RLock()
	guard := m.g.guard
	m.g.mu.RUnlock()
	if guard != nil {
		if err := guard(req, m.route); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// Hold returns a context that ends with ctx, or once the device behind m
// is kicked (revoked, its member removed) or m no longer passes its
// checks, so a long-lived connection does not outlast its permission.
func (m *Mounted) Hold(ctx context.Context) context.Context {
	return m.hold(ctx, 3*time.Second)
}

// WSOrigins returns the extra WebSocket origins registered on m's gateway.
func (m *Mounted) WSOrigins() []string {
	if m == nil || m.g == nil {
		return nil
	}
	return m.g.WSOrigins()
}

// A demotion or change in access has no event of its own.
func (m *Mounted) hold(ctx context.Context, recheck time.Duration) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	unwatch := m.g.watchKick(m.DeviceID, cancel)
	go func() {
		defer unwatch()
		t := time.NewTicker(recheck)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if req, err := m.check(m.HTTP, m.Params, false); err != nil || req.Device != m.Device || req.DeviceID != m.DeviceID {
					cancel()
					return
				}
			}
		}
	}()
	return ctx
}

type kickWatch struct {
	device string
	cancel context.CancelFunc
}

// watchKick registers cancel so it is invoked when Kick names device (for
// paired devices) or when the gateway shuts down (for all mounted connections,
// including local desktop connections where device == "").
func (g *Gateway) watchKick(device string, cancel context.CancelFunc) func() {
	w := &kickWatch{device: device, cancel: cancel}
	g.kickMu.Lock()
	if g.kickWatch == nil {
		g.kickWatch = map[*kickWatch]struct{}{}
	}
	g.kickWatch[w] = struct{}{}
	g.kickMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.kickMu.Lock()
			delete(g.kickWatch, w)
			g.kickMu.Unlock()
		})
	}
}

func (g *Gateway) kickWatchers(device string) {
	if device == "" {
		return
	}
	g.kickMu.Lock()
	var cancels []context.CancelFunc
	for w := range g.kickWatch {
		if w.device == device {
			cancels = append(cancels, w.cancel)
		}
	}
	g.kickMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// closeWatchers cancels every held mounted connection (including local owner
// WebSockets with device == "") during gateway shutdown.
func (g *Gateway) closeWatchers() {
	g.kickMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(g.kickWatch))
	for w := range g.kickWatch {
		cancels = append(cancels, w.cancel)
	}
	g.kickMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// WriteMountError answers a mounted request AuthorizeMount refused, with
// the status the /api/ routes would give (hidden things are 404).
func WriteMountError(w http.ResponseWriter, err error) {
	status := http.StatusForbidden
	if e, ok := err.(*Error); ok && e.Status != 0 {
		status = e.Status
	}
	http.Error(w, http.StatusText(status), status)
}
