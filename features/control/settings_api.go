package control

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/mcp"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/features/proxy"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/rules"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
)

func (s *Service) settingsTool() *tools.Tool {
	return &tools.Tool{
		Name:     "crew_settings",
		Category: tools.CategoryWrite,
		Description: "Inspect and modify Crewbase system settings and infrastructure across domains: " +
			"'primary' (get/set your own primary assistant preferences, including maximum parallel tasks and independent review; set changes only supplied fields), " +
			"'proxy' (get/set/test Crewbase outbound HTTP/SOCKS5 proxy, or detect running local proxies like Clash/Mihomo/Surge), " +
			"'workspace' (get/set default workspace base folder), " +
			"'mcp' (list/get/probe/add/update/enable/disable/delete MCP servers), " +
			"'skills' (list/read/upsert/delete global or per-agent SKILL.md skills), " +
			"'teams' (list/create/update/move_agent/delete teams), " +
			"'routines' (list/create/update/run_now/delete scheduled routines), " +
			"'workflows' (list/get/run/cancel/delete workflows), " +
			"'rules' (list/remember/revoke/set_agent_rule permission rules), and " +
			"'snapshots' (list/restore recently deleted Crewbase objects).",
		Params: tools.Schema(map[string]any{
			"domain": map[string]any{
				"type": "string",
				"enum": []string{"primary", "proxy", "workspace", "mcp", "skills", "teams", "routines", "workflows", "rules", "snapshots"},
			},
			"action": map[string]any{
				"type":        "string",
				"description": "Operation within the chosen domain (e.g. get, set, detect, test, list, probe, add, update, enable, disable, delete, read, upsert, create, move_agent, run_now, run, cancel, remember, revoke, set_agent_rule, restore).",
			},
			"id":     tools.Prop("string", "Target item ID / server name / skill name / snapshot ID."),
			"agent":  tools.Prop("string", "Target agent ID where applicable (skills, teams move_agent, routines, rules)."),
			"params": map[string]any{"type": "object", "description": "Domain-specific configuration fields. For primary use only changed fields: parallel (integer 1-8), review (boolean), tokenLimit (daily tokens, 0 unlimited), autoBrief, hour (0-23), economy, allTeams, restrictPrivateDm, remote. Other domains (e.g. {enabled, type, host, port, bypass} for proxy; {name, transport, command, url, env, headers, scope, trust, enabled} for mcp; {content} for skills; {name, schedule, prompt, mode, enabled} for routines; {category, verdict} for rules)."},
		}, "domain", "action"),
		Execute: s.execSettings,
	}
}

