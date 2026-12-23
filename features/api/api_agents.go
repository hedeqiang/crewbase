package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
)

type createBody struct {
	agent.Spec
	Models []string `json:"modelRefs,omitempty"`
	// Template is the key of the template the form started from; it names
	// the id when the agent's name is not ASCII.
	Template string `json:"template,omitempty"`
	// Greet: the new agent introduces itself in its conversation (a model
	// turn), before the person says anything.
	Greet bool `json:"greet,omitempty"`
}

// wsView is Settings › 通用 › 默认工作区: where new agents' own folders go.
type wsView struct {
	Dir       string `json:"dir"`
	IsDefault bool   `json:"isDefault"`
	Default   string `json:"default"`
}

func (h *handlers) workspaceView() wsView {
	d, def := h.agents.WorkspaceBase()
	return wsView{Dir: d, IsDefault: def, Default: h.agents.DefaultWorkspaceBase()}
}

// getWorkspace returns where new agents' own folders go.
func (h *handlers) getWorkspace(context.Context, *gateway.Request) (any, error) {
	return h.workspaceView(), nil
}

// agentAction is POST /api/agents/{id}/{stop|pause|resume}.
func (h *handlers) agentAction(action string) func(context.Context, *gateway.Request) (any, error) {
	return func(_ context.Context, r *gateway.Request) (any, error) {
		a, err := h.getAgent(r)
		if err != nil {
			return nil, err
		}
		switch action {
		case "stop":
			a.Stop()
		case "pause":
			a.Pause()
		case "resume":
			a.Resume()
		}
		return view(a), nil
	}
}

// connectorsPatch reads the "connectors" field of an agent PATCH: absent →
// unchanged (set=false); null → no limit; a list → those connectors.
// Names must be known connectors; names already on the agent's list are
// kept even when their connector is gone (removed or not loaded yet), so
// a disconnected server never blocks saving.
func connectorsPatch(c *kernel.Context, a *agent.Agent, raw json.RawMessage) (list *[]string, set bool, err error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if string(raw) == "null" {
		return nil, true, nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, false, gateway.BadRequest("connectors must be a list of names or null")
	}
	prev, _ := a.Spec().ConnectorList()
	reg, _ := kernel.Lookup[*tools.Registry](c, tools.ServiceKey)
	out := []string{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || slices.Contains(out, n) {
			continue
		}
		if !slices.Contains(prev, n) && (reg == nil || !reg.HasConnector(n)) {
			return nil, false, gateway.BadRequest("unknown connector %q", n)
		}
		out = append(out, n)
	}
	return &out, true, nil
}

// listAgents lists the agents the caller may see.
func (h *handlers) listAgents(_ context.Context, r *gateway.Request) (any, error) {
	out := []AgentView{}
	acc, limited := kernel.Lookup[Access](h.c, "access")
	for _, a := range h.agents.List() {
		if limited && !acc.Agent(r.DeviceID, a) {
			continue
		}
		out = append(out, view(a))
	}
	return map[string]any{"agents": out}, nil
}

func (h *handlers) isHostOwner(r *gateway.Request) bool {
	if r.LocalOwner() {
		return true
	}
	if r.DeviceID == "" {
		return false
	}
	if acc, ok := kernel.Lookup[Access](h.c, "access"); ok {
		return acc.ChatOwner(r.DeviceID) == ""
	}
	return false
}

func (h *handlers) bindProjectWorktree(ctx context.Context, a *agent.Agent, dir, wtMode string) error {
	if binder, ok := kernel.Lookup[agent.WorktreeBinder](h.c, agent.WorktreeBinderKey); ok {
		return binder.BindAgent(ctx, a, dir, wtMode)
	}
	if strings.TrimSpace(dir) == "" {
		return a.SetWorktreeBinding("", "", "", "", wtMode)
	}
	if wtMode == agent.WorktreeIsolated || wtMode == "" && a.Spec().LocalAgent != "" {
		return errors.New("worktree service unavailable")
	}
	return a.SetWorktreeBinding(dir, dir, "", "", wtMode)
}

