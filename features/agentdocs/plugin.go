package agentdocs

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/mcp"
	"github.com/hedeqiang/crewbase/kernel"
)

// Config of the plugin.
type Config struct {
	Dir string `json:"dir"`
}

// Plugin is @crewbase/agentdocs.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/agentdocs",
	Inject:      []string{agent.ServiceKey, mcp.ServiceKey, credentials.ServiceKey},
	Description: "Open Agent Artifacts: shared library of docs, databases, dashboards, slides and web artifacts where each agent gets its own identity and comments wake it.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		s := &Service{c: c, dir: cfg.Dir, agents: kernel.Use[*agent.Registry](c, agent.ServiceKey), client: &http.Client{Timeout: 70 * time.Second}}
		s.load()
		// Disposers run in LIFO order: register stopLocal first so
		// disposeListeners runs before it, closing long-poll HTTP requests
		// immediately and letting open-agent-docs exit cleanly on SIGTERM.
		c.Defer(s.stopLocal)
		c.Defer(s.disposeListeners)
		// new agents get their identity; deleted ones lose it (coalesced, bound to c.Context)
		resyncCh := make(chan struct{}, 1)
		resync := func() {
			select {
			case resyncCh <- struct{}{}:
			default:
			}
		}
		c.Go(func(ctx context.Context) {
			for {
				select {
				case <-ctx.Done():
					return
				case <-resyncCh:
					tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
					s.Sync(tctx)
					cancel()
				}
			}
		})
		agent.Created.Listen(c, func(_ context.Context, _ *agent.Agent) (struct{}, error) {
			resync()
			return struct{}{}, nil
		})
		agent.Deleted.Listen(c, func(string) { resync() })
		c.Go(func(ctx context.Context) {
			// after start: the agents are loaded
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			s.resumeLocal(ctx)
			s.Sync(ctx)
		})
		return c.Provide(ServiceKey, s)
	},
})

type accessChecker interface {
	Agent(deviceID string, a *agent.Agent) bool
}

type adminChecker interface {
	Admin(deviceID string) bool
}

func isDocsAdmin(c *kernel.Context, r *gateway.Request) bool {
	if r.Device == "viewer" {
		return false
	}
	if r.LocalOwner() {
		return true
	}
	if adm, ok := kernel.Lookup[adminChecker](c, "access"); ok {
		return adm.Admin(r.DeviceID)
	}
	return r.Device == "desktop" && r.DeviceID == ""
}

func (s *Service) statusFor(c *kernel.Context, r *gateway.Request) Status {
	st := s.Status()
	admin := isDocsAdmin(c, r)
	if acc, ok := kernel.Lookup[accessChecker](c, "access"); ok {
		allow := func(agentID string) bool {
			if s.agents != nil {
				if a, ok := s.agents.Get(agentID); ok {
					return acc.Agent(r.DeviceID, a)
				}
			}
			return admin
		}
		ids := make([]Identity, 0, len(st.Identities))
		for _, id := range st.Identities {
			if allow(id.Agent) {
				ids = append(ids, id)
			}
		}
		st.Identities = ids
		if len(st.Settings.Agents) > 0 {
			ags := make([]string, 0, len(st.Settings.Agents))
			for _, aid := range st.Settings.Agents {
				if allow(aid) {
					ags = append(ags, aid)
				}
			}
			st.Settings.Agents = ags
		}
	} else if !admin {
		st.Identities = []Identity{}
		st.Settings.Agents = nil
	}
	if !admin {
		st.Error = ""
		st.NeedsAdmin = false
		st.Woken = 0
		st.Local.Email = ""
		st.Local.URL = ""
		st.Local.Update = nil
		st.Local.Error = ""
	}
	return st
}

// APIPlugin is the settings page's API:
//
//	GET    /api/agentdocs            status
//	POST   /api/agentdocs            {url, token, workspace?, agents?, wake?} connect
//	PATCH  /api/agentdocs            {agents?, wake?}
//	POST   /api/agentdocs/sync       set agents up again
//	POST   /api/agentdocs/local      {email, password} 一键启动: install, run and connect a local server
//	POST   /api/agentdocs/local/update   move it to the latest release
//	POST   /api/agentdocs/embed      {url, signedIn}; signs this browser in when Crewbase holds the session
//	DELETE /api/agentdocs            disconnect (identities revoked; a local server stops, its data stays)
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/agentdocs-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "Settings API of the Open Agent Artifacts connection.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agentdocs", Devices: []string{"mobile"},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) { return s.statusFor(c, r), nil }})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b ConnectRequest
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Connect(ctx, b))
			}})
		g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/agentdocs",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Agents *[]string `json:"agents"`
					Wake   *bool     `json:"wake"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.UpdateSettings(ctx, b.Agents, b.Wake))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs/local",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b StartLocalRequest
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
				defer cancel()
				return gateway.ClientResult(s.StartLocal(ctx, b))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs/repair",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Password string `json:"password"`
					Token    string `json:"token"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Repair(ctx, b.Password, b.Token))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs/local/update",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
				defer cancel()
				return gateway.ClientResult(s.UpdateLocal(ctx))
			}})
		// local owner only: the session cookie goes to the host owner's browser
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs/embed",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				if !r.LocalOwner() {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "embedded docs sign-in is only available to the local owner"}
				}
				e, ck := s.EmbedFor(ctx, r.HTTP)
				rp := &gateway.Reply{Data: e}
				if ck != nil {
					rp.Cookies = []*http.Cookie{ck}
				}
				return rp, nil
			}})
		// a card for a link to a docs page (a conversation)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agentdocs/page", Devices: []string{"mobile"},
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				if !isDocsAdmin(c, r) {
					return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: "not allowed from this device"}
				}
				q := r.HTTP.URL.Query()
				n, _ := strconv.Atoi(q.Get("blocks"))
				if n == 0 {
					n = 12
				}
				p, err := s.Page(ctx, q.Get("url"), n)
				if err != nil {
					var ae *APIError
					if errors.As(err, &ae) && ae.Status == 404 {
						return nil, gateway.NotFound()
					}
					return nil, gateway.BadRequest("%v", err)
				}
				return p, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agentdocs/sync",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				s.Sync(ctx)
				return s.Status(), nil
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/agentdocs",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
				if err := s.Disconnect(ctx); err != nil {
					return nil, err
				}
				return s.Status(), nil
			}})
		return nil
	},
})
