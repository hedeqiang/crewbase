// Package api registers the core remote methods on the gateway and bridges
// kernel events to the gateway's SSE stream.
//
// Apply only wires things up: the handlers are methods on handlers, grouped
// by domain (api_agents.go, api_messages.go, api_sessions.go,
// api_approvals.go, api_system.go), and routes lists them in the order the
// gateway registers them.
package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/sshwork"
	"github.com/hedeqiang/crewbase/kernel"
)

// AgentView is the API shape of an agent.
type AgentView struct {
	agent.Spec
	Status agent.Status `json:"status"`
	Detail string       `json:"detail,omitempty"`
	// StatusSession identifies the session an agent is working or waiting in.
	StatusSession       string        `json:"statusSession,omitempty"`
	Paused              bool          `json:"paused"`
	Queue               []agent.Input `json:"queue"`
	Workspace           string        `json:"workspace"`
	Effective           string        `json:"effectiveMode"`
	ProjectInstructions []string      `json:"projectInstructions,omitempty"`
}

func view(a *agent.Agent) AgentView {
	st, d := a.Status()
	q := a.Queue()
	// Agent updates reach people who can see the agent but might not have
	// access to the conversation that scheduled the work.
	for i := range q {
		if strings.HasPrefix(q[i].Tag, "subagent:") {
			// Named workers can be shared. Their queue is public to teammates,
			// but the parent session and its task requirements may be private.
			q[i] = agent.Input{ID: q[i].ID, Agent: q[i].Agent, Queued: q[i].Queued}
		} else if q[i].Scope != "" {
			q[i].Text, q[i].Scope = "", ""
		}
	}
	if q == nil {
		q = []agent.Input{}
	}
	return AgentView{Spec: a.Spec(), Status: st, Detail: d, StatusSession: a.StatusSession(), Paused: a.Paused(), Queue: q, Workspace: a.Workspace(), Effective: a.Mode(), ProjectInstructions: a.ProjectInstructionFiles()}
}

// ProviderView describes one model provider.
type ProviderView struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	Endpoint      string          `json:"endpoint,omitempty"`
	Version       string          `json:"version,omitempty"`
	SupportsEmbed bool            `json:"supportsEmbed,omitempty"`
	Models        []llm.ModelInfo `json:"models"`
	Quota         *llm.Quota      `json:"quota,omitempty"`
	// ModelQuota is each model's own allowance, for a provider whose models
	// draw on different accounts (magpie); a model absent has none known.
	ModelQuota map[string]llm.Quota `json:"modelQuota,omitempty"`
	Error      string               `json:"error,omitempty"`
}

// Access is the `access` service (teams): what the person behind a device
// may see. Without it everything is visible.
type Access interface {
	Agent(deviceID string, a *agent.Agent) bool
	Session(deviceID, id string) bool
	ChatOwner(deviceID string) string
}

// TeamChecker is the `teams` service as seen by the API.
type TeamChecker interface {
	Exists(id string) bool
	DefaultMode(id string) string
}

// Approver is the `members` service as seen by the API: who may approve
// what, and the name a device's messages carry.
type Approver interface {
	CanApprove(deviceID, category string) (name string, ok bool)
	SenderName(deviceID string) string
}

// handlers holds what the core API's handlers use. Optional services
// (access, teams, members, tools, approvals, router) are looked up through
// c on each request, as they may load after this plugin.
type handlers struct {
	ssh      sshwork.Service
	c        *kernel.Context
	host     *kernel.Host
	agents   *agent.Registry
	sessions *session.Store
	llms     *llm.Registry
}

// getAgent is the agent named by the {id} path parameter.
func (h *handlers) getAgent(r *gateway.Request) (*agent.Agent, error) {
	a, ok := h.agents.Get(r.Params["id"])
	if !ok {
		return nil, gateway.NotFound()
	}
	return a, nil
}

// mobile is the device list of routes phones and IM may call too.
var mobile = []string{"mobile", "im"}

