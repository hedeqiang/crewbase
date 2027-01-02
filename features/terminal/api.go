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

	"github.com/hedeqiang/crewbase/core/agent"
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
	Optional:    []string{agent.ServiceKey},
	Description: "Desktop WebSocket + REST endpoints for interactive workspace PTY terminals.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		desktop := []string{"desktop"}
		checkAgent := func(agentID string) error {
			if reg, ok := kernel.Lookup[*agent.Registry](c, agent.ServiceKey); ok && reg != nil {
				if _, ok := reg.Get(agentID); !ok {
					return gateway.NotFound()
				}
			} else if s.agents != nil {
				if reg := s.agents(); reg != nil {
					if _, ok := reg.Get(agentID); !ok {
						return gateway.NotFound()
					}
				}
			}
			return nil
		}

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/start",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if err := checkAgent(r.Params["id"]); err != nil {
					return nil, err
				}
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
				return gateway.ClientResult(s.Start(r.Params["id"], "", b.Cols, b.Rows, b.Restart))
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/agents/{id}/terminal/input",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if err := checkAgent(r.Params["id"]); err != nil {
					return nil, err
				}
				var b struct {
					Data string `json:"data"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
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
				if err := checkAgent(r.Params["id"]); err != nil {
					return nil, err
				}
				var b struct {
					Cols int `json:"cols"`
					Rows int `json:"rows"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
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
				if err := checkAgent(r.Params["id"]); err != nil {
					return nil, err
				}
				s.Stop(r.Params["id"])
				return map[string]any{"ok": true}, nil
			},
		})

		// Pointer-typed handler so Gateway.Mount cleanup comparison never panics.
		g.Mount(c, "/ws/terminal", &terminalWSHandler{g: g, s: s, checkAgent: checkAgent})
		return nil
	},
})

type terminalWSHandler struct {
	g          *gateway.Gateway
	s          *Service
	checkAgent func(agentID string) error
}

func (h *terminalWSHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
	// a shell acts on the agent: judged as a write to its terminal, with the
	// guard of the REST routes beside it, and closed once access is lost
	auth, err := h.g.AuthorizeMount(r, "/api/agents/{id}/terminal/resize", http.MethodPost, map[string]string{"id": agentID})
	if err != nil {
		gateway.WriteMountError(w, err)
		return
	}
	if agentID == "" {
		http.Error(w, "agent required", http.StatusBadRequest)
		return
	}
	if h.checkAgent != nil {
		if err := h.checkAgent(agentID); err != nil {
			gateway.WriteMountError(w, err)
			return
		}
	}
	h.s.ServeSocket(w, r, auth, agentID, "", false)
}

// ServeSocket streams a single authenticated PTY. Bind input to this exact
// process so an old socket can never type into a replacement shell.
func (s *Service) ServeSocket(w http.ResponseWriter, r *http.Request, auth *gateway.Mounted, key, cwd string, observe bool) {
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	restart := !observe && r.URL.Query().Get("restart") == "1"
	resume := observe || r.URL.Query().Get("resume") == "1"

	conn, err := gateway.AcceptWS(w, r, auth.WSOrigins()...)
	if err != nil {
		return
	}
	// Defer order (LIFO): conn.Close(1000) runs first while baseCtx is still
	// alive so a normal exit completes the WebSocket close handshake cleanly,
	// then cancel() stops auth.Hold's ticker and reader goroutine, then
	// conn.CloseNow() ensures TCP teardown if Close failed.
	defer conn.CloseNow()
	conn.SetReadLimit(256 * 1024)

	baseCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ctx := auth.Hold(baseCtx)
	defer conn.Close(websocket.StatusNormalClosure, "")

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

	ts, replay, ch, err := s.attach(key, cwd, cols, rows, restart, resume)
	if err != nil {
		_ = writeText(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	defer ts.unsubscribe(ch)
	if err := ts.waitReady(ctx); err != nil {
		_ = writeText(map[string]any{"type": "error", "error": err.Error()})
		return
	}
	st := ts.status()

	if err := writeText(map[string]any{
		"type":        "status",
		"running":     st.Running,
		"pid":         st.PID,
		"cwd":         st.Cwd,
		"shell":       st.Shell,
		"replayBytes": len(replay),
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
				if !observe {
					if _, err := ts.proc.Write(msg); err != nil {
						return
					}
				}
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
				if !observe {
					if _, err := ts.proc.Write([]byte(ctrl.Data)); err != nil {
						return
					}
				}
			case "resize":
				if ctrl.Cols > 0 && ctrl.Rows > 0 {
					_ = ts.proc.Resize(ctrl.Cols, ctrl.Rows)
				}
			}
		}
	}()

	// Only batch bytes already waiting. An isolated keystroke echo goes
	// straight to the socket, without a timer or another copy.
	var batch []byte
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
		case ev, ok := <-ch:
			if !ok {
				return
			}
			data := ev.Data
			if ev.Kind == "chunk" && len(ch) > 0 {
				batch, ev = drainOutput(batch[:0], ev, ch)
				data = batch
			}
			if len(data) > 0 {
				if err := writeBytes(data); err != nil {
					return
				}
			}
			if ev.Kind == "exit" {
				ts.mu.Lock()
				exitErr := ts.exitErr
				ts.mu.Unlock()
				if exitErr != nil && s.command != nil {
					_ = writeText(map[string]any{"type": "exit", "error": exitErr.Error()})
				} else {
					_ = writeText(map[string]any{"type": "exit"})
				}
				return
			}
		}
	}
}

// drainOutput has the only receiver of this subscription. Stop at a
// bounded frame size or the exit event, which follows the final bytes.
func drainOutput(dst []byte, ev Event, ch <-chan Event) ([]byte, Event) {
	for ev.Kind == "chunk" {
		dst = append(dst, ev.Data...)
		if len(dst) >= 64<<10 || len(ch) == 0 {
			break
		}
		ev = <-ch
	}
	return dst, ev
}
