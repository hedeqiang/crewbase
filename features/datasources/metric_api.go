package datasources

import (
	"context"
	"encoding/json"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func (s *Service) ask(ctx context.Context, id, agentID, sessionID, question string) (MetricReport, DataSourceConfig, error) {
	cfg, err := s.resolveByIDOrName(agentID, id)
	if err != nil || cfg.ID != id || agentID == "" {
		return MetricReport{}, DataSourceConfig{}, errMetric
	}
	q, days, err := metricQuestion(cfg.Verified, question)
	if err != nil {
		return MetricReport{}, cfg, err
	}
	report, err := s.metricReport(ctx, cfg, q, days, agentID, sessionID, time.Now())
	return report, cfg, err
}

// The desktop always gets the computed figures even when the local model
// is unavailable. Never send raw SQL, free text or source rows to the model.
func (s *Service) AskMetric(ctx context.Context, c *kernel.Context, id, agentID, question string) (MetricReport, error) {
	agents, ok := kernel.Lookup[*agent.Registry](c, agent.ServiceKey)
	if !ok {
		return MetricReport{}, errMetric
	}
	a, ok := agents.Get(agentID)
	if !ok || a.Spec().Ephemeral || a.Spec().Kind == agent.KindChat {
		return MetricReport{}, errMetric
	}
	report, cfg, err := s.ask(ctx, id, agentID, "", question)
	if err != nil {
		return MetricReport{}, err
	}
	suggestMetric(ctx, c, a, &report)
	if !s.currentSource(cfg) {
		return MetricReport{}, errMetric
	}
	return report, nil
}

func suggestMetric(ctx context.Context, c *kernel.Context, a *agent.Agent, report *MetricReport) {
	if registry, ok := kernel.Lookup[*llm.Registry](c, llm.ServiceKey); ok {
		mctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		for _, ref := range a.Spec().Models {
			adapter, found := registry.Get(ref.Provider)
			if !found || adapter.Kind() != "local" || registry.ModelOff(ref) {
				continue
			}
			advice, err := brief.SuggestMetric(mctx, llm.Auxiliary(c, adapter, "metric-brief", a.ID(), ""), ref.Model, report.Summary()+"\n"+report.Explanation())
			if err == nil {
				report.Advice = advice
				report.Model = ref.Model
				break
			}
		}
	}
}

func (s *Service) registerMetricRoute(c *kernel.Context, gw *gateway.Gateway) {
	gw.Handle(c, gateway.Route{Method: "GET", Path: "/api/datasources/{id}/metric-alerts", Handle: func(_ context.Context, r *gateway.Request) (any, error) {
		v, _, ok := s.Get(r.Params["id"])
		if !ok {
			return nil, gateway.NotFound()
		}
		states := map[string]MetricAlertState{}
		for _, q := range v.Verified {
			if q.Alert == nil || q.Metric == nil {
				continue
			}
			state, err := s.alertState(v.DataSourceConfig, q)
			if err != nil {
				state.Status = "error"
			}
			if !s.CanAgentAccess(q.Alert.Agent, v.DataSourceConfig) {
				state = MetricAlertState{Status: "paused"}
			}
			states[q.ID] = state
		}
		return states, nil
	}})
	gw.Handle(c, gateway.Route{Method: "POST", Path: "/api/datasources/{id}/ask", Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
		var req struct {
			Agent    string `json:"agent"`
			Question string `json:"question"`
		}
		if r.Decode(&req) != nil {
			return nil, gateway.BadRequest("%s", errMetric)
		}
		v, err := s.AskMetric(ctx, c, r.Params["id"], req.Agent, req.Question)
		if err != nil {
			return nil, gateway.BadRequest("%s", err)
		}
		return v, nil
	}})
}

func (s *Service) metricTool(ctx context.Context, call tools.Call) (tools.Result, error) {
	var req struct{ Datasource, Question string }
	if call.Decode(&req) != nil {
		return tools.Errorf("%v", errMetric), nil
	}
	var sid string
	if call.Session != nil {
		sid = call.Session.ID()
	}
	report, _, err := s.ask(ctx, req.Datasource, call.Agent, sid, req.Question)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	data, _ := json.Marshal(report)
	return tools.Text(string(data)), nil
}

func metricNames(cfg DataSourceConfig) []string {
	var names []string
	for _, q := range cfg.Verified {
		if q.Metric != nil {
			names = append(names, q.Metric.Name)
		}
	}
	return names
}
