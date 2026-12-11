package console

import (
	"context"
	"os"
	"runtime"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// getUpdates is the last update check's result.
func (h *handlers) getUpdates(context.Context, *gateway.Request) (any, error) {
	return h.up.get(), nil
}

// checkUpdates checks for a newer release now.
func (h *handlers) checkUpdates(ctx context.Context, _ *gateway.Request) (any, error) {
	return h.up.check(ctx), nil
}

// systemInfo is for the profile menu and about box.
func (h *handlers) systemInfo(context.Context, *gateway.Request) (any, error) {
	name, _ := os.Hostname()
	return map[string]any{
		"version": kernel.Version, "startedAt": kernel.StartedAt, "hostname": name,
		"os": runtime.GOOS, "arch": runtime.GOARCH, "dataDir": h.agents.Root(),
	}, nil
}

// listHosts lists hosts (remote hosts arrive with Phase 3).
func (h *handlers) listHosts(context.Context, *gateway.Request) (any, error) {
	name, _ := os.Hostname()
	return map[string]any{"hosts": []map[string]any{{
		"id": "local", "name": name, "online": true, "os": runtime.GOOS, "arch": runtime.GOARCH,
		"latencyMs": 0, "allowHost": true, "local": true,
	}}}, nil
}
