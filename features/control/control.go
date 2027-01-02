// Package control exposes Crewbase's full control plane (agents, model
// providers, routing, channels, data sources, proxy, MCP servers, skills,
// teams, routines, workflows, rules, recovery snapshots and in-process /api/*
// dispatch) as tools exclusively for the host owner's primary assistant in
// authenticated owner turns.
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	ServiceKey = "control"
	GroupName  = "crewbase"

	maxSnapshots = 50
)

type primaryAuth interface {
	Assistant() *agent.Agent
	OwnerControlMode(agentID, sessionID string) string
}

// Snapshot stores a recoverable backup of a deleted Crewbase object.
// Plaintext secrets are never written here; only vault:/env: references are kept.
type Snapshot struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	TargetID   string          `json:"targetId"`
	Name       string          `json:"name"`
	DeletedAt  time.Time       `json:"deletedAt"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	Credential bool            `json:"credential,omitempty"`
}

// Service manages Crewbase control-plane tools and deletion snapshots.
type Service struct {
	c        *kernel.Context
	agents   *agent.Registry
	toolsReg *tools.Registry
	snapPath string
	snapMu   sync.Mutex
}

func (s *Service) primary() (primaryAuth, bool) {
	return kernel.Lookup[primaryAuth](s.c, "primary")
}

func (s *Service) canOffer(agentID string) bool {
	p, ok := s.primary()
	if !ok || p.Assistant() == nil {
		return false
	}
	return p.Assistant().ID() == agentID
}

func (s *Service) authorize(call tools.Call) error {
	if call.Session == nil {
		return errors.New("owner session required")
	}
	p, ok := s.primary()
	if !ok || p.Assistant() == nil || call.Agent != p.Assistant().ID() {
		return errors.New("only the host owner's primary assistant may manage Crewbase")
	}
	mode := p.OwnerControlMode(call.Agent, call.Session.ID())
	if mode == "" || call.Remote != "" {
		return errors.New("this conversation does not have host-owner administrative authority")
	}
	if call.Mode == "" || agent.Stricter(mode, call.Mode) != call.Mode {
		return errors.New("owner permissions changed; retry under the current mode")
	}
	cat, _ := classify(call)
	switch call.Mode {
	case agent.ModeHost:
		return nil
	case agent.ModeReadOnly:
		if cat != tools.CategoryRead {
			return errors.New("read-only mode does not allow Crewbase changes")
		}
	case agent.ModeSandbox, agent.ModeAsk:
	default:
		return errors.New("unknown management mode")
	}
	// The raw gateway impersonates a local desktop and can resolve credentials.
	// Confined turns must use the typed tools and their individual approvals.
	if call.Name == "crew_api" {
		return errors.New("the owner API bridge requires host mode")
	}
	var args struct{ Mode, Domain, Action string }
	if err := call.Decode(&args); err != nil {
		return err
	}
	if call.Name == "crew_settings" && strings.EqualFold(strings.TrimSpace(args.Domain), "snapshots") && strings.EqualFold(strings.TrimSpace(args.Action), "restore") {
		return errors.New("restoring a snapshot requires host mode")
	}
	if call.Name == "crew_agents" && args.Mode == agent.ModeHost {
		return errors.New("granting host mode requires a full-access owner turn")
	}
	return nil
}

func (s *Service) recordAudit(typ string, data map[string]any) {
	if aud, ok := kernel.Lookup[*audit.Service](s.c, audit.ServiceKey); ok {
		_, _ = aud.Record(audit.Entry{Type: typ, Actor: "agent:primary", Data: data})
	}
}

func (s *Service) publishSSE(event string, data any) {
	if gw, ok := kernel.Lookup[*gateway.Gateway](s.c, gateway.ServiceKey); ok {
		gw.Hub().Publish(event, data)
	}
}

func jsonResult(v any) tools.Result {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return tools.Errorf("marshal result: %v", err)
	}
	return tools.Text(redact.Redact(string(b)))
}

func normalizeSecretRef(ref, envVar string) (string, error) {
	ref = strings.TrimSpace(ref)
	envVar = strings.TrimSpace(envVar)
	if ref != "" {
		if !strings.HasPrefix(ref, "vault:") && !strings.HasPrefix(ref, "env:") {
			// Accept bare user vault entry names as vault:crewbase/<name>.
			if norm := credentials.NormalizeSecretName(ref); norm != "" && !strings.Contains(ref, ":") {
				return "vault:crewbase/" + norm, nil
			}
			return "", fmt.Errorf("credential reference %q must start with vault: or env:", ref)
		}
		return ref, nil
	}
	if envVar != "" {
		envVar = strings.TrimPrefix(envVar, "$")
		return "env:" + envVar, nil
	}
	return "", nil
}

// expandBodySecrets resolves "$vault:..." and "$env:..." placeholders in an
// inline JSON body host-side so plaintext secrets never enter model context.
func (s *Service) expandBodySecrets(ctx context.Context, raw json.RawMessage) (json.RawMessage, []string, error) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	cs, _ := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
	var secrets []string
	var walk func(v any) (any, error)
	walk = func(v any) (any, error) {
		switch x := v.(type) {
		case string:
			if strings.HasPrefix(x, "$vault:") || strings.HasPrefix(x, "$env:") {
				if cs == nil {
					return nil, errors.New("credentials service is unavailable")
				}
				ref := strings.TrimPrefix(x, "$")
				val, err := cs.Resolve(ctx, ref)
				if err != nil {
					return nil, fmt.Errorf("resolve %s: %w", ref, err)
				}
				if val != "" {
					secrets = append(secrets, val)
				}
				return val, nil
			}
			return x, nil
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, item := range x {
				nv, err := walk(item)
				if err != nil {
					return nil, err
				}
				out[k] = nv
			}
			return out, nil
		case []any:
			out := make([]any, len(x))
			for i, item := range x {
				nv, err := walk(item)
				if err != nil {
					return nil, err
				}
				out[i] = nv
			}
			return out, nil
		default:
			return v, nil
		}
	}
	expanded, err := walk(root)
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(expanded)
	return out, secrets, err
}

func scrubSecrets(text string, secrets []string) string {
	out := redact.Redact(text)
	for _, sec := range secrets {
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
			if escaped, err := json.Marshal(sec); err == nil && len(escaped) >= 2 {
				if inner := string(escaped[1 : len(escaped)-1]); inner != "" && inner != sec {
					out = strings.ReplaceAll(out, inner, "[REDACTED]")
				}
			}
		}
	}
	return out
}

// Plugin registers Crewbase's full control-plane tools for the primary assistant.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/control",
	Description: "Full Crewbase control-plane tools (agents, providers, channels, datasources, settings, inline /api/* bridge) for the owner's primary assistant.",
	Inject:      []string{agent.ServiceKey, tools.ServiceKey},
	Apply: func(c *kernel.Context) error {
		ag := kernel.Use[*agent.Registry](c, agent.ServiceKey)
		tr := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		var snapPath string
		if ag.Root() != "" {
			snapPath = filepath.Join(ag.Root(), "control-snapshots.json")
		}
		s := &Service{c: c, agents: ag, toolsReg: tr, snapPath: snapPath}

		all := []*tools.Tool{
			s.agentsTool(),
			s.providersTool(),
			s.channelsTool(),
			s.datasourcesTool(),
			s.settingsTool(),
			s.apiTool(),
			s.apiRoutesTool(),
		}
		names := make(map[string]bool, len(all))
		for _, t := range all {
			t.Load = tools.LoadDeferred
			t.Group = GroupName
			t.Classify = classify
			t.SessionKinds = []string{"agent", "im"}
			t.OfferTo = s.canOffer
			names[t.Name] = true
			tr.Register(c, t)
		}

		s.installPolicy(c, names)
		return c.Provide(ServiceKey, s)
	},
})
