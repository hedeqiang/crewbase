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

// PersonalAudience binds a private input to its agent, team, project and
// authenticated principal. Never derive it from a display name or client JSON.
func (a *Agent) PersonalAudience(kind string, identity ...string) string {
	sp := a.Spec()
	if sp.Kind == KindChat || sp.Ephemeral || (kind != "desktop" && kind != "dm") || len(identity) == 0 {
		return ""
	}
	for _, p := range identity {
		if p == "" {
			return ""
		}
	}
	project := a.ProjectDir()
	// Primary memory belongs to its owner across project switches.
	if sp.Primary {
		project = ""
	}
	b, _ := json.Marshal([]any{sp.ID, sp.Created, sp.TeamID(), project})
	who, _ := json.Marshal(identity)
	return fmt.Sprintf("%s:%x:%x", kind, sha256.Sum256(b), sha256.Sum256(who))
}

// OwnsAudience also rejects queued inputs from before a move or recreation.
func (a *Agent) OwnsAudience(key, kind string) bool {
	prefix := a.PersonalAudience(kind, "_")
	if prefix == "" || len(key) != len(prefix) || key[:len(key)-64] != prefix[:len(prefix)-64] {
		return false
	}
	for _, c := range key[len(key)-64:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// VerificationScope binds a follow-up to the original workspace and
// participants. Do not store an absolute host path in a shared receipt.
func (a *Agent) VerificationScope(sid string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(a.reg.ConversationScope(a.ID(), sid)+"\x00"+a.Workspace())))
}