// validateCreateAgent checks a POST /api/agents body before anything is made.
func (h *handlers) validateCreateAgent(r *gateway.Request) error {
	// without the access layer only the desktop creates agents
	if _, ok := kernel.Lookup[Access](h.c, "access"); !ok && r.Device != "desktop" {
		return &gateway.Error{Status: 403, Code: "forbidden", Message: "not allowed from this device"}
	}
	var b createBody
	if err := r.Decode(&b); err != nil {
		return err
	}
	if strings.TrimSpace(b.Name) == "" && b.Kind != agent.KindChat {
		return gateway.BadRequest("name is required")
	}
	if b.Kind != "" && b.Kind != agent.KindChat {
		return gateway.BadRequest("unknown kind %q", b.Kind)
	}
	// subagents only; a project folder is checked by the registry
	if b.Ephemeral || b.Parent != "" {
		return gateway.BadRequest("ephemeral agents are created by delegation only")
	}
	if b.Team != "" {
		if ts, ok := kernel.Lookup[TeamChecker](h.c, "teams"); ok && !ts.Exists(b.Team) {
			return gateway.BadRequest("no team %q", b.Team)
		}
	}
	if b.Mode == agent.ModeHost {
		return gateway.BadRequest("host mode cannot be enabled at creation")
	}
	if !agent.ValidCompactAt(b.CompactAt) {
		return gateway.BadRequest("compactAt must be 0 (automatic) or 50 to 95 percent")
	}
	if err := agent.ValidAvatar(b.Avatar, b.Vendor); err != nil {
		return gateway.BadRequest("%v", err)
	}
	if !agent.ValidLocalAgent(b.LocalAgent) {
		return gateway.BadRequest("unknown local agent %q", b.LocalAgent)
	}
	if !agent.ValidWorktreeMode(b.WorktreeMode) {
		return gateway.BadRequest("unknown worktree mode %q", b.WorktreeMode)
	}
	if b.LocalAgent != "" && !h.isHostOwner(r) {
		return &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "local CLI agents belong to the host owner only"}
	}
	for _, m := range b.Models {
		ref, err := llm.ParseRef(m)
		if err != nil {
			return gateway.BadRequest("%v", err)
		}
		if err := knownModel(h.llms, ref); err != nil {
			return err
		}
	}
	return nil
}

// createAgent makes an agent from a validated body.
func (h *handlers) createAgent(ctx context.Context, r *gateway.Request) (any, error) {
	var b createBody
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	spec := b.Spec
	spec.Primary = false
	spec.ID, spec.IDHint = "", b.Template
	// what the server decides, never the client: where the agent
	// lives, which host and conversation it has, when it was made
	spec.Home, spec.Host, spec.Session, spec.Created = "", "", "", time.Time{}
	spec.WorktreeID, spec.WorktreeBranch = "", ""
	wantDir := strings.TrimSpace(spec.SharedWorkspace)
	if wantDir == "" {
		wantDir = strings.TrimSpace(spec.ProjectRoot)
	}
	// a folder on this computer to work in: only from a computer
	// (as PATCH projectDir); a phone cannot point an agent at one
	if r.Device != "desktop" {
		spec.SharedWorkspace = ""
		spec.ProjectRoot = ""
		wantDir = ""
	} else if wantDir != "" {
		spec.SharedWorkspace = wantDir
	}
	// a new agent starts in its team's default run mode
	if spec.Mode == "" && spec.Kind != agent.KindChat {
		if ts, ok := kernel.Lookup[TeamChecker](h.c, "teams"); ok {
			spec.Mode = ts.DefaultMode(spec.Team)
		}
	}
	// a blank chat is personal: it belongs to whoever started it
	spec.Owner = ""
	if spec.Kind == agent.KindChat {
		if acc, ok := kernel.Lookup[Access](h.c, "access"); ok {
			spec.Owner = acc.ChatOwner(r.DeviceID)
		}
	}
	for _, m := range b.Models {
		ref, _ := llm.ParseRef(m)
		spec.Models = append(spec.Models, ref)
	}
	a, err := h.agents.Create(spec)
	if err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	if wantDir != "" {
		if berr := h.bindProjectWorktree(ctx, a, wantDir, spec.WorktreeMode); berr != nil {
			if err := h.agents.Delete(a.ID()); err != nil {
				return nil, err
			}
			return nil, gateway.BadRequest("%v", berr)
		}
	}
	if b.Greet && spec.Kind != agent.KindChat && spec.LocalAgent == "" {
		// it waits for the brief being written from the name, so it
		// introduces itself as that agent
		if _, err := a.Enqueue(agent.Input{Text: agentloop.GreetingPrompt, Tag: agentloop.GreetingTag}); err != nil {
			h.c.Log().Warn("new agent greeting not queued", "agent", a.ID(), "err", err)
		}
	}
	return view(a), nil
}

