package im

import (
	"slices"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

// GroupAgents narrows the agents reachable through this bot. Missing
// default inherits the bot's default; an explicit "" requires a mention.
// A nil allowlist inherits team access, while [] deliberately denies all.
type GroupAgents struct {
	DefaultAgent *string  `json:"defaultAgent,omitempty"`
	Allowed      []string `json:"allowed"`
}

func (r GroupAgents) Allows(id string) bool {
	return r.Allowed == nil || slices.Contains(r.Allowed, id)
}

// Overrides and existing conversations refer to stable IDs. Never resolve
// a removed agent to a different agent with the same display name.
func (g *Gateway) chatAgentByID(chat, id string) (*agent.Agent, bool) {
	if id == "" || !g.cfg.ChatAgents[chat].Allows(id) {
		return nil, false
	}
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return nil, false
	}
	a, found := r.Get(id)
	if !found || !g.reachable(a) {
		return nil, false
	}
	return a, true
}

func (g *Gateway) chatDefaultAgent(chat string) (*agent.Agent, bool) {
	rule := g.cfg.ChatAgents[chat]
	if rule.DefaultAgent != nil {
		return g.chatAgentByID(chat, *rule.DefaultAgent)
	}
	a, ok := g.defaultAgent()
	if !ok || !rule.Allows(a.ID()) {
		return nil, false
	}
	return a, true
}
