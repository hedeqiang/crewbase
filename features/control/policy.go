package control

import (
	"context"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Management tools multiplex reads and mutations. Classify before the loop
// decides which calls may run concurrently, and again for live authorization.
func classify(call tools.Call) (string, string) {
	var a struct{ Action, Domain, ID, Method, Path, To string }
	if call.Decode(&a) != nil {
		return tools.CategoryWrite, call.Name
	}
	action := strings.ToLower(strings.TrimSpace(a.Action))
	summary := strings.Join(strings.Fields(call.Name+" "+a.Domain+" "+action+" "+a.ID), " ")
	switch call.Name {
	case "crew_api_routes":
		return tools.CategoryRead, summary
	case "crew_api":
		method := strings.ToUpper(strings.TrimSpace(a.Method))
		path, _, _ := strings.Cut(a.Path, "?")
		summary = method + " " + path
		switch method {
		case "GET":
			return tools.CategoryRead, summary
		case "DELETE":
			return tools.CategoryDelete, summary
		default:
			return tools.CategoryWrite, summary
		}
	}
	switch action {
	case "list", "get", "read", "read_doc", "presets", "models", "get_routing":
		return tools.CategoryRead, summary
	case "delete", "remove":
		return tools.CategoryDelete, summary
	case "post", "send_message":
		return tools.CategoryPublish, summary
	case "run", "run_now", "start", "probe", "test", "detect", "discover_sls":
		return tools.CategoryExec, summary
	}
	return tools.CategoryWrite, summary
}

func (s *Service) installPolicy(c *kernel.Context, names map[string]bool) {
	tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		out, err := next(ctx, d)
		if err != nil || out == nil || out.Call == nil || !names[out.Call.Name] || out.Verdict == tools.Deny {
			return out, err
		}
		// A sandbox confines files, not daemon state. Require a one-shot
		// decision for changes that reach beyond the workspace.
		if cat, _ := classify(*out.Call); cat != tools.CategoryRead && out.Call.Mode != agent.ModeHost {
			out.RequireApproval("Confirm this Crewbase management action")
			out.Rememberable = false
		}
		return out, nil
	})
	tools.Guard.Listen(c, func(_ context.Context, d *tools.Decision) (string, bool) {
		if d == nil || d.Call == nil || !names[d.Call.Name] {
			return "", false
		}
		if err := s.authorize(*d.Call); err != nil {
			return err.Error(), true
		}
		return "", false
	})
}
