package lark

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/internal/addonapi"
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
		addonapi.Register(c, g, "/api/lark", 5*time.Minute, s)
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/enabled",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Enabled bool `json:"enabled"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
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
					return nil, err
				}
				return gateway.ClientResult(s.Configure(ctx, b.Brand, b.AppID, b.AppSecret))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/config/from-im",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					GatewayID string `json:"gatewayId"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.ConfigureFromIM(ctx, b.GatewayID))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/config/new",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Brand string `json:"brand"`
				}
				_ = r.Decode(&b)
				return gateway.ClientResult(s.StartNewApp(ctx, b.Brand))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/login",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Domains []string `json:"domains"`
				}
				_ = r.Decode(&b)
				return gateway.ClientResult(s.StartLogin(ctx, b.Domains))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/logout",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				return gateway.ClientResult(s.Logout(ctx))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/lark/refresh",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				return gateway.ClientResult(s.Verify(ctx))
			}})
		return nil
	},
})
