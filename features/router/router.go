// Package router is router-default: each agent has an ordered model list;
// when a model is rate-limited, out of quota or failing, the next available
// model takes over (M-4). Exhausted models are skipped until their reset
// time; per open question #2 the preferred model is only re-selected at the
// start of a new turn (never mid-task).
package router

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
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

// ModelState is the router's view of one model.
type ModelState struct {
	retryAfter bool
	Model      string    `json:"model"`
	Until      time.Time `json:"until"`
	Reason     string    `json:"reason"`
	// Strikes counts back-to-back failures of a kind without its own reset
	// time (timeouts, 5xx): each one backs the model off longer.
	Strikes int `json:"strikes,omitempty"`
}

// strikeSteps: how long a model that keeps failing for no stated reason is
// skipped, by how many times in a row it failed; a quiet half hour forgives.
var strikeSteps = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

const strikeForget = 30 * time.Minute

// Router implements agentloop.Router.
type Router struct {
	adaptive bool
	stats    map[string]performance
	verified map[qualityKey]quality
	c        *kernel.Context
	llms     *llm.Registry
	now      func() time.Time

	mu        sync.Mutex
	saveMu    sync.Mutex
	exhausted map[string]ModelState
	switches  int
	routes    []Route
	// routesPath keeps the routes set in 设置 › 模型 › 路由与切换 across
	// restarts ("" = not kept: tests, a router without a state dir)
	routesPath string
}

func (r *Router) usable(ref llm.ModelRef) bool {
	if _, ok := r.llms.Get(ref.Provider); !ok || r.llms.ModelOff(ref) {
		return false // not connected, or switched off in Settings › Models
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.exhausted[ref.String()]
	return !ok || r.now().After(st.Until)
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

func backoff(err error, now time.Time) (time.Time, string) {
	var le *llm.Error
	kind := llm.KindOf(err)
	_ = errors.As(err, &le)
	switch kind {
	case llm.ErrQuotaExhausted:
		if le != nil && !le.ResetsAt.IsZero() {
			return le.ResetsAt, string(kind)
		}
		return now.Add(time.Hour), string(kind)
	case llm.ErrRateLimited:
		if le != nil && le.RetryAfter > 0 {
			return now.Add(le.RetryAfter), string(kind)
		}
		return now.Add(time.Minute), string(kind)
	case llm.ErrModelUnavailable:
		// an account / plan limit: it will not lift on its own soon
		return now.Add(12 * time.Hour), string(kind)
	case llm.ErrAuth, llm.ErrModelNotFound:
		return now.Add(10 * time.Minute), string(kind)
	default:
		return now.Add(strikeSteps[0]), string(kind)
	}
}

// strikesFor: the back-off for an unexplained failure, longer when the model
// failed again soon after its last back-off ended.
func strikesFor(prev ModelState, had bool, until time.Time, now time.Time) (time.Time, int) {
	n := 1
	if had && prev.Strikes > 0 && now.Sub(prev.Until) < strikeForget {
		n = prev.Strikes + 1
	}
	step := strikeSteps[min(n, len(strikeSteps))-1]
	if t := now.Add(step); t.After(until) {
		until = t
	}
	return until, n
}

// Failover marks ref exhausted and picks the next model.
func (r *Router) Failover(ctx context.Context, a *agent.Agent, ref llm.ModelRef, cause error) (llm.ModelRef, bool) {
	now := r.now()
	until, reason := backoff(cause, now)
	r.mu.Lock()
	st := ModelState{Model: ref.String(), Until: until, Reason: reason}
	var le *llm.Error
	if errors.As(cause, &le) && le.RetryAfter > 0 {
		st.retryAfter = true
		st.Until = now.Add(le.RetryAfter)
	} else if !knownReset(cause) {
		prev, had := r.exhausted[ref.String()]
		st.Until, st.Strikes = strikesFor(prev, had, until, now)
	}
	// A second in-flight failure cannot shorten an explicit cooldown.
	if prev, ok := r.exhausted[ref.String()]; ok && prev.retryAfter && prev.Until.After(st.Until) {
		st = prev
	}
	r.exhausted[ref.String()] = st
	r.mu.Unlock()
	next, ok := QuotaExhausted.Run(kernel.For(r.c, a.ID()), ctx, Exhausted{Agent: a, Failed: ref, Cause: cause})
	if ok {
		r.mu.Lock()
		r.switches++
		r.mu.Unlock()
	}
	return next, ok
}

// knownReset: failures whose back-off comes from what the provider said
// (quota reset, Retry-After) or from the kind itself, not from strikes.
func knownReset(err error) bool {
	switch llm.KindOf(err) {
	case llm.ErrQuotaExhausted, llm.ErrRateLimited, llm.ErrModelUnavailable, llm.ErrAuth, llm.ErrModelNotFound:
		return true
	}
	return false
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

// States lists currently exhausted models.
func (r *Router) States() []ModelState {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ModelState
	for _, s := range r.exhausted {
		if r.now().Before(s.Until) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

// Switches counts automatic switches since start.
func (r *Router) Switches() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.switches
}

// Reset clears a model's exhausted state (e.g. "re-check" in settings).
func (r *Router) Reset(model string) {
	r.mu.Lock()
	delete(r.exhausted, model)
	r.mu.Unlock()
}

// Succeeded clears any strike history for ref after a successful model call.
func (r *Router) Succeeded(ref llm.ModelRef) {
	k := ref.String()
	r.mu.Lock()
	if st, ok := r.exhausted[k]; ok && st.Strikes > 0 {
		delete(r.exhausted, k)
	}
	r.mu.Unlock()
}

// New creates a router (exported for tests).
func New(c *kernel.Context, llms *llm.Registry, now func() time.Time) *Router {
	if now == nil {
		now = time.Now
	}
	return &Router{c: c, llms: llms, now: now, exhausted: map[string]ModelState{}}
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
		agentloop.TurnEnded.Listen(c, func(e agentloop.TurnEndEvent) {
			if e.Status != "completed" || e.Session == "" {
				return
			}
			st, ok := kernel.Lookup[*session.Store](c, session.ServiceKey)
			if !ok {
				return
			}
			ss, err := st.Get(e.Session)
			if err != nil {
				return
			}
			evs := ss.View() // read-only
			for i := len(evs) - 1; i >= 0; i-- {
				ev := evs[i]
				if ev.Type == session.TypeUserMessage {
					break
				}
				if ev.Type == session.TypeAssistantMessage && ev.Agent == e.Agent {
					var m session.AssistantMessage
					if ev.Decode(&m) == nil && m.Model.Provider != "" && m.Model.Model != "" {
						r.Succeeded(m.Model)
					}
				}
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