// getAgentView returns one agent.
func (h *handlers) getAgentView(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	return view(a), nil
}

// validatePatchAgent checks the model refs, mode and avatar of an agent PATCH.
func (h *handlers) validatePatchAgent(r *gateway.Request) error {
	var b map[string]any
	if err := r.Decode(&b); err != nil {
		return err
	}
	if refs, ok := b["modelRefs"].([]any); ok {
		// only a model the change adds is checked: one the agent
		// already has stays where it is in the order even when
		// its provider no longer lists it (the pick moves to the
		// front and the rest are sent back as they were)
		had := map[string]bool{}
		if a, err := h.getAgent(r); err == nil {
			for _, m := range a.Spec().Models {
				had[m.String()] = true
			}
		}
		for _, x := range refs {
			s, _ := x.(string)
			ref, err := llm.ParseRef(s)
			if err != nil {
				return gateway.BadRequest("%v", err)
			}
			if had[ref.String()] {
				continue
			}
			if err := knownModel(h.llms, ref); err != nil {
				return err
			}
		}
	}
	if m, ok := b["mode"].(string); ok && m != agent.ModeReadOnly && m != agent.ModeAsk && m != agent.ModeSandbox && m != agent.ModeHost {
		return gateway.BadRequest("unknown mode %q", m)
	}
	if raw, ok := b["localAgent"]; ok && raw != nil {
		la, isStr := raw.(string)
		if !isStr || !agent.ValidLocalAgent(la) {
			return gateway.BadRequest("unknown local agent %v", raw)
		}
		if la != "" && !h.isHostOwner(r) {
			return &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "local CLI agents belong to the host owner only"}
		}
		if a, err := h.getAgent(r); err == nil && a.Spec().Primary && la != "" {
			return gateway.BadRequest("the primary assistant uses built-in models")
		}
	}
	if raw, ok := b["worktreeMode"]; ok && raw != nil {
		if !h.isHostOwner(r) {
			return &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "only the host owner can change worktree isolation"}
		}
		wm, isStr := raw.(string)
		if !isStr || !agent.ValidWorktreeMode(wm) {
			return gateway.BadRequest("unknown worktree mode %v", raw)
		}
	}
	if raw, ok := b["projectDir"]; ok && raw != nil && r.Device != "desktop" {
		return &gateway.Error{Status: 403, Code: "forbidden", Message: "not allowed from this device"}
	}
	// the avatar as it would be after the change
	_, hasAvatar := b["avatar"]
	_, hasVendor := b["vendor"]
	if hasAvatar || hasVendor {
		var look agent.Spec
		if a, err := h.getAgent(r); err == nil {
			look = a.Spec()
		}
		for k, dst := range map[string]*string{"avatar": &look.Avatar, "vendor": &look.Vendor} {
			v, ok := b[k]
			if !ok || v == nil {
				continue
			}
			s, isStr := v.(string)
			if !isStr {
				return gateway.BadRequest("%s must be a string", k)
			}
			*dst = s
		}
		if err := agent.ValidAvatar(look.Avatar, look.Vendor); err != nil {
			return gateway.BadRequest("%v", err)
		}
	}
	return nil
}

