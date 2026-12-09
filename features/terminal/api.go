package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin exposes desktop-only PTY terminal endpoints:
//
//	POST /api/agents/{id}/terminal/start
//	POST /api/agents/{id}/terminal/input
//	POST /api/agents/{id}/terminal/resize
//	POST /api/agents/{id}/terminal/stop
//	GET  /api/terminal/stream?agent={id}&token={tok}   (SSE)
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/terminal-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Desktop REST + SSE endpoints for interactive workspace PTY terminals.",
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
				if err := s.Write(r.Params["id"], b.Data); err != nil {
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

		// SSE live stream endpoint (desktop-only auth, mounted outside /api/ so g.Mount handles streaming).
		g.Mount(c, "/stream/terminal", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := strings.TrimSpace(r.URL.Query().Get("token"))
			if tok == "" {
				if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
					tok = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
				}
			}
			dev, _, ok := g.Verify(tok)
			if !ok || dev != "desktop" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
			if agentID == "" {
				http.Error(w, "agent required", http.StatusBadRequest)
				return
			}
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "streaming unsupported", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Accel-Buffering", "no")

			_, ch, unsub := s.Subscribe(agentID)
			defer unsub()

			_, _ = fmt.Fprint(w, ": connected\n\n")
			flusher.Flush()

			ping := time.NewTicker(20 * time.Second)
			defer ping.Stop()

			for {
				select {
				case <-r.Context().Done():
					return
				case <-ping.C:
					_, _ = fmt.Fprint(w, ": ping\n\n")
					flusher.Flush()
				case ev := <-ch:
					b, _ := json.Marshal(ev)
					_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
					flusher.Flush()
				}
			}
		}))

		return nil
	},
})
