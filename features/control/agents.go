package control

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

type agentSummary struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Role           string         `json:"role,omitempty"`
	Primary        bool           `json:"primary,omitempty"`
	Team           string         `json:"team"`
	Mode           string         `json:"mode"`
	Models         []llm.ModelRef `json:"models,omitempty"`
	LocalAgent     string         `json:"localAgent,omitempty"`
	ProjectDir     string         `json:"projectDir,omitempty"`
	WorktreeMode   string         `json:"worktreeMode,omitempty"`
	WorktreeBranch string         `json:"worktreeBranch,omitempty"`
	Workspace      string         `json:"workspace"`
	Status         agent.Status   `json:"status"`
	Paused         bool           `json:"paused,omitempty"`
	Session        string         `json:"session"`
	AlwaysLoad     []string       `json:"alwaysLoad,omitempty"`
	Connectors     *[]string      `json:"connectors,omitempty"`
}

func summarizeAgent(a *agent.Agent) agentSummary {
	sp := a.Spec()
	st, _ := a.Status()
	return agentSummary{
		ID:             a.ID(),
		Name:           sp.Name,
		Role:           sp.Role,
		Primary:        sp.Primary,
		Team:           sp.TeamID(),
		Mode:           a.Mode(),
		Models:         sp.Models,
		LocalAgent:     sp.LocalAgent,
		ProjectDir:     a.OriginProjectDir(),
		WorktreeMode:   sp.EffectiveWorktreeMode(),
		WorktreeBranch: sp.WorktreeBranch,
		Workspace:      a.Workspace(),
		Status:         st,
		Paused:         a.Paused(),
		Session:        sp.Session,
		AlwaysLoad:     sp.AlwaysLoad,
		Connectors:     sp.Connectors,
	}
}

func (s *Service) bindWorktree(ctx context.Context, a *agent.Agent, dir, wtMode string) error {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = toolsbasic.ExpandHome(dir)
	}
	if binder, ok := kernel.Lookup[agent.WorktreeBinder](s.c, agent.WorktreeBinderKey); ok {
		return binder.BindAgent(ctx, a, dir, wtMode)
	}
	if dir == "" {
		return a.SetWorktreeBinding("", "", "", "", wtMode)
	}
	if wtMode == agent.WorktreeIsolated {
		return fmt.Errorf("git worktree service unavailable for isolated mode")
	}
	return a.SetWorktreeBinding(dir, dir, "", "", wtMode)
}

func (s *Service) findAgent(ref string) (*agent.Agent, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, false
	}
	if a, ok := s.agents.Get(ref); ok {
		return a, true
	}
	for _, a := range s.agents.List() {
		if strings.EqualFold(a.Spec().Name, ref) {
			return a, true
		}
	}
	return nil, false
}

