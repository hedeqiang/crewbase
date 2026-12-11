package api

import (
	"context"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
)

// health reports the daemon is up.
func (h *handlers) health(context.Context, *gateway.Request) (any, error) {
	return map[string]any{"ok": true, "time": time.Now().UTC()}, nil
}

// listPlugins lists loaded plugins (optionally of one state) and services.
func (h *handlers) listPlugins(_ context.Context, r *gateway.Request) (any, error) {
	ps := h.host.Plugins()
	if st := r.HTTP.URL.Query().Get("state"); st != "" {
		var out []kernel.PluginInfo
		for _, p := range ps {
			if strings.EqualFold(string(p.State), st) {
				out = append(out, p)
			}
		}
		ps = out
	}
	return map[string]any{"plugins": ps, "services": h.host.Services()}, nil
}

// listModels lists every provider with its models, quota and router state.
func (h *handlers) listModels(ctx context.Context, _ *gateway.Request) (any, error) {
	out := []ProviderView{}
	for _, ad := range h.llms.List() {
		pv := ProviderView{ID: ad.ID(), Kind: ad.Kind(), Models: []llm.ModelInfo{}}
		if ep, ok := ad.(interface{ BaseURL() string }); ok {
			pv.Endpoint = ep.BaseURL()
		}
		if vr, ok := ad.(interface{ Version() string }); ok {
			pv.Version = vr.Version()
		}
		if _, ok := ad.(llm.Embedder); ok {
			pv.SupportsEmbed = true
		}
		mctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ms, err := h.llms.ModelsOf(mctx, ad)
		cancel()
		if err != nil {
			pv.Error = err.Error()
		} else if ms != nil {
			pv.Models = ms
		}
		if q, ok := ad.(llm.QuotaReporter); ok {
			qq := q.Quota(ctx)
			pv.Quota = &qq
		}
		// a gateway's models draw on different accounts: each
		// model's own allowance (none for a pay-as-you-go one)
		if q, ok := ad.(llm.ModelQuotaReporter); ok {
			pv.ModelQuota = map[string]llm.Quota{}
			for _, m := range pv.Models {
				if mq := q.QuotaFor(ctx, m.ID); mq.Known {
					pv.ModelQuota[m.ID] = mq
				}
			}
		}
		out = append(out, pv)
	}
	resp := map[string]any{"providers": out}
	if rt, ok := kernel.Lookup[*router.Router](h.c, agentloop.RouterKey); ok {
		resp["exhausted"] = rt.States()
		resp["switches"] = rt.Switches()
	}
	return resp, nil
}
