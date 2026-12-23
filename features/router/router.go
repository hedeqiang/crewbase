// Package router is router-default: each agent has an ordered model list;
// when a model is rate-limited, out of quota or failing, the next available
// model takes over (M-4). A failed attempt never disables the model for
// other agents or later tasks.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// Exhausted describes the failure that triggered failover.
type Exhausted struct {
	Agent  *agent.Agent
	Failed llm.ModelRef
	Cause  error
}

// QuotaExhausted lets plugins pick the replacement model (Bail). The default
// listener walks the agent's model order.
var QuotaExhausted = kernel.NewBail[Exhausted, llm.ModelRef]("router/quota-exhausted")

// Router implements agentloop.Router.
type Router struct {
	adaptive bool
	stats    map[string]performance
	verified map[qualityKey]quality
	c        *kernel.Context
	llms     *llm.Registry
	now      func() time.Time

	mu       sync.Mutex
	saveMu   sync.Mutex
	switches int
	routes   []Route
	// routesPath keeps the routes set in 设置 › 模型 › 路由与切换 across
	// restarts ("" = not kept: tests, a router without a state dir)
	routesPath string
}

func (r *Router) usable(ref llm.ModelRef) bool {
	_, ok := r.llms.Get(ref.Provider)
	return ok && !r.llms.ModelOff(ref)
}

// Select returns the first usable model in the agent's order (falling back
// to the first model not switched off, then the first, so the failure is
// reported rather than hidden).
func (r *Router) Select(a *agent.Agent) (llm.ModelRef, bool) {
	ms := a.Spec().Models
	if len(ms) == 0 {
		return llm.ModelRef{}, false
	}
	for _, m := range ms {
		if r.usable(m) && chatID(m) {
			return m, true
		}
	}
	for _, m := range ms {
		if !r.llms.ModelOff(m) {
			return m, true
		}
	}
	return ms[0], true
}

// chatID: an agent's order is for conversation, so a model whose id says
// it only draws or films (left there by hand) is skipped.
func chatID(m llm.ModelRef) bool { return llm.ClassifyModel(m.Model) == llm.KindChat }

// Failover picks a replacement for this request. The agent loop tracks
// which models have already been tried.
func (r *Router) Failover(ctx context.Context, a *agent.Agent, ref llm.ModelRef, cause error) (llm.ModelRef, bool) {
	return QuotaExhausted.Run(kernel.For(r.c, a.ID()), ctx, Exhausted{Agent: a, Failed: ref, Cause: cause})
}

func (r *Router) nextInOrder(a *agent.Agent, failed llm.ModelRef) (llm.ModelRef, bool) {
	ms := a.Spec().Models
	start := 0
	for i, m := range ms {
		if m.String() == failed.String() {
			start = i + 1
			break
		}
	}
	// after the failed one first, then wrap to earlier ones
	for i := 0; i < len(ms); i++ {
		m := ms[(start+i)%len(ms)]
		if m.String() != failed.String() && r.usable(m) && chatID(m) {
			return m, true
		}
	}
	return llm.ModelRef{}, false
}

// Switches counts automatic switches since start.
func (r *Router) Switches() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.switches
}

// New creates a router (exported for tests).
func New(c *kernel.Context, llms *llm.Registry, now func() time.Time) *Router {
	if now == nil {
		now = time.Now
	}
	return &Router{c: c, llms: llms, now: now}
}

// Plugin is router-default.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/router-default",
	Inject:      []string{llm.ServiceKey},
	Description: "Per-agent model order with lossless failover.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			// Routes by task type, e.g. [{"task":"summarize","model":"ollama/qwen3"}]:
			// the defaults, until the person sets their own (kept in StateDir).
			Routes   []Route `json:"routes"`
			Adaptive bool    `json:"adaptive"`
			// StateDir holds routes.json, the routes the person set.
			StateDir string `json:"stateDir"`
		}](c)
		if err != nil {
			return err
		}
		for _, rt := range cfg.Routes {
			if _, err := llm.ParseRef(rt.Model); err != nil {
				return err
			}
		}
		r := New(c, kernel.Use[*llm.Registry](c, llm.ServiceKey), nil)
		r.adaptive = cfg.Adaptive
		if r.adaptive {
			r.observe(c)
		}
		r.SetRoutes(cfg.Routes)
		if cfg.StateDir != "" {
			r.routesPath = filepath.Join(cfg.StateDir, routesFile)
			// what the person set wins over the defaults, an empty list too
			if saved, ok, err := loadRoutes(r.routesPath); err != nil {
				c.Log().Warn("router: saved routes unreadable, using the defaults", "path", r.routesPath, "err", err)
			} else if ok {
				r.mu.Lock()
				r.routes = saved
				r.mu.Unlock()
			}
		}
		QuotaExhausted.Listen(c, func(_ context.Context, e Exhausted) (llm.ModelRef, bool) {
			return r.nextInOrder(e.Agent, e.Failed)
		})
		// Count actual switches, excluding suggestions the loop already tried.
		session.OnEvent.Listen(c, func(e session.Appended) {
			if e.Event.Type == session.TypeModelSwitched {
				r.mu.Lock()
				r.switches++
				r.mu.Unlock()
			}
		})
		var _ agentloop.Router = r
		var _ agentloop.InputSelector = r
		return c.Provide(agentloop.RouterKey, agentloop.Router(r))
	},
})

// routesFile is where the routes the person set are kept (in the state dir).
const routesFile = "routes.json"

// loadRoutes reads saved routes; ok is false when none were saved.
func loadRoutes(path string) ([]Route, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var f struct {
		Routes []Route `json:"routes"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, false, err
	}
	out := f.Routes[:0]
	for _, rt := range f.Routes {
		if _, err := llm.ParseRef(rt.Model); err == nil && rt.Task != "" {
			out = append(out, rt)
		}
	}
	return out, true, nil
}

// saveRoutes writes routes atomically (a temp file renamed over).
func saveRoutes(path string, routes []Route) error {
	if routes == nil {
		routes = []Route{}
	}
	b, err := json.MarshalIndent(struct {
		Routes []Route `json:"routes"`
	}{routes}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(path, append(b, '\n'), 0o600)
}