// routes is every core route, in registration order.
func (h *handlers) routes() []gateway.Route {
	rs := []gateway.Route{
		// ---- system
		{Method: "GET", Path: "/api/health", Devices: mobile, Handle: h.health},
		{Method: "GET", Path: "/api/plugins", Handle: h.listPlugins},

		// ---- agents
		{Method: "POST", Path: "/api/agents/{id}/ssh", Handle: h.sshWorkspace},
		{Method: "GET", Path: "/api/agents", Devices: mobile, Handle: h.listAgents},
		// phones too: the access layer decides (a team member creates agents
		// in teams they act in, and anyone their own chats)
		{Method: "POST", Path: "/api/agents", Devices: mobile, Validate: h.validateCreateAgent, Handle: h.createAgent},
		{Method: "GET", Path: "/api/agents/{id}", Devices: mobile, Handle: h.getAgentView},
		{Method: "PATCH", Path: "/api/agents/{id}", Validate: h.validatePatchAgent, Handle: h.patchAgent},
		{Method: "DELETE", Path: "/api/agents/{id}", Handle: h.deleteAgent},
		{Method: "POST", Path: "/api/agents/{id}/clear-session", Handle: h.clearSession},
		{Method: "POST", Path: "/api/agents/{id}/messages", Devices: mobile, Validate: h.validateSend, Handle: h.sendMessage},
		{Method: "POST", Path: "/api/agents/{id}/resend", Devices: mobile, Validate: h.validateResend, Handle: h.resend},
	}
	for _, action := range []string{"stop", "pause", "resume"} {
		rs = append(rs, gateway.Route{Method: "POST", Path: "/api/agents/{id}/" + action, Devices: mobile, Handle: h.agentAction(action)})
	}
	return append(rs,
		gateway.Route{Method: "DELETE", Path: "/api/agents/{id}/queue/{input}", Devices: mobile, Handle: h.cancelQueued},
		gateway.Route{Method: "POST", Path: "/api/agents/{id}/queue/{input}/steer", Devices: mobile, Handle: h.steerQueued},
		gateway.Route{Method: "POST", Path: "/api/agents/{id}/queue/{input}/move", Devices: mobile, Handle: h.moveQueued},
		gateway.Route{Method: "GET", Path: "/api/connectors", Handle: h.listConnectors},
		// Settings › 通用 › 默认工作区: where new agents' own folders go.
		gateway.Route{Method: "GET", Path: "/api/settings/workspace", Handle: h.getWorkspace},
		gateway.Route{Method: "PUT", Path: "/api/settings/workspace", Handle: h.putWorkspace},
		gateway.Route{Method: "GET", Path: "/api/agents/{id}/tools", Handle: h.agentTools},

		// ---- sessions
		gateway.Route{Method: "GET", Path: "/api/sessions", Devices: mobile, Handle: h.listSessions},
		gateway.Route{Method: "GET", Path: "/api/sessions/{id}/events", Devices: mobile, Validate: h.validateSessionEvents, Handle: h.sessionEvents},
		gateway.Route{Method: "POST", Path: "/api/sessions/{id}/fork", Devices: mobile, Handle: h.forkSession},
		gateway.Route{Method: "DELETE", Path: "/api/sessions/{id}", Devices: mobile, Handle: h.deleteSession},

		// ---- approvals
		gateway.Route{Method: "GET", Path: "/api/approvals", Devices: mobile, Handle: h.listApprovals},
		gateway.Route{Method: "POST", Path: "/api/approvals/{callId}", Devices: mobile, Validate: h.validateDecide, Handle: h.decide},

		// ---- models
		gateway.Route{Method: "GET", Path: "/api/models", Devices: mobile, Handle: h.listModels},
	)
}

// Plugin registers the core API.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/api",
	Optional:    []string{sshwork.LoginsKey},
	Inject:      []string{gateway.ServiceKey, agent.ServiceKey, session.ServiceKey, llm.ServiceKey},
	Description: "Core remote methods: agents, sessions, approvals, models, plugins.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		h := &handlers{
			c:        c,
			host:     c.Host(),
			agents:   kernel.Use[*agent.Registry](c, agent.ServiceKey),
			sessions: kernel.Use[*session.Store](c, session.ServiceKey),
			llms:     kernel.Use[*llm.Registry](c, llm.ServiceKey),
		}
		h.ssh.Logins, _ = kernel.Lookup[*sshwork.Logins](c, sshwork.LoginsKey)
		c.MustProvide(tools.SSHKey, &h.ssh)
		c.Defer(func() { h.ssh.CloseMatching("", "") })
		agent.Deleted.Listen(c, func(id string) { h.ssh.CloseMatching(id, "") })
		g.Mount(c, "/ws/ssh-terminal", &sshSocket{g, h})
		for _, rt := range h.routes() {
			g.Handle(c, rt)
		}
		bridgeEvents(c, g.Hub(), h.agents)
		return nil
	},
})

