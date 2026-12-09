package lark

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin is Settings › Lark CLI (desktop only: installs and configures
// lark-cli on this computer).
//
//	GET  /api/lark                 status
//	GET  /api/lark/latest          newest version on GitHub / npmmirror
//	POST /api/lark/install         {version?}  install/update and enable
//	POST /api/lark/enabled         {enabled}
//	POST /api/lark/config          {brand, appId, appSecret}
//	POST /api/lark/config/from-im  {gatewayId}
//	POST /api/lark/config/new      {brand?}
//	POST /api/lark/login           {domains?}
//	POST /api/lark/logout          sign out user token
//	POST /api/lark/refresh         verify auth status against server
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/lark-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Settings › Lark CLI: install, configure app, OAuth login, and toggle agent tools.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)

		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/lark",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				return s.Status(ctx), nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/lark/latest",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				v, err := s.Latest(ctx)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]string{"version": v}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/install",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Version string `json:"version"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
				st, err := s.Install(tctx, b.Version)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/enabled",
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
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/config",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Brand     string `json:"brand"`
					AppID     string `json:"appId"`
					AppSecret string `json:"appSecret"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				st, err := s.Configure(ctx, b.Brand, b.AppID, b.AppSecret)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/config/from-im",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					GatewayID string `json:"gatewayId"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				st, err := s.ConfigureFromIM(ctx, b.GatewayID)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/config/new",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Brand string `json:"brand"`
				}
				_ = r.Decode(&b)
				st, err := s.StartNewApp(ctx, b.Brand)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/login",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Domains []string `json:"domains"`
				}
				_ = r.Decode(&b)
				st, err := s.StartLogin(ctx, b.Domains)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/logout",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				st, err := s.Logout(ctx)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/refresh",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				st, err := s.Verify(ctx)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return st, nil
			}})
		return nil
	},
})
