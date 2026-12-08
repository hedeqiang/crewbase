package artideck

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin is Settings › Artideck (desktop only: installs and runs Artideck
// on this computer).
//
//	GET  /api/artideck            status
//	GET  /api/artideck/latest     newest version on npm
//	POST /api/artideck/install    {version?}  install/update and enable
//	POST /api/artideck/enabled    {enabled}
//	POST /api/artideck/workflow   {workflow}
//	POST /api/artideck/start      start local Artideck server now
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/artideck-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Settings › Artideck: install, update, toggle enabled/workflow, and manage the local server.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/artideck",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) { return s.Status(ctx), nil }})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/artideck/latest",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				v, err := s.Latest(ctx)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]string{"version": v}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/artideck/install",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Version string `json:"version"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
				defer cancel()
				st, err := s.Install(ctx, b.Version)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/artideck/enabled",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Enabled bool `json:"enabled"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				if err := s.SetEnabled(ctx, b.Enabled); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return s.Status(ctx), nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/artideck/workflow",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Workflow bool `json:"workflow"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				if err := s.SetWorkflow(b.Workflow); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return s.Status(ctx), nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/artideck/start",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer cancel()
				if err := s.StartServer(ctx); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return s.Status(ctx), nil
			}})
		return nil
	},
})
