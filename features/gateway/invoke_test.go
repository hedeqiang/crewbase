package gateway_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestInvokeOwnerAndRoutes(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0"}}); err != nil {
		t.Fatal(err)
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	gw.Handle(h.Root(), gateway.Route{
		Method: "POST",
		Path:   "/api/widgets/{id}",
		Validate: func(r *gateway.Request) error {
			var b struct{ Name string }
			if err := r.Decode(&b); err != nil {
				return err
			}
			if b.Name == "" {
				return gateway.BadRequest("name required")
			}
			return nil
		},
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var b struct{ Name string }
			_ = r.Decode(&b)
			return map[string]any{
				"id":    r.Params["id"],
				"name":  b.Name,
				"q":     r.HTTP.URL.Query().Get("filter"),
				"owner": r.LocalOwner(),
			}, nil
		},
	})
	gw.Handle(h.Root(), gateway.Route{
		Method: "POST", Path: "/api/webhooks/ingest/{id}", Public: true,
		Handle: func(context.Context, *gateway.Request) (any, error) { return nil, nil },
	})

	routes := gw.Routes()
	found, publicListed := false, false
	for _, rt := range routes {
		if rt.Path == "/api/widgets/{id}" && rt.Method == "POST" {
			found = true
		}
		if rt.Path == "/api/webhooks/ingest/{id}" {
			publicListed = true
		}
	}
	if !found || publicListed {
		t.Fatalf("unexpected route catalog: %+v", routes)
	}

	out, err := gw.InvokeOwner(context.Background(), "POST", "/api/widgets/w1?filter=active", json.RawMessage(`{"name":"clash"}`))
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["id"] != "w1" || m["name"] != "clash" || m["q"] != "active" || m["owner"] != true {
		t.Fatalf("unexpected response: %+v", m)
	}

	if _, err := gw.InvokeOwner(context.Background(), "POST", "/api/widgets/w1", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected validation failure")
	}
	if _, err := gw.InvokeOwner(context.Background(), "GET", "/api/events", nil); err == nil {
		t.Fatal("expected /api/events rejection")
	}
	if _, err := gw.InvokeOwner(context.Background(), "POST", "/api/webhooks/ingest/1", nil); err == nil {
		t.Fatal("expected public webhook rejection")
	}
}