// patchAgent applies an agent PATCH and records model / mode changes.
func (h *handlers) patchAgent(ctx context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		Name   *string   `json:"name"`
		Role   *string   `json:"role"`
		Mode   *string   `json:"mode"`
		Color  *string   `json:"color"`
		Shape  *string   `json:"shape"`
		Face   *string   `json:"face"`
		Avatar *string   `json:"avatar"`
		Vendor *string   `json:"vendor"`
		Folder *string   `json:"folder"`
		Models *[]string `json:"modelRefs"`
		// LocalAgent switches between built-in models ("") and a local CLI
		// driver ("codex" | "antigravity" | "claude-code").
		LocalAgent *string `json:"localAgent"`
		// WorktreeMode switches between "" (auto), "isolated" and "shared".
		WorktreeMode *string `json:"worktreeMode"`
		// Session is where the person changed it (the timeline
		// that records a new first model); "" = the agent's own.
		Session     string    `json:"session"`
		NativeTools *[]string `json:"nativeTools"`
		// Connectors: the connectors (by name) the agent may use;
		// null = every connector its scope allows.
		Connectors json.RawMessage `json:"connectors"`
		// ProjectDir: a folder to work in ("" = the agent's own workspace)
		ProjectDir *string `json:"projectDir"`
		// ToolSearch: "" (auto) | always | never; AlwaysLoad: tool
		// names or groups loaded from the start.
		CompactAt  *int      `json:"compactAt"`
		ToolSearch *string   `json:"toolSearch"`
		AlwaysLoad *[]string `json:"alwaysLoad"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	if b.CompactAt != nil && !agent.ValidCompactAt(*b.CompactAt) {
		return nil, gateway.BadRequest("compactAt must be 0 (automatic) or 50 to 95 percent")
	}
	if b.ToolSearch != nil && *b.ToolSearch != "" && *b.ToolSearch != tools.DeferAuto && *b.ToolSearch != tools.DeferAlways && *b.ToolSearch != tools.DeferNever {
		return nil, gateway.BadRequest("toolSearch is auto, always or never")
	}
	conns, setConns, err := connectorsPatch(h.c, a, b.Connectors)
	if err != nil {
		return nil, err
	}
	prevWorkspace := a.Workspace()
	prevMode := a.Mode()
	prevSpec := a.Spec()
	prevLocal := prevSpec.LocalAgent
	// Check the decoded fields as well. encoding/json accepts case variants
	// that are not present in the validation map.
	if b.LocalAgent != nil && (!agent.ValidLocalAgent(*b.LocalAgent) || prevSpec.Primary && *b.LocalAgent != "") || b.WorktreeMode != nil && !agent.ValidWorktreeMode(*b.WorktreeMode) {
		return nil, gateway.BadRequest("invalid local agent or worktree mode")
	}
	changingDriver := b.LocalAgent != nil && *b.LocalAgent != prevLocal
	if (changingDriver || b.WorktreeMode != nil || prevLocal != "" && (b.ProjectDir != nil || b.Mode != nil)) && !h.isHostOwner(r) {
		return nil, &gateway.Error{Status: 403, Code: "LOCAL_AGENT_OWNER_ONLY", Message: "only the host owner can change local CLI settings"}
	}
	if (prevLocal != "" || changingDriver) && (changingDriver || b.WorktreeMode != nil || b.ProjectDir != nil) && (a.CurrentInput() != "" || len(a.Queue()) != 0) {
		return nil, gateway.Conflict("wait for the local agent to become idle before changing its driver or workspace")
	}
	var prevFirst llm.ModelRef
	if prevLocal != "" {
		prevFirst = llm.ModelRef{Provider: "local", Model: prevLocal}
	} else if ms := prevSpec.Models; len(ms) > 0 {
		prevFirst = ms[0]
	}
	err = a.Update(func(s *agent.Spec) {
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = *v
			}
		}
		set(&s.Name, b.Name)
		set(&s.Role, b.Role)
		set(&s.Color, b.Color)
		set(&s.Shape, b.Shape)
		set(&s.Face, b.Face)
		set(&s.Avatar, b.Avatar)
		set(&s.Vendor, b.Vendor)
		set(&s.Folder, b.Folder)
		set(&s.LocalAgent, b.LocalAgent)
		set(&s.WorktreeMode, b.WorktreeMode)
		if b.Mode != nil {
			s.Mode = *b.Mode
			s.ModeUntil = time.Time{}
		}
		if setConns {
			s.Connectors = conns
		}
		if b.CompactAt != nil {
			s.CompactAt = *b.CompactAt
		}
		if b.ToolSearch != nil {
			s.ToolSearch = *b.ToolSearch
			if s.ToolSearch == tools.DeferAuto {
				s.ToolSearch = ""
			}
		}
		if b.AlwaysLoad != nil {
			s.AlwaysLoad = nil
			for _, n := range *b.AlwaysLoad {
				if n = strings.TrimSpace(n); n != "" && !slices.Contains(s.AlwaysLoad, n) {
					s.AlwaysLoad = append(s.AlwaysLoad, n)
				}
			}
		}
		if b.NativeTools != nil {
			s.NativeTools = nil
			for _, t := range *b.NativeTools {
				if t == llm.NativeWebSearch || t == llm.NativeReadURL {
					s.NativeTools = append(s.NativeTools, t)
				}
			}
		}
		if b.Models != nil {
			s.Models = nil
			for _, m := range *b.Models {
				ref, _ := llm.ParseRef(m)
				s.Models = append(s.Models, ref)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	rebindWorktree := b.ProjectDir != nil || b.WorktreeMode != nil || (b.LocalAgent != nil && *b.LocalAgent != prevLocal && a.OriginProjectDir() != "")
	if rebindWorktree {
		targetDir := a.OriginProjectDir()
		if b.ProjectDir != nil {
			targetDir = strings.TrimSpace(*b.ProjectDir)
		}
		if err := h.bindProjectWorktree(ctx, a, targetDir, a.Spec().WorktreeMode); err != nil {
			// Do not leave a failed switch pointing at a new driver or mode.
			if rollbackErr := a.Update(func(s *agent.Spec) {
				if b.LocalAgent != nil && s.LocalAgent == *b.LocalAgent {
					s.LocalAgent = prevLocal
				}
				if b.WorktreeMode != nil && s.WorktreeMode == *b.WorktreeMode {
					s.WorktreeMode = prevSpec.WorktreeMode
				}
			}); rollbackErr != nil {
				return nil, rollbackErr
			}
			return nil, gateway.BadRequest("%v", err)
		}
		if now := a.Workspace(); now != prevWorkspace {
			if ss, err := a.Session(); err == nil {
				_ = a.Inject(ss, fmt.Sprintf("[Working directory changed] From now on work in %s (previously %s). Relative paths and commands resolve here; files from the previous directory are not in this directory.", now, prevWorkspace), "workdir")
			}
		}
	}
	if b.LocalAgent != nil && *b.LocalAgent != prevLocal {
		ss, serr := a.Session()
		if b.Session != "" {
			if x, e := h.sessions.Get(b.Session); e == nil && slices.Contains(x.Meta().Agents, a.ID()) {
				ss, serr = x, nil
			}
		}
		if serr == nil {
			var toRef llm.ModelRef
			if *b.LocalAgent != "" {
				toRef = llm.ModelRef{Provider: "local", Model: *b.LocalAgent}
			} else if ms := a.Spec().Models; len(ms) > 0 {
				toRef = ms[0]
			}
			if toRef.Provider != "" && toRef.String() != prevFirst.String() {
				_, _ = ss.Append(session.TypeModelChosen, a.ID(), session.ModelSwitchData{From: prevFirst, To: toRef, Reason: "chosen"})
			}
		}
	}
	// Record a manual pick so the session router can clear a previous fallback.
	if ms := a.Spec().Models; a.Spec().LocalAgent == "" && b.Models != nil && len(ms) > 0 {
		ss, err := a.Session()
		if b.Session != "" {
			if x, e := h.sessions.Get(b.Session); e == nil && slices.Contains(x.Meta().Agents, a.ID()) {
				ss, err = x, nil
			}
		}
		// a pick is a choice even when the model is already first:
		// the conversation may be on a model it fell over to, and
		// stays there until one is chosen
		from, chosen := prevFirst, ms[0].String() != prevFirst.String()
		rt, hasRouter := kernel.Lookup[*router.Router](h.c, agentloop.RouterKey)
		if !chosen && hasRouter && err == nil {
			if x, stuck := rt.Stuck(a, ss.ID()); stuck && x.String() != ms[0].String() {
				from, chosen = x, true
			}
		}
		if chosen && err == nil {
			_, _ = ss.Append(session.TypeModelChosen, a.ID(), session.ModelSwitchData{From: from, To: ms[0], Reason: "chosen"})
			// picked by the person: tried again now, not skipped for
			// a back-off left by an earlier failure
			if hasRouter {
				rt.Reset(ms[0].String())
			}
		}
	}
	if b.Mode != nil && *b.Mode != prevMode {
		if ss, err := a.Session(); err == nil {
			sp := a.Spec()
			_, _ = ss.Append(session.TypeModeChanged, a.ID(), map[string]any{"from": prevMode, "to": sp.Mode, "until": sp.ModeUntil})
		}
	}
	return view(a), nil
}

// deleteAgent removes an agent.
func (h *handlers) deleteAgent(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if a.Spec().Primary {
		return nil, gateway.Conflict("the primary assistant cannot be deleted")
	}
	return nil, h.agents.Delete(r.Params["id"])
}

// cancelQueued drops a queued message.
func (h *handlers) cancelQueued(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if !a.Cancel(r.Params["input"]) {
		return nil, gateway.NotFound()
	}
	return view(a), nil
}

// steerQueued: 插话, a queued message joins the running turn now.
func (h *handlers) steerQueued(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	if !a.Steer(r.Params["input"]) {
		return nil, gateway.NotFound()
	}
	return view(a), nil
}

// moveQueued moves a queued message sooner or later ({by: -1 | 1 | …}).
func (h *handlers) moveQueued(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	var b struct {
		By int `json:"by"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	if !a.Move(r.Params["input"], b.By) {
		return nil, gateway.NotFound()
	}
	return view(a), nil
}

