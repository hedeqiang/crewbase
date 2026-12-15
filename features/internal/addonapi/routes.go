// Package addonapi registers the desktop settings routes shared by installable add-ons.
package addonapi

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type installer[T any] interface {
	Status(context.Context) T
	Latest(context.Context) (string, error)
	Install(context.Context, string) (T, error)
}

// Register leaves enablement and configuration to the individual add-on.
func Register[T any](c *kernel.Context, g *gateway.Gateway, base string, timeout time.Duration, s installer[T]) {
	g.Handle(c, gateway.Route{Method: "GET", Path: base,
		Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
			return s.Status(ctx), nil
		}})
	g.Handle(c, gateway.Route{Method: "GET", Path: base + "/latest",
		Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
			v, err := s.Latest(ctx)
			if err != nil {
				return nil, gateway.BadRequest("%v", err)
			}
			return map[string]string{"version": v}, nil
		}})
	g.Handle(c, gateway.Route{Method: "POST", Path: base + "/install",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var b struct {
				Version string `json:"version"`
			}
			if err := r.Decode(&b); err != nil {
				return nil, err
			}
			// The download continues even when the settings page is closed.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
			defer cancel()
			return gateway.ClientResult(s.Install(ctx, b.Version))
		}})
}
