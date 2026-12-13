package heartbeat

import (
	"context"
	"errors"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// access is the teams plugin's view of who sees what (nil without it: one
// person, everything is theirs).
type access interface {
	Session(deviceID, id string) bool
	Agents(deviceID string, ids []string, act bool) bool
}

// APIPlugin exposes the heartbeat engine and nudge inbox on the gateway.
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/heartbeat-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Remote methods and live updates for the contextual heartbeat engine and nudges.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		mobile := []string{"mobile", "im"}

		Changed.Listen(c, func(ev ChangeEvent) {
			g.Hub().Publish("heartbeat.changed", ev)
		})

		acc := func() access {
			a, _ := kernel.Lookup[access](c, "access")
			return a
		}
		sees := func(r *gateway.Request, agentID string, act bool) bool {
			a := acc()
			return a == nil || a.Agents(r.DeviceID, []string{agentID}, act)
		}

		visible := func(r *gateway.Request, n Nudge) bool {
			if !sees(r, n.Agent, false) {
				return false
			}
			a := acc()
			return a == nil || n.Session == "" || a.Session(r.DeviceID, n.Session)
		}
		// GET /api/heartbeat (mobile allowed)
		g.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/heartbeat",
			Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				cfg := s.Config()
				if acc() != nil {
					filtered := make(map[string]AgentConfig, len(cfg.Agents))
					for id, ac := range cfg.Agents {
						if sees(r, id, false) {
							filtered[id] = ac
						}
					}
					cfg.Agents = filtered
				}

				agents := []AgentStatus{}
				for _, st := range s.Statuses() {
					if sees(r, st.Agent, false) {
						agents = append(agents, st)
					}
				}

				nudges := []Nudge{}
				unread := 0
				for _, n := range s.Nudges() {
					if visible(r, n) {
						nudges = append(nudges, n)
						if n.Status == NudgeUnread {
							unread++
						}
					}
				}

				return map[string]any{
					"config":      cfg,
					"agents":      agents,
					"nudges":      nudges,
					"unread":      unread,
					"nudgesToday": s.NudgesToday(),
					"quietNow":    s.QuietNow(),
				}, nil
			},
		})

		// PUT /api/heartbeat (desktop only)
		g.Handle(c, gateway.Route{
			Method: "PUT",
			Path:   "/api/heartbeat",
			Validate: func(r *gateway.Request) error {
				var cfg Config
				if err := r.Decode(&cfg); err != nil {
					return err
				}
				if err := cfg.Validate(); err != nil {
					return gateway.BadRequest("%v", err)
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var cfg Config
				_ = r.Decode(&cfg)
				if cfg.Agents == nil {
					cfg.Agents = map[string]AgentConfig{}
				}
				for id := range cfg.Agents {
					if !sees(r, id, true) {
						return nil, gateway.NotFound()
					}
				}
				for id, ac := range s.Config().Agents {
					if !sees(r, id, true) {
						cfg.Agents[id] = ac
					}
				}
				out, err := s.SetConfig(cfg)
				for id := range out.Agents {
					if !sees(r, id, false) {
						delete(out.Agents, id)
					}
				}
				if err != nil {
					if errors.Is(err, ErrInvalidConfig) {
						return nil, gateway.BadRequest("%v", err)
					}
					return nil, err
				}
				return map[string]any{"config": out}, nil
			},
		})

		// POST /api/heartbeat/{agent}/pulse (desktop only)
		g.Handle(c, gateway.Route{
			Method: "POST",
			Path:   "/api/heartbeat/{agent}/pulse",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				agentID := r.Params["agent"]
				if _, ok := s.agents.Get(agentID); !ok || !sees(r, agentID, false) {
					return nil, gateway.NotFound()
				}
				if !sees(r, agentID, true) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "you cannot pulse this agent"}
				}
				res, err := s.Pulse(context.WithoutCancel(ctx), agentID)
				if err != nil {
					if errors.Is(err, ErrAgentNotFound) {
						return nil, gateway.NotFound()
					}
					return nil, gateway.Conflict("%v", err)
				}
				return map[string]any{
					"ok":      true,
					"outcome": res.Outcome,
					"signals": nonNil(res.Signals),
				}, nil
			},
		})

		// GET /api/nudges (mobile allowed)
		g.Handle(c, gateway.Route{
			Method:  "GET",
			Path:    "/api/nudges",
			Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				nudges := []Nudge{}
				unread := 0
				for _, n := range s.Nudges() {
					if visible(r, n) {
						nudges = append(nudges, n)
						if n.Status == NudgeUnread {
							unread++
						}
					}
				}
				return map[string]any{
					"nudges": nudges,
					"unread": unread,
				}, nil
			},
		})

		// POST /api/nudges/{id}/ack (mobile allowed)
		g.Handle(c, gateway.Route{
			Method:  "POST",
			Path:    "/api/nudges/{id}/ack",
			Devices: mobile,
			Validate: func(r *gateway.Request) error {
				var b struct {
					Action        string `json:"action"`
					SnoozeMinutes int    `json:"snoozeMinutes"`
				}
				if err := r.Decode(&b); err != nil {
					return err
				}
				switch b.Action {
				case "seen", "dismiss", "dismissed", "snooze", "snoozed", "acted":
				default:
					return gateway.BadRequest("action must be seen, dismiss, snooze, or acted")
				}
				if b.SnoozeMinutes < 0 || b.SnoozeMinutes > MaxSnoozeMinutes {
					return gateway.BadRequest("snoozeMinutes must be between 0 and %d", MaxSnoozeMinutes)
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id := r.Params["id"]
				existing, ok := s.GetNudge(id)
				if !ok || !visible(r, existing) {
					return nil, gateway.NotFound()
				}
				if !sees(r, existing.Agent, true) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "you cannot acknowledge this nudge"}
				}
				var b struct {
					Action        string `json:"action"`
					SnoozeMinutes int    `json:"snoozeMinutes"`
				}
				_ = r.Decode(&b)
				updated, err := s.AckNudge(id, b.Action, b.SnoozeMinutes)
				if err != nil {
					switch {
					case errors.Is(err, ErrNudgeNotFound):
						return nil, gateway.NotFound()
					case errors.Is(err, ErrInvalidAction):
						return nil, gateway.BadRequest("%v", err)
					default:
						return nil, err
					}
				}
				return map[string]any{
					"ok":    true,
					"nudge": updated,
				}, nil
			},
		})

		return nil
	},
})