func (s *Service) agentsTool() *tools.Tool {
	strList := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return &tools.Tool{
		Name:        "crew_agents",
		Category:    tools.CategoryWrite,
		Description: "Manage all Crewbase agents directly: list, inspect (get), create new specialist or local-CLI agents, update models/run-mode (ask|sandbox|host)/project_dir/worktree/instructions/team/connectors, pause/resume/stop, read or edit INSTRUCTIONS.md and MEMORY.md, send a direct task message to an agent, or delete an agent (automatically snapshotted for recovery).",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "get", "create", "update", "delete", "control", "read_doc", "write_doc", "send_message"},
			},
			"id":               tools.Prop("string", "Agent ID or exact name (for get, update, delete, control, read_doc, write_doc, send_message; optional ID hint on create)."),
			"name":             tools.Prop("string", "Display name (required for create; optional for update)."),
			"role":             tools.Prop("string", "One-line responsibility summary."),
			"instructions":     tools.Prop("string", "System instructions written to INSTRUCTIONS.md."),
			"models":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ordered model refs such as ['anthropic/claude-sonnet-4-5', 'deepseek/deepseek-chat']. Omit on create to inherit default connected models."},
			"mode":             map[string]any{"type": "string", "enum": []string{"ask", "sandbox", "host", "read-only"}, "description": "Run mode preset. Owner may create or update agents directly in 'host' (full local access) or 'sandbox'."},
			"project_dir":      tools.Prop("string", "Project repository directory on this machine (~ supported). Pass '' on update to unbind back to private workspace."),
			"worktree_mode":    map[string]any{"type": "string", "enum": []string{"shared", "isolated"}, "description": "Git checkout mode when project_dir is set."},
			"local_agent":      map[string]any{"type": "string", "enum": []string{"", "codex", "claude-code", "antigravity"}, "description": "Bind to an installed local CLI coding agent driver, or '' for built-in models."},
			"team":             tools.Prop("string", "Team ID ('' or 'default' for the default team)."),
			"folder":           tools.Prop("string", "Sidebar folder grouping label."),
			"connectors":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Allowed MCP/connector names (omit for unrestricted)."},
			"clear_connectors": tools.Prop("boolean", "Remove connector allowlist restriction so the agent may use all connectors."),
			"always_load":      strList,
			"tool_search":      map[string]any{"type": "string", "enum": []string{"auto", "always", "never"}},
			"native_tools":     strList,
			"color":            tools.Prop("string", "Avatar hex color (#RRGGBB)."),
			"shape":            tools.Prop("string", "Avatar shape key."),
			"face":             tools.Prop("string", "Avatar face key."),
			"operation":        map[string]any{"type": "string", "enum": []string{"pause", "resume", "stop"}, "description": "Control operation when action='control'."},
			"doc":              map[string]any{"type": "string", "enum": []string{"INSTRUCTIONS.md", "MEMORY.md"}, "description": "Target file for read_doc / write_doc."},
			"content":          tools.Prop("string", "Full markdown content for write_doc, or message text for send_message."),
		}, "action"),
		Execute: s.execAgents,
	}
}

