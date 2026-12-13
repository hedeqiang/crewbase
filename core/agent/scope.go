package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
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
