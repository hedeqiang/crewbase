package openartifact

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/internal/addonapi"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin is Settings › Open Artifact (desktop only: it installs and runs
// a program on this computer).
//
//	GET  /api/open-artifact            status
//	GET  /api/open-artifact/latest     the newest version on npm
//	POST /api/open-artifact/install    {version?}  install (or update) and turn on
//	POST /api/open-artifact/enabled    {enabled}
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/open-artifact-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Settings › Open Artifact: install, update, turn on and off.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		addonapi.Register(c, g, "/api/open-artifact", 10*time.Minute, s)
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/open-artifact/enabled",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Enabled bool `json:"enabled"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				if err := s.SetEnabled(b.Enabled); err != nil {
					return nil, err
				}
				return s.Status(ctx), nil
			}})
		return nil
	},
})
