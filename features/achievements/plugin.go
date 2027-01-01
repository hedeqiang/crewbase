package achievements

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type accessChecker interface {
	Agent(deviceID string, a *agent.Agent) bool
}

type adminChecker interface {
	Admin(deviceID string) bool
}

func resolveAccess(c *kernel.Context, agents *agent.Registry, r *gateway.Request) (visible func(string) bool, isAdmin bool) {
	acc, hasAcc := kernel.Lookup[accessChecker](c, "access")
	adm, hasAdm := kernel.Lookup[adminChecker](c, "access")
	if !hasAcc {
		if r.Device == "viewer" {
			return nil, false
		}
		return nil, true
	}
	isAdmin = hasAdm && adm.Admin(r.DeviceID) && r.Device != "viewer"
	return func(agentID string) bool {
		if agents != nil {
			if a, ok := agents.Get(agentID); ok {
				return acc.Agent(r.DeviceID, a)
			}
		}
		// Unknown/deleted agents are visible only to host admins.
		return isAdmin
	}, isAdmin
}

// Config configures @crewbase/achievements.
type Config struct {
	Dir string `json:"dir"`
}

// Plugin registers the achievements & upgradeable badges subsystem.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/achievements",
	Inject:      []string{gateway.ServiceKey, session.ServiceKey, agent.ServiceKey},
	Optional:    []string{llm.ServiceKey},
	Description: "120 upgradeable 5-tier achievement badges, 16 constellations, weekly bounties, titles, 20 commander ranks, SQLite persistence, and live SSE unlock notifications.",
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
		svc.llms, _ = kernel.Lookup[*llm.Registry](c, llm.ServiceKey)
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}

		session.OnEvent.Listen(c, svc.enqueueSession)
		OnCustom.Listen(c, svc.Record)
		svc.listenSources(c)
		c.GoLoop("achievements/worker", kernel.Supervised(svc.worker))

		gw.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/achievements",
			Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				scope := r.HTTP.URL.Query().Get("scope")
				norm := scope
				if norm == "" || norm == "all" {
					norm = ScopeGlobal
				}
				norm = strings.TrimPrefix(norm, "agent:")
				vis, isAdmin := resolveAccess(c, agents, r)
				if norm != ScopeGlobal && vis != nil && !vis(norm) {
					return nil, gateway.NotFound()
				}
				return svc.SnapshotFor(norm, vis, isAdmin), nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/achievements/{id}",
			Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				vis, isAdmin := resolveAccess(c, agents, r)
				det, err := svc.DetailFor(r.Params["id"], vis, isAdmin)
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
		slotOf := func(r *gateway.Request) (int, error) {
			n, err := strconv.Atoi(r.Params["slot"])
			if err != nil {
				return 0, gateway.BadRequest("invalid slot")
			}
			return n, nil
		}
		gw.Handle(c, gateway.Route{
			Method: "POST",
			Path:   "/api/achievements/quests/{slot}/claim",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				n, err := slotOf(r)
				if err != nil {
					return nil, err
				}
				board, unlocks, err := svc.ClaimQuest(n)
				if err != nil {
					return nil, gateway.BadRequest("%s", err.Error())
				}
				if unlocks == nil {
					unlocks = []UnlockEvent{}
				}
				return map[string]any{"quests": board, "unlocks": unlocks}, nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method: "POST",
			Path:   "/api/achievements/quests/{slot}/reroll",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				n, err := slotOf(r)
				if err != nil {
					return nil, err
				}
				board, err := svc.RerollQuest(n)
				if err != nil {
					return nil, gateway.BadRequest("%s", err.Error())
				}
				return map[string]any{"quests": board}, nil
			},
		})
		gw.Handle(c, gateway.Route{
			Method: "PUT",
			Path:   "/api/achievements/title",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var body struct {
					Title string `json:"title"`
				}
				if err := json.Unmarshal(r.Body, &body); err != nil {
					return nil, gateway.BadRequest("invalid json")
				}
				id, err := svc.SetTitle(body.Title)
				if err != nil {
					return nil, gateway.BadRequest("%s", err.Error())
				}
				return map[string]any{"title": id}, nil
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
