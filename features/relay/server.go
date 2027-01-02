package relay

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedeqiang/crewbase/internal/spa"

	"github.com/coder/websocket"
)

// ServerConfig configures a relay server.
type ServerConfig struct {
	// MaxHosts caps hosts online at once (0 = 1000).
	MaxHosts int
	// MaxClients caps device connections per host (0 = 32).
	MaxClients int
	// Web is the web app served at / (optional).
	Web fs.FS
	// Origins devices may connect from ("" = same host only).
	Origins []string
	Log     *slog.Logger
	// NoHooks switches off the public webhook intake (/v1/hooks/…).
	NoHooks bool
}

const (
	relayWriteTimeout = 30 * time.Second
	relayAuthTimeout  = 10 * time.Second
)

// Server forwards frames between hosts and their devices. It keeps no
// state beyond the open connections and never decrypts anything.
type Server struct {
	cfg ServerConfig

	mu     sync.Mutex
	closed bool
	hosts  map[string]*hostConn

	hookOnce sync.Once
	hk       *hookState
}

type clientConn struct {
	c      *websocket.Conn
	send   chan []byte
	cancel context.CancelFunc
}

type hostConn struct {
	id      string
	c       *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	send    chan []byte
	mu      sync.Mutex
	clients map[uint32]*clientConn
	nextSID atomic.Uint32
}

// write enqueues b to the host's single writer goroutine. The underlying
// WebSocket write is always bound to h.ctx (never to callerCtx), so a single
// client or webhook request cancelling cannot tear down the host tunnel.
func (h *hostConn) write(callerCtx context.Context, b []byte) error {
	select {
	case <-h.ctx.Done():
		return h.ctx.Err()
	default:
	}
	select {
	case h.send <- b:
		return nil
	case <-h.ctx.Done():
		return h.ctx.Err()
	case <-callerCtx.Done():
		return callerCtx.Err()
	}
}

// writeClose best-effort enqueues a FrameClose for sid without blocking on
// slow host I/O or risking host connection teardown.
func (h *hostConn) writeClose(sid uint32) {
	frame := EncodeFrame(FrameClose, sid, nil)
	select {
	case <-h.ctx.Done():
		return
	case h.send <- frame:
		return
	default:
	}
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case <-h.ctx.Done():
	case h.send <- frame:
	case <-t.C:
	}
}

func (h *hostConn) writeLoop() {
	for {
		select {
		case <-h.ctx.Done():
			return
		case b := <-h.send:
			wctx, cancel := context.WithTimeout(h.ctx, relayWriteTimeout)
			err := h.c.Write(wctx, websocket.MessageBinary, b)
			cancel()
			if err != nil {
				h.cancel()
				_ = h.c.CloseNow()
				return
			}
		}
	}
}

// Close shuts down all active host and client WebSocket connections and
// prevents new connections from registering. Safe to call more than once.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	hosts := make([]*hostConn, 0, len(s.hosts))
	for _, h := range s.hosts {
		hosts = append(hosts, h)
	}
	s.hosts = map[string]*hostConn{}
	s.mu.Unlock()

	for _, h := range hosts {
		h.cancel()
		h.mu.Lock()
		clients := make([]*clientConn, 0, len(h.clients))
		for _, cc := range h.clients {
			clients = append(clients, cc)
		}
		h.mu.Unlock()
		for _, cc := range clients {
			cc.cancel()
			_ = cc.c.CloseNow()
		}
		_ = h.c.CloseNow()
		s.dropHostHooks(h)
	}
	return nil
}

// NewServer makes a relay server.
func NewServer(cfg ServerConfig) *Server {
	if cfg.MaxHosts == 0 {
		cfg.MaxHosts = 1000
	}
	if cfg.MaxClients == 0 {
		cfg.MaxClients = 32
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Server{cfg: cfg, hosts: map[string]*hostConn{}}
}

// Online reports whether a host is connected.
func (s *Server) Online(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hosts[id] != nil
}

// Handler serves /v1/host, /v1/client, /healthz and the web app.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/host", s.serveHost)
	mux.HandleFunc("GET /v1/client", s.serveClient)
	mux.HandleFunc("POST /v1/hooks/{token}", s.serveHook)
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"online": s.Online(r.URL.Query().Get("host"))})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if s.cfg.Web != nil {
		mux.Handle("/", spa.Handler(s.cfg.Web))
	}
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer") // pairing links carry secrets in the fragment
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.cfg.Origins})
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(MaxFrame + 64)
	return c, nil
}

