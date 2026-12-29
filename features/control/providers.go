package control

import (
	"context"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/providers"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
)

func (s *Service) providersTool() *tools.Tool {
	return &tools.Tool{
		Name:        "crew_providers",
		Category:    tools.CategoryWrite,
		Description: "Manage model providers, model enablement switches, and task routing: list configured providers, active adapters and built-in presets (OpenAI, Anthropic, Gemini, DeepSeek, OpenRouter, Ollama, LM Studio, Qwen, Volcengine, Kimi, Zhipu, MiniMax, SiliconFlow, vLLM, etc.); test connectivity; add or update providers securely using key_ref (from request_secret) or key_env (an environment variable name) without exposing plaintext keys; toggle models on/off; remove providers (snapshotted); or configure task model routes.",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "presets", "test", "add", "update", "remove", "models", "toggle_model", "get_routing", "set_routing"},
			},
			"id":               tools.Prop("string", "Provider ID (e.g. 'deepseek', 'openrouter', 'ollama', or custom lowercase ID)."),
			"preset":           tools.Prop("string", "Preset ID from action='presets' (e.g. 'anthropic', 'openai', 'gemini', 'deepseek', 'openrouter', 'ollama', 'lmstudio', 'qwen', 'volcengine', 'moonshot', 'zhipu', 'minimax', 'siliconflow', 'vllm')."),
			"name":             tools.Prop("string", "Display name of the provider."),
			"api":              map[string]any{"type": "string", "enum": []string{"openai", "anthropic", "gemini", "ollama"}, "description": "Protocol family (defaults from preset or 'openai')."},
			"base_url":         tools.Prop("string", "Endpoint base URL (defaults from preset; custom endpoints require https:// except localhost/LAN)."),
			"key_ref":          tools.Prop("string", "Vault or env credential reference, e.g. 'vault:crewbase/deepseek_key' returned by request_secret."),
			"key_env":          tools.Prop("string", "Host environment variable holding the API key, e.g. 'DEEPSEEK_API_KEY' (resolved host-side without printing)."),
			"models":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Model IDs to enable on this provider (empty = all models returned by the provider)."},
			"kinds":            map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional map of model ID to kind (chat|image|video|embedding)."},
			"responses":        map[string]any{"type": "string", "enum": []string{"", "auto", "always", "never"}, "description": "OpenAI Responses API mode for custom endpoints."},
			"model":            tools.Prop("string", "Single model ID for toggle_model."),
			"enabled":          tools.Prop("boolean", "Enable/disable flag for toggle_model."),
			"assign_to_agents": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional agent IDs (or ['*']) to prepend a newly added model ('<provider>/<first-model>') onto."},
			"routes": map[string]any{
				"type":        "array",
				"description": "Task routing rules for set_routing ([{task, model}]).",
				"items": tools.Schema(map[string]any{
					"task":  tools.Prop("string", "Task category (e.g. 'title', 'summarize', 'code', 'fast')."),
					"model": tools.Prop("string", "Model reference '<provider>/<model>'."),
				}, "task", "model"),
			},
		}, "action"),
		Execute: s.execProviders,
	}
}