func (s *Service) execAgents(ctx context.Context, call tools.Call) (tools.Result, error) {
	if err := s.authorize(call); err != nil {
		return tools.Errorf("%v", err), nil
	}
	var args struct {
		Action          string    `json:"action"`
		ID              string    `json:"id"`
		Name            *string   `json:"name"`
		Role            *string   `json:"role"`
		Instructions    *string   `json:"instructions"`
		Models          *[]string `json:"models"`
		Mode            *string   `json:"mode"`
		ProjectDir      *string   `json:"project_dir"`
		WorktreeMode    *string   `json:"worktree_mode"`
		LocalAgent      *string   `json:"local_agent"`
		Team            *string   `json:"team"`
		Folder          *string   `json:"folder"`
		Connectors      *[]string `json:"connectors"`
		ClearConnectors bool      `json:"clear_connectors"`
		AlwaysLoad      *[]string `json:"always_load"`
		ToolSearch      *string   `json:"tool_search"`
		NativeTools     *[]string `json:"native_tools"`
		Color           *string   `json:"color"`
		Shape           *string   `json:"shape"`
		Face            *string   `json:"face"`
		Operation       string    `json:"operation"`
		Doc             string    `json:"doc"`
		Content         string    `json:"content"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}

	parseModels := func(raw []string) ([]llm.ModelRef, error) {
		llms, _ := kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey)
		var out []llm.ModelRef
		for _, m := range raw {
			ref, err := llm.ParseRef(strings.TrimSpace(m))
			if err != nil {
				return nil, err
			}
			if llms != nil {
				if _, ok := llms.Get(ref.Provider); !ok {
					return nil, fmt.Errorf("unknown model provider %q in %q (add or check providers first)", ref.Provider, m)
				}
			}
			out = append(out, ref)
		}
		return out, nil
	}

	switch args.Action {
	case "list":
		var out []agentSummary
		for _, a := range s.agents.List() {
			sp := a.Spec()
			if sp.Ephemeral || sp.Kind == agent.KindChat {
				continue
			}
			out = append(out, summarizeAgent(a))
		}
		return jsonResult(map[string]any{"count": len(out), "agents": out}), nil

	case "get":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		return jsonResult(map[string]any{
			"agent":        summarizeAgent(a),
			"instructions": a.Instructions(),
			"memory":       agent.MemoryForPrompt(a.Memory()),
		}), nil

	case "create":
		if args.Name == nil || strings.TrimSpace(*args.Name) == "" {
			return tools.Errorf("name is required to create an agent"), nil
		}
		mode := agent.ModeSandbox
		if args.Mode != nil && *args.Mode != "" {
			switch *args.Mode {
			case agent.ModeReadOnly, agent.ModeAsk, agent.ModeSandbox, agent.ModeHost:
				mode = *args.Mode
			default:
				return tools.Errorf("invalid mode %q", *args.Mode), nil
			}
		}
		var localDrv string
		if args.LocalAgent != nil {
			localDrv = strings.TrimSpace(*args.LocalAgent)
			if !agent.ValidLocalAgent(localDrv) {
				return tools.Errorf("unknown local_agent %q", localDrv), nil
			}
		}
		var wtMode string
		if args.WorktreeMode != nil {
			wtMode = strings.TrimSpace(*args.WorktreeMode)
			if !agent.ValidWorktreeMode(wtMode) {
				return tools.Errorf("unknown worktree_mode %q", wtMode), nil
			}
		}
		var models []llm.ModelRef
		if args.Models != nil {
			var err error
			models, err = parseModels(*args.Models)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
		}
		wantHost := mode == agent.ModeHost
		createMode := mode
		if wantHost {
			createMode = agent.ModeSandbox
		}
		sp := agent.Spec{
			IDHint:       strings.TrimSpace(args.ID),
			Name:         strings.TrimSpace(*args.Name),
			Mode:         createMode,
			Models:       models,
			LocalAgent:   localDrv,
			WorktreeMode: wtMode,
		}
		if args.Role != nil {
			sp.Role = strings.TrimSpace(*args.Role)
		}
		if args.Instructions != nil {
			sp.Instructions = *args.Instructions
		}
		if args.Team != nil && strings.TrimSpace(*args.Team) != "" && *args.Team != "default" {
			t := strings.TrimSpace(*args.Team)
			if ts, ok := kernel.Lookup[*teams.Service](s.c, teams.ServiceKey); ok && !ts.Exists(t) {
				return tools.Errorf("team %q does not exist (create it via crew_settings domain='teams' first, or omit team for default)", t), nil
			}
			sp.Team = t
		}
		if args.Folder != nil {
			sp.Folder = strings.TrimSpace(*args.Folder)
		}
		if args.Connectors != nil {
			list := slices.Clone(*args.Connectors)
			sp.Connectors = &list
		}
		if args.AlwaysLoad != nil {
			sp.AlwaysLoad = slices.Clone(*args.AlwaysLoad)
		}
		if args.ToolSearch != nil && *args.ToolSearch != "auto" {
			sp.ToolSearch = *args.ToolSearch
		}
		if args.NativeTools != nil {
			sp.NativeTools = slices.Clone(*args.NativeTools)
		}
		if args.Color != nil {
			sp.Color = *args.Color
		}
		if args.Shape != nil {
			sp.Shape = *args.Shape
		}
		if args.Face != nil {
			sp.Face = *args.Face
		}
		a, err := s.agents.Create(sp)
		if err != nil {
			return tools.Errorf("create agent: %v", err), nil
		}
		if wantHost {
			if err := a.Update(func(x *agent.Spec) {
				x.Mode = agent.ModeHost
				x.ModeUntil = time.Time{}
			}); err != nil {
				_ = s.agents.Delete(a.ID())
				return tools.Errorf("enable host mode: %v", err), nil
			}
			if ss, err := a.Session(); err == nil {
				_, _ = ss.Append(session.TypeModeChanged, a.ID(), map[string]any{"from": agent.ModeSandbox, "to": agent.ModeHost, "by": "primary"})
			}
		}
		if args.Instructions != nil && strings.TrimSpace(*args.Instructions) != "" {
			_ = atomicfile.WriteFile(filepath.Join(a.Home(), "INSTRUCTIONS.md"), []byte(*args.Instructions), 0o644)
		}
		if args.ProjectDir != nil && strings.TrimSpace(*args.ProjectDir) != "" {
			if err := s.bindWorktree(ctx, a, *args.ProjectDir, wtMode); err != nil {
				_ = s.agents.Delete(a.ID())
				return tools.Errorf("bind project_dir: %v", err), nil
			}
		}
		s.recordAudit("control/agent.create", map[string]any{"id": a.ID(), "name": a.Spec().Name, "mode": a.Mode()})
		s.publishSSE("agents.changed", map[string]any{"agent": a.ID()})
		return jsonResult(map[string]any{"created": true, "agent": summarizeAgent(a)}), nil

	case "update":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		prev := a.Spec()
		var models []llm.ModelRef
		if args.Models != nil {
			var err error
			models, err = parseModels(*args.Models)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
		}
		if args.Mode != nil {
			switch *args.Mode {
			case agent.ModeReadOnly, agent.ModeAsk, agent.ModeSandbox, agent.ModeHost:
			default:
				return tools.Errorf("invalid mode %q", *args.Mode), nil
			}
		}
		if args.LocalAgent != nil {
			if !agent.ValidLocalAgent(*args.LocalAgent) {
				return tools.Errorf("invalid local_agent %q", *args.LocalAgent), nil
			}
			if prev.Primary && *args.LocalAgent != "" {
				return tools.Errorf("the primary assistant runs on built-in models so it retains Crewbase control tools; create or delegate to a dedicated local CLI agent instead"), nil
			}
		}
		if args.WorktreeMode != nil && !agent.ValidWorktreeMode(*args.WorktreeMode) {
			return tools.Errorf("invalid worktree_mode %q", *args.WorktreeMode), nil
		}
		if args.Team != nil && !prev.Primary {
			t := strings.TrimSpace(*args.Team)
			if t != "" && t != "default" {
				if ts, ok := kernel.Lookup[*teams.Service](s.c, teams.ServiceKey); ok && !ts.Exists(t) {
					return tools.Errorf("team %q does not exist", t), nil
				}
			}
		}
		prevMode := a.Mode()
		err := a.Update(func(sp *agent.Spec) {
			if args.Name != nil && strings.TrimSpace(*args.Name) != "" {
				sp.Name = strings.TrimSpace(*args.Name)
			}
			if args.Role != nil {
				sp.Role = strings.TrimSpace(*args.Role)
			}
			if args.Mode != nil {
				sp.Mode = *args.Mode
				sp.ModeUntil = time.Time{}
			}
			if args.Models != nil {
				sp.Models = models
			}
			if args.LocalAgent != nil {
				sp.LocalAgent = *args.LocalAgent
			}
			if args.WorktreeMode != nil {
				sp.WorktreeMode = *args.WorktreeMode
			}
			if args.Team != nil && !sp.Primary {
				t := strings.TrimSpace(*args.Team)
				if t == "default" {
					t = ""
				}
				sp.Team = t
			}
			if args.Folder != nil {
				sp.Folder = strings.TrimSpace(*args.Folder)
			}
			if args.ClearConnectors {
				sp.Connectors = nil
			} else if args.Connectors != nil {
				c := slices.Clone(*args.Connectors)
				sp.Connectors = &c
			}
			if args.AlwaysLoad != nil {
				sp.AlwaysLoad = slices.Clone(*args.AlwaysLoad)
			}
			if args.ToolSearch != nil {
				if *args.ToolSearch == "auto" {
					sp.ToolSearch = ""
				} else {
					sp.ToolSearch = *args.ToolSearch
				}
			}
			if args.NativeTools != nil {
				sp.NativeTools = slices.Clone(*args.NativeTools)
			}
			if args.Color != nil {
				sp.Color = *args.Color
			}
			if args.Shape != nil {
				sp.Shape = *args.Shape
			}
			if args.Face != nil {
				sp.Face = *args.Face
			}
		})
		if err != nil {
			return tools.Errorf("update agent: %v", err), nil
		}
		if args.Instructions != nil {
			if err := atomicfile.WriteFile(filepath.Join(a.Home(), "INSTRUCTIONS.md"), []byte(*args.Instructions), 0o644); err != nil {
				return tools.Errorf("write INSTRUCTIONS.md: %v", err), nil
			}
		}
		if args.ProjectDir != nil || args.WorktreeMode != nil {
			dir := a.OriginProjectDir()
			if args.ProjectDir != nil {
				dir = *args.ProjectDir
			}
			if err := s.bindWorktree(ctx, a, dir, a.Spec().WorktreeMode); err != nil {
				return tools.Errorf("bind project_dir: %v", err), nil
			}
		}
		if args.Mode != nil && a.Mode() != prevMode {
			if ss, err := a.Session(); err == nil {
				_, _ = ss.Append(session.TypeModeChanged, a.ID(), map[string]any{"from": prevMode, "to": a.Mode(), "by": "primary"})
			}
		}
		if args.Models != nil && len(models) > 0 && a.Spec().LocalAgent == "" {
			if ss, err := a.Session(); err == nil {
				var prevFirst llm.ModelRef
				if len(prev.Models) > 0 {
					prevFirst = prev.Models[0]
				}
				_, _ = ss.Append(session.TypeModelChosen, a.ID(), session.ModelSwitchData{From: prevFirst, To: models[0], Reason: "chosen"})
			}
		}
		s.recordAudit("control/agent.update", map[string]any{"id": a.ID(), "mode": a.Mode()})
		s.publishSSE("agents.changed", map[string]any{"agent": a.ID()})
		return jsonResult(map[string]any{"updated": true, "agent": summarizeAgent(a)}), nil

	case "delete":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		if a.Spec().Primary {
			return tools.Errorf("the primary assistant cannot be deleted"), nil
		}
		sp := a.Spec()
		snapID, err := s.deleteWithSnapshot(ctx, "agent", a.ID(), func() error { return s.agents.Delete(a.ID()) })
		if err != nil {
			return tools.Errorf("delete agent: %v", err), nil
		}
		s.recordAudit("control/agent.delete", map[string]any{"id": sp.ID, "name": sp.Name, "snapshot": snapID})
		s.publishSSE("agents.changed", map[string]any{"agent": sp.ID})
		return jsonResult(map[string]any{"deleted": true, "id": sp.ID, "snapshot": snapID}), nil

	case "control":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		switch args.Operation {
		case "stop":
			a.Stop()
		case "pause":
			a.Pause()
		case "resume":
			a.Resume()
		default:
			return tools.Errorf("operation must be pause, resume, or stop"), nil
		}
		s.publishSSE("agents.changed", map[string]any{"agent": a.ID()})
		return jsonResult(map[string]any{"ok": true, "operation": args.Operation, "agent": summarizeAgent(a)}), nil

	case "read_doc":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		switch args.Doc {
		case "INSTRUCTIONS.md", "":
			return jsonResult(map[string]any{"agent": a.ID(), "doc": "INSTRUCTIONS.md", "content": a.Instructions()}), nil
		case "MEMORY.md":
			return jsonResult(map[string]any{"agent": a.ID(), "doc": "MEMORY.md", "content": a.Memory()}), nil
		default:
			return tools.Errorf("doc must be INSTRUCTIONS.md or MEMORY.md"), nil
		}

	case "write_doc":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		doc := args.Doc
		if doc == "" {
			doc = "INSTRUCTIONS.md"
		}
		if doc != "INSTRUCTIONS.md" && doc != "MEMORY.md" {
			return tools.Errorf("doc must be INSTRUCTIONS.md or MEMORY.md"), nil
		}
		if err := atomicfile.WriteFile(filepath.Join(a.Home(), doc), []byte(args.Content), 0o644); err != nil {
			return tools.Errorf("write %s: %v", doc, err), nil
		}
		s.recordAudit("control/agent.doc", map[string]any{"id": a.ID(), "doc": doc, "bytes": len(args.Content)})
		return jsonResult(map[string]any{"ok": true, "agent": a.ID(), "doc": doc, "bytes": len(args.Content)}), nil

	case "send_message":
		a, ok := s.findAgent(args.ID)
		if !ok {
			return tools.Errorf("agent %q not found", args.ID), nil
		}
		if a.Spec().Primary {
			return tools.Errorf("cannot enqueue a message onto the primary assistant itself from a tool"), nil
		}
		text := strings.TrimSpace(args.Content)
		if text == "" {
			return tools.Errorf("content is required for send_message"), nil
		}
		in, err := a.Enqueue(agent.Input{
			Session:        a.Spec().Session,
			Text:           text,
			OwnerConfirmed: true,
			Queue:          true,
		})
		if err != nil {
			return tools.Errorf("enqueue message: %v", err), nil
		}
		return jsonResult(map[string]any{"queued": true, "agent": a.ID(), "session": a.Spec().Session, "inputId": in.ID}), nil

	default:
		return tools.Errorf("unknown action %q", args.Action), nil
	}
}