func (s *Server) serveHost(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		http.Error(w, "relay shutting down", http.StatusServiceUnavailable)
		return
	}
	pub, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("pub"))
	if err != nil || len(pub) != 65 {
		http.Error(w, "pub must be a base64url P-256 public key", http.StatusBadRequest)
		return
	}
	c, err := s.accept(w, r)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// prove possession of the key behind the id
	ch := make([]byte, 32)
	_, _ = rand.Read(ch)
	if err := writeJSON(ctx, c, authMsg{Challenge: ch}); err != nil {
		return
	}
	actx, acancel := context.WithTimeout(ctx, 10*time.Second)
	var ans authMsg
	err = readJSON(actx, c, &ans)
	acancel()
	if err != nil || !VerifyHost(pub, ch, ans.Sig) {
		_ = writeJSON(ctx, c, authMsg{Error: "host authentication failed"})
		c.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}
	id := HostIDOf(pub)
	h := &hostConn{id: id, c: c, ctx: ctx, cancel: cancel, send: make(chan []byte, 256), clients: map[uint32]*clientConn{}}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		c.Close(websocket.StatusGoingAway, "relay shutting down")
		return
	}
	if len(s.hosts) >= s.cfg.MaxHosts && s.hosts[id] == nil {
		s.mu.Unlock()
		_ = writeJSON(ctx, c, authMsg{Error: "relay is full"})
		c.Close(websocket.StatusTryAgainLater, "full")
		return
	}
	old := s.hosts[id]
	s.hosts[id] = h
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.hosts[id] == h {
			delete(s.hosts, id)
		}
		s.mu.Unlock()
		h.mu.Lock()
		clients := make([]*clientConn, 0, len(h.clients))
		for _, cc := range h.clients {
			clients = append(clients, cc)
		}
		h.mu.Unlock()
		for _, cc := range clients {
			cc.cancel()
			_ = cc.c.CloseNow()
		}
		s.dropHostHooks(h)
		s.cfg.Log.Info("host offline", "host", id)
	}()
	if old != nil {
		old.cancel() // the same host reconnected; drop the stale link without blocking
		_ = old.c.CloseNow()
	}
	if err := writeJSON(ctx, c, authMsg{OK: true, ID: id}); err != nil {
		return
	}
	go h.writeLoop()
	s.cfg.Log.Info("host online", "host", id)
	go keepalive(ctx, c)
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageText {
			var m hookTokensMsg
			if json.Unmarshal(b, &m) == nil && m.Hooks != nil {
				s.setHostHooks(h, m.Hooks)
			}
			continue
		}
		if typ != websocket.MessageBinary {
			continue
		}
		ft, sid, payload, err := DecodeFrame(b)
		if err != nil {
			continue
		}
		if ft == FrameHookOK {
			s.hookAnswered(h, sid, payload)
			continue
		}
		h.mu.Lock()
		cc := h.clients[sid]
		h.mu.Unlock()
		if cc == nil {
			continue
		}
		switch ft {
		case FrameData:
			select {
			case cc.send <- payload:
			default:
				cc.cancel()
				_ = cc.c.CloseNow()
			}
		case FrameClose:
			cc.cancel()
			_ = cc.c.CloseNow()
		}
	}
}

func (s *Server) serveClient(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("host")
	s.mu.Lock()
	closed := s.closed
	h := s.hosts[id]
	s.mu.Unlock()
	if closed {
		http.Error(w, "relay shutting down", http.StatusServiceUnavailable)
		return
	}
	c, err := s.accept(w, r)
	if err != nil {
		return
	}
	defer c.CloseNow()
	if h == nil {
		c.Close(4404, "host offline")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel) // host gone → drop the device
	defer stop()
	cc := &clientConn{c: c, send: make(chan []byte, 64), cancel: cancel}
	h.mu.Lock()
	if len(h.clients) >= s.cfg.MaxClients {
		h.mu.Unlock()
		c.Close(websocket.StatusTryAgainLater, "too many devices")
		return
	}
	sid := h.nextSID.Add(1)
	h.clients[sid] = cc
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, sid)
		h.mu.Unlock()
		h.writeClose(sid)
		c.CloseNow()
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case payload := <-cc.send:
				wctx, wc := context.WithTimeout(ctx, 30*time.Second)
				err := c.Write(wctx, websocket.MessageBinary, payload)
				wc()
				if err != nil {
					cancel()
					c.Close(websocket.StatusGoingAway, "write failed")
					return
				}
			}
		}
	}()
	if err := h.write(ctx, EncodeFrame(FrameOpen, sid, nil)); err != nil {
		return
	}
	go keepalive(ctx, c)
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		if err := h.write(ctx, EncodeFrame(FrameData, sid, b)); err != nil {
			return
		}
	}
}

// keepalive pings so idle links survive proxies and dead peers are noticed.
func keepalive(ctx context.Context, c *websocket.Conn) {
	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				c.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}

func writeJSON(ctx context.Context, c *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, relayAuthTimeout)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}

func readJSON(ctx context.Context, c *websocket.Conn, v any) error {
	typ, b, err := c.Read(ctx)
	if err != nil {
		return err
	}
	if typ != websocket.MessageText {
		return errors.New("expected a text message")
	}
	return json.Unmarshal(b, v)
}