// listConnectors lists the connectors agents can be given (MCP servers,
// built-in connectors).
func (h *handlers) listConnectors(context.Context, *gateway.Request) (any, error) {
	reg, ok := kernel.Lookup[*tools.Registry](h.c, tools.ServiceKey)
	if !ok {
		return map[string]any{"connectors": []any{}}, nil
	}
	return map[string]any{"connectors": reg.Connectors()}, nil
}

// putWorkspace changes where new agents' own folders go.
func (h *handlers) putWorkspace(_ context.Context, r *gateway.Request) (any, error) {
	var b struct {
		Dir string `json:"dir"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	if _, err := h.agents.SetWorkspaceBase(b.Dir); err != nil {
		var we *agent.WorkspaceError
		if errors.As(err, &we) {
			return nil, &gateway.Error{Status: 400, Code: "workspace_" + we.Code, Message: we.Msg}
		}
		return nil, gateway.BadRequest("%v", err)
	}
	return h.workspaceView(), nil
}

// agentTools lists an agent's tools and tool groups.
func (h *handlers) agentTools(_ context.Context, r *gateway.Request) (any, error) {
	a, err := h.getAgent(r)
	if err != nil {
		return nil, err
	}
	reg, ok := kernel.Lookup[*tools.Registry](h.c, tools.ServiceKey)
	if !ok {
		return map[string]any{"tools": []any{}}, nil
	}
	// groups: the agent's tool families and whether each is in the
	// tier tool search holds back (Settings: 工具加载)
	type group struct {
		tools.Group
		Deferred bool `json:"deferred"`
		// Installed: an MCP server's or an installed plugin's tools
		Installed bool `json:"installed,omitempty"`
	}
	var deferred, core []*tools.Tool
	installed := map[string]bool{}
	for _, t := range reg.Offerable(a.ID(), "agent") {
		if t.Load == tools.LoadMeta {
			continue
		}
		if t.Source != "" || t.Plugin != "" {
			installed[tools.GroupOf(t)] = true
		}
		if t.Deferred() {
			deferred = append(deferred, t)
		} else {
			core = append(core, t)
		}
	}
	var groups []group
	for _, g := range tools.Groups(deferred) {
		groups = append(groups, group{Group: g, Deferred: true, Installed: installed[g.Name]})
	}
	for _, g := range tools.Groups(core) {
		groups = append(groups, group{Group: g, Installed: installed[g.Name]})
	}
	return map[string]any{"tools": reg.Schemas(a.ID()), "groups": groups, "deferredTokens": tools.SchemaTokens(deferred)}, nil
}
