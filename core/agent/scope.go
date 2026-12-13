package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/hedeqiang/crewbase/kernel"
)

// ConversationScope binds delayed work to the conversation, its participants
// and their teams. A renamed session or reordered member list is still the
// same audience. Reusing an ID after deletion is not.
func (r *Registry) ConversationScope(actor, id string) string {
	m, err := r.sessions.Meta(id)
	if err != nil || m.Deleted || !slices.Contains(m.Agents, actor) {
		return ""
	}
	ids := slices.Clone(m.Agents)
	slices.Sort(ids)
	teams := slices.Clone(m.SourceTeams)
	slices.Sort(teams)
	scope := []any{actor, id, m.Created, m.Kind, m.Team, teams}
	for _, member := range ids {
		a, ok := r.Get(member)
		if !ok {
			return ""
		}
		sp := a.Spec()
		if (m.Kind == "channel" || m.Kind == "im") && sp.TeamID() != TeamOf(m.Team) {
			return ""
		}
		scope = append(scope, member, sp.Created, sp.TeamID(), sp.Owner)
	}
	b, err := json.Marshal(scope)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// PrivateContext also covers child sessions run by a named teammate.
func (r *Registry) PrivateContext(actor, id string) bool {
	for actor != "" {
		a, ok := r.Get(actor)
		if !ok {
			break
		}
		sp := a.Spec()
		if sp.Personal() {
			return true
		}
		if !sp.Ephemeral || sp.Parent == actor {
			break
		}
		actor = sp.Parent
	}
	for id != "" {
		m, err := r.sessions.Meta(id)
		if err != nil {
			break
		}
		if m.PrivateAgent != "" {
			return true
		}
		for _, aid := range m.Agents {
			if a, ok := r.Get(aid); ok && a.Spec().Personal() {
				return true
			}
		}
		if m.Parent == id {
			break
		}
		id = m.Parent
	}
	return false
}

// AssistantActive also guards queued work and approvals that outlive the
// device connection. A member cannot run before access services are ready.
func (a *Agent) AssistantActive() bool {
	sp := a.Spec()
	if sp.Kind != KindAssistant {
		return true
	}
	if access, ok := kernel.Lookup[interface{ AssistantActive(Spec) bool }](a.Ctx(), "access"); ok {
		return access.AssistantActive(sp)
	}
	return sp.Owner == "" && sp.TeamID() == DefaultTeam
}
