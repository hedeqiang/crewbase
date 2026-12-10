package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin exposes desktop-only PTY terminal endpoints:
//
//	GET  /ws/terminal?agent={id}&cols={c}&rows={r}&restart={0|1}&token={tok}  (bidirectional WebSocket)
//	POST /api/agents/{id}/terminal/start
//	POST /api/agents/{id}/terminal/input
//	POST /api/agents/{id}/terminal/resize
//	POST /api/agents/{id}/terminal/stop
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/terminal-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Desktop WebSocket + REST endpoints for interactive workspace PTY terminals.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		desktop := []string{"desktop"}

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/start",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Cols    int  `json:"cols"`
					Rows    int  `json:"rows"`
					Restart bool `json:"restart"`
				}
				if len(r.Body) > 0 {
					if err := r.Decode(&b); err != nil {
						return nil, gateway.BadRequest("%v", err)
					}
				}
				st, err := s.Start(r.Params["id"], "", b.Cols, b.Rows, b.Restart)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/input",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Data string `json:"data"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				if err := s.Write(r.Params["id"], []byte(b.Data)); err != nil {
					if errors.Is(err, ErrNotRunning) {
						return nil, gateway.BadRequest("terminal not running")
					}
					return nil, err
				}
				return map[string]any{"ok": true}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/resize",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Cols int `json:"cols"`
					Rows int `json:"rows"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				_ = s.Resize(r.Params["id"], b.Cols, b.Rows)
				return map[string]any{"ok": true}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/stop",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				s.Stop(r.Params["id"])
				return map[string]any{"ok": true}, nil
			},
		})

		// Pointer-typed handler so Gateway.Mount cleanup comparison never panics.
		g.Mount(c, "/ws/terminal", &terminalWSHandler{g: g, s: s})
		return nil
	},
})

type terminalWSHandler struct {
	g *gateway.Gateway
	s *Service
}

func (h *terminalWSHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			tok = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	dev, _, ok := h.g.Verify(tok)
	if !ok || dev != "desktop" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
	if agentID == "" {
		http.Error(w, "agent required", http.StatusBadRequest)
		return
	}
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	restart := r.URL.Query().Get("restart") == "1"

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(256 * 1024)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	writeText := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wc := context.WithTimeout(ctx, 5*time.Second)
		defer wc()
		return conn.Write(wctx, websocket.MessageText, b)
	}
	writeBytes := func(p []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wc := context.WithTimeout(ctx, 5*time.Second)
		defer wc()
		return conn.Write(wctx, websocket.MessageBinary, p)
	}

	st, replay, ch, unsub, err := h.s.AttachOrStart(agentID, "", cols, rows, restart)
	if err != nil {
		_ = writeText(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	defer unsub()

	if err := writeText(map[string]any{
		"type":    "status",
		"running": st.Running,
		"pid":     st.PID,
		"cwd":     st.Cwd,
		"shell":   st.Shell,
	}); err != nil {
		return
	}
	if len(replay) > 0 {
		if err := writeBytes(replay); err != nil {
			return
		}
	}

	// Reader goroutine: accepts raw binary keystrokes or JSON control frames.
	go func() {
		defer cancel()
		for {
			typ, msg, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				_ = h.s.Write(agentID, msg)
				continue
			}
			var ctrl struct {
				Type string `json:"type"`
				Data string `json:"data"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(msg, &ctrl) != nil {
				continue
			}
			switch ctrl.Type {
			case "input":
				_ = h.s.Write(agentID, []byte(ctrl.Data))
			case "resize":
				if ctrl.Cols > 0 && ctrl.Rows > 0 {
					_ = h.s.Resize(agentID, ctrl.Cols, ctrl.Rows)
				}
			}
		}
	}()

	// Writer loop: streams raw PTY output bytes directly as binary WebSocket frames.
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, pc := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pctx)
			pc()
			if err != nil {
				return
			}
		case ev := <-ch:
			if ev.Kind == "chunk" && len(ev.Data) > 0 {
				if err := writeBytes(ev.Data); err != nil {
					return
				}
			} else if ev.Kind == "exit" {
				_ = writeText(map[string]any{"type": "exit"})
			}
		}
	}
}