// bridgeEvents forwards kernel events to the gateway's SSE stream.
func bridgeEvents(c *kernel.Context, hub *gateway.Hub, agents *agent.Registry) {
	session.OnEvent.Listen(c, func(a session.Appended) {
		if approval.DesktopEvent(a.Event) {
			hub.PublishDesktop("session.event", a.Event)
			return
		}
		hub.Publish("session.event", a.Event)
	})
	agent.StatusChanged.Listen(c, func(e agent.StatusEvent) { hub.Publish("agent.status", e) })
	// the agent's view is read and sent under one lock: changes made
	// at once from different goroutines (a message queued, the loop
	// claiming it) are sent in the order their views were read, so the
	// last one on the wire is the agent as it is now (a view read before
	// a claim but sent after it left the queue on screen wrong)
	var viewMu sync.Mutex
	type agentScope struct {
		team  string
		owner string // non-empty for personal chats / primary assistant
	}
	scopes := map[string]agentScope{}
	recordScope := func(a *agent.Agent) {
		sp := a.Spec()
		visited := map[string]bool{a.ID(): true}
		for cur := sp; cur.Ephemeral && cur.Parent != "" && len(visited) <= 16; {
			if visited[cur.Parent] {
				break
			}
			visited[cur.Parent] = true
			p, ok := agents.Get(cur.Parent)
			if !ok {
				if prev, known := scopes[cur.Parent]; known {
					scopes[a.ID()] = prev
					return
				}
				break
			}
			cur = p.Spec()
			sp = cur
		}
		if sp.Primary || sp.Kind == agent.KindChat {
			owner := sp.Owner
			if owner == "" {
				owner = "owner"
			}
			scopes[a.ID()] = agentScope{owner: owner}
			return
		}
		scopes[a.ID()] = agentScope{team: sp.TeamID()}
	}
	for _, a := range agents.List() {
		recordScope(a)
	}
	publishAgent := func(id string) {
		viewMu.Lock()
		defer viewMu.Unlock()
		if a, ok := agents.Get(id); ok {
			recordScope(a)
			hub.Publish("agent.updated", view(a))
		}
	}
	agent.QueueChanged.Listen(c, publishAgent)
	agent.Updated.Listen(c, func(s agent.Spec) { publishAgent(s.ID) })
	agent.Created.Listen(c, func(_ context.Context, a *agent.Agent) (struct{}, error) {
		viewMu.Lock()
		recordScope(a)
		v := view(a)
		viewMu.Unlock()
		hub.Publish("agent.updated", v)
		return struct{}{}, nil
	})
	agent.Deleted.Listen(c, func(id string) {
		viewMu.Lock()
		sc, ok := scopes[id]
		delete(scopes, id)
		viewMu.Unlock()
		payload := map[string]string{"id": id}
		if ok {
			if sc.owner != "" {
				payload["owner"] = sc.owner
			} else if sc.team != "" {
				payload["team"] = sc.team
			}
		}
		hub.Publish("agent.deleted", payload)
	})
	agentloop.Stream.Listen(c, func(e agentloop.StreamEvent) { hub.Publish("agent.stream", e) })
	approval.Changed.Listen(c, func(struct{}) { hub.Publish("approvals.changed", struct{}{}) })
	llm.AdaptersChanged.Listen(c, func(struct{}) { hub.Publish("models.changed", struct{}{}) })
}

// knownModel refuses a model its provider does not offer: a connected
// provider whose list is known and lacks it, or a provider that is not
// connected. A typo would otherwise only show at the first message, as a
// failover. "default" (the provider's own choice) is always accepted.
func knownModel(llms *llm.Registry, ref llm.ModelRef) error {
	ad, ok := llms.Get(ref.Provider)
	if !ok {
		return gateway.BadRequest("no connected provider %q", ref.Provider)
	}
	if ref.Model == "" || ref.Model == "default" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ms, err := llms.ModelsOf(ctx, ad)
	if err != nil || len(ms) == 0 {
		return nil // cannot tell: let the first request decide
	}
	for _, m := range ms {
		if m.ID == ref.Model {
			return nil
		}
	}
	// a list kept between scans (magpie): ask for it again before refusing,
	// for a model just added there
	if r, ok := ad.(interface{ Refresh(context.Context) error }); ok && r.Refresh(ctx) == nil {
		if ms, err := llms.ModelsOf(ctx, ad); err == nil {
			for _, m := range ms {
				if m.ID == ref.Model {
					return nil
				}
			}
		}
	}
	return gateway.BadRequest("%s no longer lists the model %q; pick one it has", ref.Provider, ref.Model)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