func (s *Service) execProviders(ctx context.Context, call tools.Call) (tools.Result, error) {
	if err := s.authorize(call); err != nil {
		return tools.Errorf("%v", err), nil
	}
	var args struct {
		Action         string             `json:"action"`
		ID             string             `json:"id"`
		Preset         string             `json:"preset"`
		Name           *string            `json:"name"`
		API            string             `json:"api"`
		BaseURL        *string            `json:"base_url"`
		KeyRef         string             `json:"key_ref"`
		KeyEnv         string             `json:"key_env"`
		Models         *[]string          `json:"models"`
		Kinds          *map[string]string `json:"kinds"`
		Responses      *string            `json:"responses"`
		Model          string             `json:"model"`
		Enabled        *bool              `json:"enabled"`
		AssignToAgents []string           `json:"assign_to_agents"`
		Routes         []struct {
			Task  string `json:"task"`
			Model string `json:"model"`
		} `json:"routes"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}

	svc, hasSvc := kernel.Lookup[*providers.Service](s.c, providers.ServiceKey)
	llms, _ := kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey)

	switch args.Action {
	case "presets":
		return jsonResult(map[string]any{"presets": providers.Presets}), nil

	case "list":
		res := map[string]any{}
		if hasSvc {
			res["configuredProviders"] = svc.List()
		}
		if llms != nil {
			var adapters []map[string]any
			for _, ad := range llms.List() {
				if ad.ID() == "mock" {
					continue
				}
				ms, err := llms.ModelsOf(ctx, ad)
				entry := map[string]any{"provider": ad.ID(), "kind": ad.Kind(), "models": ms}
				if err != nil {
					entry["error"] = err.Error()
				}
				adapters = append(adapters, entry)
			}
			res["connectedAdapters"] = adapters
		}
		return jsonResult(res), nil

	case "test":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		ref, err := normalizeSecretRef(args.KeyRef, args.KeyEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		in := providers.Input{
			ID:     args.ID,
			Preset: args.Preset,
			API:    args.API,
			KeyRef: ref,
		}
		if args.Name != nil {
			in.Name = *args.Name
		}
		if args.BaseURL != nil {
			in.BaseURL = *args.BaseURL
		}
		if args.Models != nil {
			in.Models = *args.Models
		}
		if args.Kinds != nil {
			in.Kinds = *args.Kinds
		}
		if args.Responses != nil {
			in.Responses = *args.Responses
		}
		return jsonResult(svc.Test(ctx, in)), nil

	case "add":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		ref, err := normalizeSecretRef(args.KeyRef, args.KeyEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		in := providers.Input{
			ID:     args.ID,
			Preset: args.Preset,
			API:    args.API,
			KeyRef: ref,
		}
		if args.Name != nil {
			in.Name = *args.Name
		}
		if args.BaseURL != nil {
			in.BaseURL = *args.BaseURL
		}
		if args.Models != nil {
			in.Models = *args.Models
		}
		if args.Kinds != nil {
			in.Kinds = *args.Kinds
		}
		if args.Responses != nil {
			in.Responses = *args.Responses
		}
		p, err := svc.Add(in)
		if err != nil {
			return tools.Errorf("add provider: %v", err), nil
		}
		var assigned []string
		if len(args.AssignToAgents) > 0 {
			var pick string
			if len(p.Models) > 0 {
				pick = p.Models[0]
			} else if llms != nil {
				if ad, ok := llms.Get(p.ID); ok {
					if ms, err := ad.Models(ctx); err == nil && len(ms) > 0 {
						pick = ms[0].ID
					}
				}
			}
			if pick != "" {
				mref := llm.ModelRef{Provider: p.ID, Model: pick}
				all := slices.Contains(args.AssignToAgents, "*")
				for _, a := range s.agents.List() {
					if a.Spec().Ephemeral || a.IsChat() {
						continue
					}
					if !all && !slices.Contains(args.AssignToAgents, a.ID()) && !slices.Contains(args.AssignToAgents, a.Spec().Name) {
						continue
					}
					_ = a.Update(func(sp *agent.Spec) {
						next := []llm.ModelRef{mref}
						for _, old := range sp.Models {
							if old.Provider != mref.Provider || old.Model != mref.Model {
								next = append(next, old)
							}
						}
						sp.Models = next
					})
					assigned = append(assigned, a.ID())
				}
			}
		}
		s.recordAudit("control/provider.add", map[string]any{"id": p.ID, "api": p.API, "preset": p.Preset})
		s.publishSSE("models.changed", map[string]any{"provider": p.ID})
		return jsonResult(map[string]any{"added": true, "provider": p, "assignedAgents": assigned}), nil

	case "update":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		if strings.TrimSpace(args.ID) == "" {
			return tools.Errorf("id is required for update"), nil
		}
		ref, err := normalizeSecretRef(args.KeyRef, args.KeyEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		pt := providers.Patch{
			Name:      args.Name,
			BaseURL:   args.BaseURL,
			KeyRef:    ref,
			Models:    args.Models,
			Kinds:     args.Kinds,
			Responses: args.Responses,
		}
		p, err := svc.Update(strings.TrimSpace(args.ID), pt)
		if err != nil {
			return tools.Errorf("update provider: %v", err), nil
		}
		s.recordAudit("control/provider.update", map[string]any{"id": p.ID})
		s.publishSSE("models.changed", map[string]any{"provider": p.ID})
		return jsonResult(map[string]any{"updated": true, "provider": p}), nil

	case "remove":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		id := strings.TrimSpace(args.ID)
		cur, ok := svc.Get(id)
		if !ok {
			return tools.Errorf("provider %q not found", id), nil
		}
		snapID, err := s.deleteWithSnapshot(ctx, "provider", cur.ID, func() error { return svc.Remove(id) })
		if err != nil {
			return tools.Errorf("remove provider: %v", err), nil
		}
		s.recordAudit("control/provider.remove", map[string]any{"id": id, "snapshot": snapID})
		s.publishSSE("models.changed", map[string]any{"provider": id})
		return jsonResult(map[string]any{"removed": true, "id": id, "snapshot": snapID}), nil

	case "models":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		ms, err := svc.ModelSwitches(ctx, strings.TrimSpace(args.ID))
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		return jsonResult(map[string]any{"provider": args.ID, "models": ms}), nil

	case "toggle_model":
		if !hasSvc {
			return tools.Errorf("providers service is not loaded"), nil
		}
		if args.Enabled == nil || strings.TrimSpace(args.ID) == "" || strings.TrimSpace(args.Model) == "" {
			return tools.Errorf("id, model, and enabled are required for toggle_model"), nil
		}
		if err := svc.SetModelEnabled(ctx, strings.TrimSpace(args.ID), strings.TrimSpace(args.Model), *args.Enabled); err != nil {
			return tools.Errorf("%v", err), nil
		}
		s.publishSSE("models.changed", map[string]any{"provider": args.ID})
		return jsonResult(map[string]any{"ok": true, "provider": args.ID, "model": args.Model, "enabled": *args.Enabled}), nil

	case "get_routing":
		rt, ok := kernel.Lookup[*router.Router](s.c, agentloop.RouterKey)
		if !ok {
			return tools.Errorf("router service is not loaded"), nil
		}
		return jsonResult(map[string]any{"routes": rt.Routes()}), nil

	case "set_routing":
		rt, ok := kernel.Lookup[*router.Router](s.c, agentloop.RouterKey)
		if !ok {
			return tools.Errorf("router service is not loaded"), nil
		}
		var next []router.Route
		for _, r := range args.Routes {
			ref, err := llm.ParseRef(strings.TrimSpace(r.Model))
			if err != nil {
				return tools.Errorf("invalid model ref %q: %v", r.Model, err), nil
			}
			next = append(next, router.Route{Task: strings.TrimSpace(r.Task), Model: ref.String()})
		}
		if err := rt.SaveRoutes(next); err != nil {
			return tools.Errorf("save routes: %v", err), nil
		}
		s.recordAudit("control/routing.set", map[string]any{"count": len(next)})
		return jsonResult(map[string]any{"ok": true, "routes": rt.Routes()}), nil

	default:
		return tools.Errorf("unknown action %q", args.Action), nil
	}
}
