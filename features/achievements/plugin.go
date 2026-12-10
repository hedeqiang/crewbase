package achievements

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Config configures @crewbase/achievements.
type Config struct {
	Dir string `json:"dir"`
}

// Plugin registers the achievements & upgradeable badges subsystem.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/achievements",
	Inject:      []string{gateway.ServiceKey, session.ServiceKey, agent.ServiceKey},
	Description: "60 upgradeable 5-tier achievement badges, 10 commander ranks, SQLite persistence, and live SSE unlock notifications.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		root := cfg.Dir
		if root == "" {
			if home, err := os.UserHomeDir(); err == nil {
				root = filepath.Join(home, ".crewbase")
			} else {
				root = ".crewbase"
			}
		}

		gw := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		sessions := kernel.Use[*session.Store](c, session.ServiceKey)
		agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)

		svc, err := newService(root, sessions, agents, gw)
		if err != nil {
			return err
		}
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}

		session.OnEvent.Listen(c, svc.enqueueSession)
		OnCustom.Listen(c, svc.Record)
		c.Go(svc.worker)

		gw.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/achievements",
			Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				scope := r.HTTP.URL.Query().Get("scope")
				return svc.Snapshot(scope), nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/achievements/{id}",
			Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				det, err := svc.Detail(r.Params["id"])
				if err != nil {
					return nil, gateway.NotFound()
				}
				return det, nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method: "PUT",
			Path:   "/api/achievements/pinned",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var body struct {
					BadgeIDs []string `json:"badgeIds"`
				}
				if err := json.Unmarshal(r.Body, &body); err != nil {
					return nil, gateway.BadRequest("invalid json")
				}
				return map[string]any{"pinned": svc.SetPinned(body.BadgeIDs)}, nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method: "POST",
			Path:   "/api/achievements/seen",
			Handle: func(_ context.Context, _ *gateway.Request) (any, error) {
				svc.MarkSeen()
				return map[string]any{"ok": true}, nil
			},
		})
		return nil
	},
})
