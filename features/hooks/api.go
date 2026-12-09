package hooks

import (
	"context"
	"errors"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// APIPlugin exposes desktop-only CRUD and test endpoints for lifecycle hooks.
//
//	GET    /api/lifecycle-hooks
//	POST   /api/lifecycle-hooks
//	PUT    /api/lifecycle-hooks/{id}
//	DELETE /api/lifecycle-hooks/{id}
//	POST   /api/lifecycle-hooks/{id}/test
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/hooks-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Desktop REST API for declarative lifecycle hooks.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)

		// Desktop-only: shell hooks are host-level configuration.
		desktop := []string{"desktop"}

		g.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/lifecycle-hooks",
			Devices: desktop,
			Handle: func(_ context.Context, _ *gateway.Request) (any, error) {
				return map[string]any{"hooks": s.List()}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/lifecycle-hooks",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var in HookInput
				if err := r.Decode(&in); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				h, err := s.Save("", in)
				if err != nil {
					return nil, apiErr(err)
				}
				return map[string]any{"hook": h}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "PUT",
			Path:    "/api/lifecycle-hooks/{id}",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var in HookInput
				if err := r.Decode(&in); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				h, err := s.Save(r.Params["id"], in)
				if err != nil {
					return nil, apiErr(err)
				}
				return map[string]any{"hook": h}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "DELETE",
			Path:    "/api/lifecycle-hooks/{id}",
			Devices: desktop,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if err := s.Delete(r.Params["id"]); err != nil {
					return nil, apiErr(err)
				}
				return map[string]any{"ok": true}, nil
			},
		})

		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/lifecycle-hooks/{id}/test",
			Devices: desktop,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var in TestInput
				if len(r.Body) > 0 {
					if err := r.Decode(&in); err != nil {
						return nil, gateway.BadRequest("%v", err)
					}
				}
				res, err := s.Test(ctx, r.Params["id"], in)
				if err != nil {
					return nil, apiErr(err)
				}
				return res, nil
			},
		})

		return nil
	},
})

func apiErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return gateway.NotFound()
	}
	var ve *ValidationError
	if errors.As(err, &ve) {
		return gateway.BadRequest("%s", ve.Msg)
	}
	return err
}
