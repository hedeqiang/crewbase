package console

import (
	"context"
	"fmt"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
)

// getRouter is the model router, or a conflict when it is off or another kind.
func (h *handlers) getRouter() (*router.Router, error) {
	rt, ok := kernel.Lookup[agentloop.Router](h.c, agentloop.RouterKey)
	if !ok {
		return nil, gateway.Conflict("router is not enabled")
	}
	r, ok := rt.(*router.Router)
	if !ok {
		return nil, gateway.Conflict("router does not support this")
	}
	return r, nil
}

// resetModel clears a model's back-off.
func (h *handlers) resetModel(_ context.Context, r *gateway.Request) (any, error) {
	rt, err := h.getRouter()
	if err != nil {
		return nil, err
	}
	var b struct {
		Model string `json:"model"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	if ref, err := llm.ParseRef(b.Model); err == nil {
		b.Model = ref.String()
	}
	rt.Reset(b.Model)
	return nil, nil
}

// getRoutes lists task routes and the model each task goes to now.
func (h *handlers) getRoutes(context.Context, *gateway.Request) (any, error) {
	rt, err := h.getRouter()
	if err != nil {
		return nil, err
	}
	routes := rt.Routes()
	if routes == nil {
		routes = []router.Route{}
	}
	// the model each task goes to now (the first usable rule):
	// background jobs (titles, briefs, summaries) say what they use
	inUse := map[string]string{}
	for _, k := range router.Tasks {
		if ref, ok := rt.RouteFor(k); ok {
			inUse[k] = ref.String()
		}
	}
	return map[string]any{"routes": routes, "tasks": router.Tasks, "inUse": inUse}, nil
}

// validatePutRoutes checks every route's model ref.
func (h *handlers) validatePutRoutes(r *gateway.Request) error {
	var b struct {
		Routes []router.Route `json:"routes"`
	}
	if err := r.Decode(&b); err != nil {
		return err
	}
	for _, rt := range b.Routes {
		if _, err := llm.ParseRef(rt.Model); err != nil {
			return gateway.BadRequest("%v", err)
		}
	}
	return nil
}

// putRoutes saves the task routes.
func (h *handlers) putRoutes(_ context.Context, r *gateway.Request) (any, error) {
	rt, err := h.getRouter()
	if err != nil {
		return nil, err
	}
	var b struct {
		Routes []router.Route `json:"routes"`
	}
	_ = r.Decode(&b)
	for _, x := range b.Routes {
		if _, err := llm.ParseRef(x.Model); err != nil || x.Task == "" {
			return nil, gateway.BadRequest("bad route %q → %q", x.Task, x.Model)
		}
	}
	if err := rt.SaveRoutes(b.Routes); err != nil {
		return nil, fmt.Errorf("save routes: %w", err)
	}
	return map[string]any{"routes": rt.Routes()}, nil
}
