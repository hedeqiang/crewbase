package schedule

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Plugin provides the schedule service. Config: {"dir": "${root}"}.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/schedule",
	Optional:    []string{credentials.ServiceKey},
	Description: "Cron / interval / webhook triggers with idempotent delivery.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir string `json:"dir"`
		}](c)
		if err != nil {
			return err
		}
		s, err := New(c, cfg.Dir, nil)
		if err != nil {
			return err
		}
		c.GoLoop("schedule/tick", kernel.Supervised(func(ctx context.Context) {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.Tick(ctx)
				}
			}
		}))
		return c.Provide(ServiceKey, s)
	},
})

type authenticatedHook struct{}

// WebhookPlugin exposes POST /api/hooks/{id} (authenticated by the hook's
// own secret via the X-Crewbase-Secret header, never the desktop token).
var WebhookPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/webhook",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Webhook triggers on the gateway.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/hooks/{id}", Public: true,
			Validate: func(r *gateway.Request) error {
				ctx := r.HTTP.Context()
				key, ok := s.authenticate(ctx, r.Params["id"], r.HTTP.Header.Get("X-Crewbase-Secret"))
				if !ok {
					return &gateway.Error{Status: 401, Code: "unauthorized", Message: "missing or invalid token"}
				}
				r.HTTP = r.HTTP.WithContext(context.WithValue(ctx, authenticatedHook{}, key))
				return nil
			},
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				// Detach from the HTTP request: the handler only enqueues.
				key, ok := r.HTTP.Context().Value(authenticatedHook{}).(hookKey)
				if !ok {
					return nil, &gateway.Error{Status: 401, Code: "unauthorized", Message: "missing authentication"}
				}
				err := s.trigger(context.WithoutCancel(ctx), r.Params["id"], r.HTTP.Header.Get("Idempotency-Key"), r.Body, &key)
				if err != nil {
					return nil, gateway.Conflict("%v", err)
				}
				return map[string]bool{"accepted": true}, nil
			}})
		return nil
	},
})
