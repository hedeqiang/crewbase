package localagent

import (
	"context"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin exposes passive local CLI detection and configuration routes.
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/local-agent-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "REST API for discovering and configuring local CLI coding agents.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		svc := kernel.Use[*Service](c, ServiceKey)

		// Owner-paired mobile devices may read the catalog so badges/names render;
		// only the local desktop owner may modify executable paths or switches.
		g.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/local-agents",
			Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if !r.LocalOwner() {
					acc, ok := kernel.Lookup[interface{ ChatOwner(string) string }](c, "access")
					if !ok || r.DeviceID == "" || acc.ChatOwner(r.DeviceID) != "" {
						return map[string]any{"agents": []AgentInfo{}}, nil
					}
				}
				items := svc.List()
				if !r.LocalOwner() {
					for i := range items {
						items[i].Path = ""
						items[i].CustomPath = ""
						items[i].LoginHint = ""
					}
				}
				return map[string]any{"agents": items}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method: "PATCH",
			Path:   "/api/local-agents/{id}",
			Validate: func(r *gateway.Request) error {
				if !r.LocalOwner() {
					return &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "only the local desktop owner may configure local CLI paths"}
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					CustomPath *string `json:"customPath"`
					Enabled    *bool   `json:"enabled"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				updated, err := svc.Update(r.Params["id"], b.CustomPath, b.Enabled)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]any{
					"agent":  updated,
					"agents": svc.List(),
				}, nil
			},
		})
		return nil
	},
})