func (s *Service) execSettings(ctx context.Context, call tools.Call) (tools.Result, error) {
	if err := s.authorize(call); err != nil {
		return tools.Errorf("%v", err), nil
	}
	var args struct {
		Domain string          `json:"domain"`
		Action string          `json:"action"`
		ID     string          `json:"id"`
		Agent  string          `json:"agent"`
		Params json.RawMessage `json:"params"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	act := strings.ToLower(strings.TrimSpace(args.Action))

	switch args.Domain {
	case "primary":
		svc, ok := kernel.Lookup[*primary.Service](s.c, primary.Key)
		if !ok {
			return tools.Errorf("primary assistant is not loaded"), nil
		}
		switch act {
		case "get", "list":
			return jsonResult(map[string]any{"settings": svc.CurrentSettings()}), nil
		case "set", "update":
			saved, err := svc.PatchSettings(args.Params)
			if err != nil {
				return tools.Errorf("set primary settings: %v", err), nil
			}
			s.recordAudit("control/primary.set", map[string]any{"settings": saved})
			return jsonResult(map[string]any{"updated": true, "settings": saved}), nil
		default:
			return tools.Errorf("unknown primary action %q (use get or set)", act), nil
		}

	case "proxy":
		svc, ok := kernel.Lookup[*proxy.Service](s.c, proxy.ServiceKey)
		if !ok {
			return tools.Errorf("proxy service is not loaded"), nil
		}
		switch act {
		case "get", "list":
			return jsonResult(map[string]any{"settings": svc.Settings(), "env": proxy.EnvProxy()}), nil
		case "detect":
			return jsonResult(map[string]any{"found": proxy.Detect(ctx), "current": svc.Settings()}), nil
		case "test", "set":
			var in struct {
				proxy.Input
				PasswordRef string `json:"password_ref"`
				PasswordEnv string `json:"password_env"`
			}
			in.Settings = svc.Settings()
			if len(args.Params) > 0 {
				if err := json.Unmarshal(args.Params, &in); err != nil {
					return tools.Errorf("invalid proxy params: %v", err), nil
				}
			}
			if in.Password == "" && (in.PasswordRef != "" || in.PasswordEnv != "") {
				ref, err := normalizeSecretRef(in.PasswordRef, in.PasswordEnv)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
				if !ok {
					return tools.Errorf("credentials vault unavailable"), nil
				}
				pw, err := cs.Resolve(ctx, ref)
				if err != nil {
					return tools.Errorf("resolve %s: %v", ref, err), nil
				}
				in.Password = pw
			}
			if act == "test" {
				chk, err := svc.Test(ctx, in.Input)
				if err != nil {
					return tools.Errorf("test proxy: %v", err), nil
				}
				return jsonResult(chk), nil
			}
			st, err := svc.Set(ctx, in.Input)
			if err != nil {
				return tools.Errorf("set proxy: %v", err), nil
			}
			s.recordAudit("control/proxy.set", map[string]any{"enabled": st.Enabled, "type": st.Type, "host": st.Host, "port": st.Port})
			return jsonResult(map[string]any{"updated": true, "settings": st}), nil
		default:
			return tools.Errorf("unknown proxy action %q (use get, detect, test, set)", act), nil
		}

	case "workspace":
		switch act {
		case "get", "list":
			dir, isDef := s.agents.WorkspaceBase()
			return jsonResult(map[string]any{"dir": dir, "isDefault": isDef, "default": s.agents.DefaultWorkspaceBase()}), nil
		case "set":
			var p struct {
				Dir string `json:"dir"`
			}
			if len(args.Params) > 0 {
				_ = json.Unmarshal(args.Params, &p)
			}
			if p.Dir == "" && args.ID != "" {
				p.Dir = args.ID
			}
			dir, err := s.agents.SetWorkspaceBase(p.Dir)
			if err != nil {
				return tools.Errorf("set workspace base: %v", err), nil
			}
			_, isDef := s.agents.WorkspaceBase()
			s.recordAudit("control/workspace.set", map[string]any{"dir": dir})
			return jsonResult(map[string]any{"updated": true, "dir": dir, "isDefault": isDef}), nil
		default:
			return tools.Errorf("unknown workspace action %q (use get, set)", act), nil
		}

	case "mcp":
		svc, ok := kernel.Lookup[*mcp.Service](s.c, mcp.ServiceKey)
		if !ok {
			return tools.Errorf("mcp service is not loaded"), nil
		}
		switch act {
		case "list":
			return jsonResult(map[string]any{"servers": svc.List()}), nil
		case "get":
			v, ok := svc.Get(strings.TrimSpace(args.ID))
			if !ok {
				return tools.Errorf("MCP server %q not found", args.ID), nil
			}
			ts, _ := svc.Tools(v.Name)
			return jsonResult(map[string]any{"server": v, "tools": ts}), nil
		case "probe":
			if strings.TrimSpace(args.ID) != "" && len(args.Params) == 0 {
				ts, err := svc.ProbeNamed(ctx, strings.TrimSpace(args.ID))
				if err != nil {
					return tools.Errorf("probe MCP server %s: %v", args.ID, err), nil
				}
				return jsonResult(map[string]any{"ok": true, "tools": ts}), nil
			}
			var srv mcp.Server
			if err := json.Unmarshal(args.Params, &srv); err != nil {
				return tools.Errorf("invalid MCP server params: %v", err), nil
			}
			if srv.Name == "" {
				srv.Name = strings.TrimSpace(args.ID)
			}
			ts, err := svc.Probe(ctx, srv)
			if err != nil {
				return tools.Errorf("probe MCP server: %v", err), nil
			}
			return jsonResult(map[string]any{"ok": true, "tools": ts}), nil
		case "add":
			var srv mcp.Server
			srv.Enabled = true
			srv.Scope = mcp.ScopeGlobal
			if len(args.Params) > 0 {
				if err := json.Unmarshal(args.Params, &srv); err != nil {
					return tools.Errorf("invalid MCP server params: %v", err), nil
				}
			}
			if srv.Name == "" {
				srv.Name = strings.TrimSpace(args.ID)
			}
			v, err := svc.Add(srv)
			if err != nil {
				return tools.Errorf("add MCP server: %v", err), nil
			}
			s.recordAudit("control/mcp.add", map[string]any{"name": v.Name, "transport": v.Transport, "scope": v.Scope})
			return jsonResult(map[string]any{"added": true, "server": v}), nil
		case "update":
			name := strings.TrimSpace(args.ID)
			var patch mcp.Server
			if err := json.Unmarshal(args.Params, &patch); err != nil {
				return tools.Errorf("invalid MCP update params: %v", err), nil
			}
			if name == "" {
				name = patch.Name
			}
			var raw map[string]json.RawMessage
			_ = json.Unmarshal(args.Params, &raw)
			v, err := svc.Update(name, func(cur *mcp.Server) {
				if _, ok := raw["transport"]; ok {
					cur.Transport = patch.Transport
				}
				if _, ok := raw["command"]; ok {
					cur.Command = patch.Command
				}
				if _, ok := raw["env"]; ok {
					cur.Env = patch.Env
				}
				if _, ok := raw["url"]; ok {
					cur.URL = patch.URL
				}
				if _, ok := raw["headers"]; ok {
					cur.Headers = patch.Headers
				}
				if _, ok := raw["roots"]; ok {
					cur.Roots = patch.Roots
				}
				if _, ok := raw["scope"]; ok {
					cur.Scope = patch.Scope
				}
				if _, ok := raw["enabled"]; ok {
					cur.Enabled = patch.Enabled
				}
				if _, ok := raw["trust"]; ok {
					cur.Trust = patch.Trust
				}
				if _, ok := raw["alwaysLoad"]; ok {
					cur.AlwaysLoad = patch.AlwaysLoad
				}
			})
			if err != nil {
				return tools.Errorf("update MCP server: %v", err), nil
			}
			s.recordAudit("control/mcp.update", map[string]any{"name": v.Name})
			return jsonResult(map[string]any{"updated": true, "server": v}), nil
		case "enable", "disable":
			v, err := svc.SetEnabled(strings.TrimSpace(args.ID), act == "enable")
			if err != nil {
				return tools.Errorf("%s MCP server: %v", act, err), nil
			}
			return jsonResult(map[string]any{"ok": true, "server": v}), nil
		case "delete", "remove":
			name := strings.TrimSpace(args.ID)
			cur, ok := svc.Get(name)
			if !ok {
				return tools.Errorf("MCP server %q not found", name), nil
			}
			snapID, err := s.deleteWithSnapshot(ctx, "mcp", cur.Name, func() error { return svc.Remove(name) })
			if err != nil {
				return tools.Errorf("remove MCP server: %v", err), nil
			}
			s.recordAudit("control/mcp.delete", map[string]any{"name": name, "snapshot": snapID})
			return jsonResult(map[string]any{"deleted": true, "name": name, "snapshot": snapID}), nil
		default:
			return tools.Errorf("unknown mcp action %q", act), nil
		}

	case "skills":
		svc, ok := kernel.Lookup[*skills.Service](s.c, skills.ServiceKey)
		if !ok {
			return tools.Errorf("skills service is not loaded"), nil
		}
		agentID := strings.TrimSpace(args.Agent)
		switch act {
		case "list":
			if agentID != "" {
				return jsonResult(map[string]any{"agent": agentID, "skills": svc.List(agentID)}), nil
			}
			return jsonResult(map[string]any{"skills": svc.All()}), nil
		case "read", "get":
			sk, body, extra, err := svc.Load(agentID, strings.TrimSpace(args.ID))
			if err != nil {
				return tools.Errorf("load skill: %v", err), nil
			}
			return jsonResult(map[string]any{"skill": sk, "content": body, "files": extra}), nil
		case "upsert", "add", "create", "update":
			var p struct {
				Name        string            `json:"name"`
				Description string            `json:"description"`
				Content     string            `json:"content"`
				Files       map[string]string `json:"files"`
			}
			if len(args.Params) > 0 {
				if err := json.Unmarshal(args.Params, &p); err != nil {
					return tools.Errorf("invalid skill params: %v", err), nil
				}
			}
			if p.Name == "" {
				p.Name = strings.TrimSpace(args.ID)
			}
			if p.Name == "" {
				return tools.Errorf("skill name is required"), nil
			}
			files := map[string][]byte{}
			for k, v := range p.Files {
				files[k] = []byte(v)
			}
			if p.Content != "" {
				md := p.Content
				if !strings.HasPrefix(strings.TrimSpace(md), "---") {
					desc := p.Description
					if desc == "" {
						desc = p.Name
					}
					md = fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", p.Name, desc, md)
				}
				files["SKILL.md"] = []byte(md)
			}
			sk, err := svc.Replace(agentID, p.Name, files)
			if err != nil {
				sk, err = svc.Install(agentID, p.Name, files)
			}
			if err != nil {
				return tools.Errorf("save skill: %v", err), nil
			}
			s.recordAudit("control/skill.upsert", map[string]any{"name": sk.Name, "agent": agentID})
			return jsonResult(map[string]any{"saved": true, "skill": sk}), nil
		case "delete", "remove":
			if err := svc.Remove(agentID, strings.TrimSpace(args.ID)); err != nil {
				return tools.Errorf("remove skill: %v", err), nil
			}
			return jsonResult(map[string]any{"deleted": true, "name": args.ID}), nil
		default:
			return tools.Errorf("unknown skills action %q", act), nil
		}

	case "teams":
		svc, ok := kernel.Lookup[*teams.Service](s.c, teams.ServiceKey)
		if !ok {
			return tools.Errorf("teams service is not loaded"), nil
		}
		switch act {
		case "list":
			return jsonResult(map[string]any{"teams": svc.List()}), nil
		case "create":
			var in teams.Input
			if len(args.Params) > 0 {
				if err := json.Unmarshal(args.Params, &in); err != nil {
					return tools.Errorf("invalid team params: %v", err), nil
				}
			}
			if in.Name == "" {
				in.Name = strings.TrimSpace(args.ID)
			}
			v, err := svc.Create(in, "owner")
			if err != nil {
				return tools.Errorf("create team: %v", err), nil
			}
			return jsonResult(map[string]any{"created": true, "team": v}), nil
		case "update":
			var in teams.Input
			if err := json.Unmarshal(args.Params, &in); err != nil {
				return tools.Errorf("invalid team params: %v", err), nil
			}
			v, err := svc.Update(strings.TrimSpace(args.ID), in)
			if err != nil {
				return tools.Errorf("update team: %v", err), nil
			}
			return jsonResult(map[string]any{"updated": true, "team": v}), nil
		case "move_agent":
			targetAgent := strings.TrimSpace(args.Agent)
			if a, found := s.findAgent(targetAgent); found {
				targetAgent = a.ID()
			}
			a, err := svc.Move(targetAgent, strings.TrimSpace(args.ID))
			if err != nil {
				return tools.Errorf("move agent: %v", err), nil
			}
			return jsonResult(map[string]any{"moved": true, "agent": summarizeAgent(a)}), nil
		case "delete":
			if err := svc.Delete(strings.TrimSpace(args.ID)); err != nil {
				return tools.Errorf("delete team: %v", err), nil
			}
			return jsonResult(map[string]any{"deleted": true, "id": args.ID}), nil
		default:
			return tools.Errorf("unknown teams action %q", act), nil
		}

	case "routines":
		svc, ok := kernel.Lookup[*routines.Service](s.c, routines.ServiceKey)
		if !ok {
			return tools.Errorf("routines service is not loaded"), nil
		}
		switch act {
		case "list":
			return jsonResult(map[string]any{"routines": svc.List()}), nil
		case "create":
			var r routines.Routine
			r.Enabled = true
			if len(args.Params) > 0 {
				if err := json.Unmarshal(args.Params, &r); err != nil {
					return tools.Errorf("invalid routine params: %v", err), nil
				}
			}
			if r.Agent == "" {
				r.Agent = strings.TrimSpace(args.Agent)
			}
			if a, found := s.findAgent(r.Agent); found {
				r.Agent = a.ID()
			}
			out, err := svc.Create(r)
			if err != nil {
				return tools.Errorf("create routine: %v", err), nil
			}
			return jsonResult(map[string]any{"created": true, "routine": out}), nil
		case "update":
			var patch routines.Routine
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(args.Params, &patch); err != nil {
				return tools.Errorf("invalid routine update params: %v", err), nil
			}
			_ = json.Unmarshal(args.Params, &raw)
			out, err := svc.Update(strings.TrimSpace(args.ID), func(cur *routines.Routine) {
				if _, ok := raw["name"]; ok {
					cur.Name = patch.Name
				}
				if _, ok := raw["prompt"]; ok {
					cur.Prompt = patch.Prompt
				}
				if _, ok := raw["schedule"]; ok {
					cur.Schedule = patch.Schedule
				}
				if _, ok := raw["mode"]; ok {
					cur.Mode = patch.Mode
				}
				if _, ok := raw["model"]; ok {
					cur.Model = patch.Model
				}
				if _, ok := raw["enabled"]; ok {
					cur.Enabled = patch.Enabled
				}
			})
			if err != nil {
				return tools.Errorf("update routine: %v", err), nil
			}
			return jsonResult(map[string]any{"updated": true, "routine": out}), nil
		case "run_now", "run":
			if err := svc.RunNow(ctx, strings.TrimSpace(args.ID)); err != nil {
				return tools.Errorf("run routine: %v", err), nil
			}
			return jsonResult(map[string]any{"triggered": true, "id": args.ID}), nil
		case "delete":
			id := strings.TrimSpace(args.ID)
			sid, err := s.DeleteRoutine(ctx, id)
			if err != nil {
				return tools.Errorf("delete routine: %v", err), nil
			}
			return jsonResult(map[string]any{"deleted": true, "id": id, "snapshot": sid}), nil
		default:
			return tools.Errorf("unknown routines action %q", act), nil
		}

	case "workflows":
		svc, ok := kernel.Lookup[*workflows.Service](s.c, workflows.ServiceKey)
		if !ok {
			return tools.Errorf("workflows service is not loaded"), nil
		}
		switch act {
		case "list":
			return jsonResult(map[string]any{"workflows": svc.List()}), nil
		case "get":
			v, ok := svc.Get(strings.TrimSpace(args.ID))
			if !ok {
				return tools.Errorf("workflow %q not found", args.ID), nil
			}
			runs, _ := svc.Runs(v.ID)
			return jsonResult(map[string]any{"workflow": v, "runs": runs}), nil
		case "run", "start":
			var p struct {
				Input string `json:"input"`
			}
			if len(args.Params) > 0 {
				_ = json.Unmarshal(args.Params, &p)
			}
			rv, err := svc.Start(strings.TrimSpace(args.ID), p.Input)
			if err != nil {
				return tools.Errorf("start workflow: %v", err), nil
			}
			return jsonResult(map[string]any{"started": true, "run": rv}), nil
		case "cancel":
			if err := svc.Cancel(strings.TrimSpace(args.ID)); err != nil {
				return tools.Errorf("cancel workflow run: %v", err), nil
			}
			return jsonResult(map[string]any{"cancelled": true, "run": args.ID}), nil
		case "delete":
			id := strings.TrimSpace(args.ID)
			sid, err := s.deleteWithSnapshot(ctx, "workflow", id, func() error { return svc.Delete(id) })
			if err != nil {
				return tools.Errorf("delete workflow: %v", err), nil
			}
			s.recordAudit("control/workflow.delete", map[string]any{"id": id, "snapshot": sid})
			return jsonResult(map[string]any{"deleted": true, "id": id, "snapshot": sid}), nil
		default:
			return tools.Errorf("for full workflow graph creation/editing use crew_api on /api/workflows; supported quick actions: list, get, run, cancel, delete"), nil
		}

	case "rules":
		eng, ok := kernel.Lookup[*rules.Engine](s.c, rules.ServiceKey)
		if !ok {
			return tools.Errorf("rules engine is not loaded"), nil
		}
		targetAgent := strings.TrimSpace(args.Agent)
		if a, found := s.findAgent(targetAgent); found {
			targetAgent = a.ID()
		}
		var p struct {
			Category string `json:"category"`
			Verdict  string `json:"verdict"`
		}
		if len(args.Params) > 0 {
			_ = json.Unmarshal(args.Params, &p)
		}
		if p.Category == "" {
			p.Category = strings.TrimSpace(args.ID)
		}
		switch act {
		case "list", "get":
			res := map[string]any{"remembered": eng.Remembered()}
			if targetAgent != "" {
				res["agentRules"] = eng.AgentRules(targetAgent)
			}
			return jsonResult(res), nil
		case "remember":
			stored, err := eng.Remember(targetAgent, p.Category)
			if err != nil {
				return tools.Errorf("remember rule: %v", err), nil
			}
			return jsonResult(map[string]any{"stored": stored, "agent": targetAgent, "category": p.Category}), nil
		case "revoke":
			if err := eng.Revoke(targetAgent, p.Category); err != nil {
				return tools.Errorf("revoke remembered rule: %v", err), nil
			}
			return jsonResult(map[string]any{"revoked": true, "agent": targetAgent, "category": p.Category}), nil
		case "set_agent_rule":
			v, err := rules.ParseVerdict(p.Verdict)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			if err := eng.SetAgentRule(targetAgent, p.Category, v); err != nil {
				return tools.Errorf("set agent rule: %v", err), nil
			}
			return jsonResult(map[string]any{"ok": true, "agent": targetAgent, "category": p.Category, "verdict": v}), nil
		default:
			return tools.Errorf("unknown rules action %q", act), nil
		}

	case "snapshots":
		switch act {
		case "list":
			list, err := s.listSnapshots()
			if err != nil {
				return tools.Errorf("list snapshots: %v", err), nil
			}
			return jsonResult(map[string]any{"snapshots": list}), nil
		case "restore":
			out, err := s.restoreSnapshot(ctx, strings.TrimSpace(args.ID))
			if err != nil {
				return tools.Errorf("restore snapshot: %v", err), nil
			}
			return jsonResult(out), nil
		default:
			return tools.Errorf("unknown snapshots action %q (use list, restore)", act), nil
		}

	default:
		return tools.Errorf("unknown domain %q", args.Domain), nil
	}
}

// ---------------------------------------------------------------- Tier-2 Inline Gateway Bridge

func (s *Service) apiRoutesTool() *tools.Tool {
	return &tools.Tool{
		Name:        "crew_api_routes",
		Category:    tools.CategoryRead,
		Load:        tools.LoadDeferred,
		Description: "List or search all registered internal Crewbase /api/* management routes on the live gateway so you can inspect or operate any feature (IM gateways, webhooks, heartbeat, agentdocs, library, git, plugins, catalog, etc.) via crew_api.",
		Params: tools.Schema(map[string]any{
			"query": tools.Prop("string", "Optional case-insensitive substring to filter routes by path or HTTP method (e.g. 'webhook', 'im', 'agentdocs', 'git')."),
		}),
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			if err := s.authorize(call); err != nil {
				return tools.Errorf("%v", err), nil
			}
			gw, ok := kernel.Lookup[*gateway.Gateway](s.c, gateway.ServiceKey)
			if !ok {
				return tools.Errorf("gateway service is not loaded in this profile"), nil
			}
			var args struct {
				Query string `json:"query"`
			}
			_ = call.Decode(&args)
			q := strings.ToLower(strings.TrimSpace(args.Query))
			all := gw.Routes()
			var matched []gateway.RouteInfo
			for _, rt := range all {
				if q == "" || strings.Contains(strings.ToLower(rt.Path), q) || strings.EqualFold(rt.Method, q) {
					matched = append(matched, rt)
				}
			}
			return jsonResult(map[string]any{"count": len(matched), "routes": matched}), nil
		},
	}
}

func (s *Service) apiTool() *tools.Tool {
	return &tools.Tool{
		Name:     "crew_api",
		Category: tools.CategoryWrite,
		Description: "Universal in-process Crewbase control bridge: invoke ANY internal /api/* route directly as the host owner (GET, POST, PUT, PATCH, DELETE) with zero token exposure and automatic UI SSE updates. " +
			"Supports host-side secret substitution in JSON string values via '$vault:crewbase/<name>' or '$env:<VAR>' so plaintext secrets never enter model arguments. Use crew_api_routes to discover exact paths for IM config, webhooks, heartbeat, agentdocs, plugins, catalog, library or git. Use crew_settings for primary assistant preferences.",
		Params: tools.Schema(map[string]any{
			"method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE"}},
			"path":   tools.Prop("string", "Internal API path starting with /api/ (query string allowed, e.g. '/api/webhooks' or '/api/im')."),
			"body":   map[string]any{"type": "object", "description": "Optional JSON request body. Any string value starting with '$vault:' or '$env:' is resolved host-side from the vault or environment before calling the handler."},
		}, "method", "path"),
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			if err := s.authorize(call); err != nil {
				return tools.Errorf("%v", err), nil
			}
			gw, ok := kernel.Lookup[*gateway.Gateway](s.c, gateway.ServiceKey)
			if !ok {
				return tools.Errorf("gateway service is not loaded in this profile"), nil
			}
			var args struct {
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			expandedBody, secrets, err := s.expandBodySecrets(ctx, args.Body)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			var out any
			invoke := func() error {
				var e error
				out, e = gw.InvokeOwner(ctx, args.Method, args.Path, expandedBody)
				return e
			}
			if kind, id := deleteTarget(args.Method, args.Path); kind != "" {
				var sid string
				sid, err = s.deleteWithSnapshot(ctx, kind, id, invoke)
				if err == nil {
					out = map[string]any{"deleted": true, "snapshot": sid, "result": out}
				}
			} else {
				err = invoke()
			}
			if err != nil {
				return tools.Errorf("%s %s: %s", strings.ToUpper(args.Method), args.Path, scrubSecrets(err.Error(), secrets)), nil
			}
			if strings.ToUpper(args.Method) != "GET" {
				s.recordAudit("control/api", map[string]any{"method": strings.ToUpper(args.Method), "path": args.Path})
			}
			b, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				return tools.Errorf("marshal response: %v", err), nil
			}
			return tools.Text(scrubSecrets(string(b), secrets)), nil
		},
	}
}
