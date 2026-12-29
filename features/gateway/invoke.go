package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// RouteInfo describes one whitelisted internal API route exposed on the gateway.
type RouteInfo struct {
	Method  string   `json:"method"`
	Path    string   `json:"path"`
	Devices []string `json:"devices,omitempty"`
}

// Routes returns the currently registered internal management routes, sorted
// by path then method. Public ingest webhooks and raw-body binary upload routes
// are omitted from the administrative catalog.
func (g *Gateway) Routes() []RouteInfo {
	g.mu.RLock()
	out := make([]RouteInfo, 0, len(g.routes))
	for _, rt := range g.routes {
		if rt == nil || rt.Public || rt.RawBody {
			continue
		}
		out = append(out, RouteInfo{
			Method:  rt.Method,
			Path:    rt.Path,
			Devices: slices.Clone(rt.Devices),
		})
	}
	g.mu.RUnlock()
	slices.SortFunc(out, func(a, b RouteInfo) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Method, b.Method)
	})
	return out
}

// InvokeOwner dispatches an internal API request in-process as the local
// desktop host owner, running the exact route lookup, guard, Validate and
// Handle pipeline without exposing bearer tokens or opening a loopback socket.
func (g *Gateway) InvokeOwner(ctx context.Context, method, rawPath string, body json.RawMessage) (any, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, BadRequest("unsupported method %q", method)
	}
	rawPath = strings.TrimSpace(rawPath)
	if !strings.HasPrefix(rawPath, "/api/") {
		return nil, BadRequest("path must start with /api/")
	}
	u, err := url.Parse(rawPath)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/api/") {
		return nil, BadRequest("invalid API path %q", rawPath)
	}
	if u.Path == "/api/events" {
		return nil, BadRequest("/api/events is a streaming endpoint and cannot be invoked synchronously")
	}

	route, params, methodSeen := g.index().lookup(method, u.EscapedPath())
	if route == nil {
		if methodSeen {
			return nil, &Error{Status: 405, Code: "method_not_allowed", Message: "method not allowed"}
		}
		return nil, NotFound()
	}
	if route.Public {
		return nil, BadRequest("public webhook ingest endpoints cannot be called as admin routes")
	}
	if route.RawBody {
		return nil, BadRequest("raw binary upload endpoints are not supported via JSON dispatch")
	}

	trimmedBody := bytes.TrimSpace(body)
	if string(trimmedBody) == "null" {
		trimmedBody = nil
	}
	limit := route.MaxBody
	if limit <= 0 {
		limit = DefaultMaxBody
	}
	if int64(len(trimmedBody)) > limit {
		return nil, &Error{Status: 413, Code: "too_large", Message: fmt.Sprintf("request body is larger than %s", formatLimit(limit))}
	}
	if len(trimmedBody) > 0 && !json.Valid(trimmedBody) {
		return nil, BadRequest("body must be valid JSON")
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1"+u.RequestURI(), bytes.NewReader(trimmedBody))
	if err != nil {
		return nil, BadRequest("build request: %v", err)
	}
	httpReq.RemoteAddr = "127.0.0.1:0"
	httpReq.Host = "127.0.0.1"
	if len(trimmedBody) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	req := &Request{
		HTTP:     httpReq,
		Params:   params,
		Body:     trimmedBody,
		Device:   "desktop",
		DeviceID: "",
	}

	g.mu.RLock()
	guard := g.guard
	g.mu.RUnlock()
	if guard != nil {
		if err := guard(req, route.Path); err != nil {
			return nil, err
		}
	}
	if route.Validate != nil {
		if err := route.Validate(req); err != nil {
			return nil, err
		}
	}
	out, err := route.Handle(ctx, req)
	if err != nil {
		return nil, err
	}
	switch v := out.(type) {
	case nil:
		return map[string]bool{"ok": true}, nil
	case Reply:
		return v.Data, nil
	case *Reply:
		if v == nil {
			return map[string]bool{"ok": true}, nil
		}
		return v.Data, nil
	case *Blob:
		if v == nil {
			return map[string]bool{"ok": true}, nil
		}
		return map[string]any{"blob": true, "name": v.Name, "mime": v.Mime, "bytes": len(v.Data)}, nil
	case Redirect:
		return map[string]any{"redirect": v.Path}, nil
	case *Redirect:
		if v == nil {
			return map[string]bool{"ok": true}, nil
		}
		return map[string]any{"redirect": v.Path}, nil
	default:
		return out, nil
	}
}
