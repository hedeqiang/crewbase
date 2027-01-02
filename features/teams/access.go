package teams

// Access: what the person behind a device may see and do (phase 2).
//
//   - The host's owner and admins see every team (they run the host).
//   - Other people see public teams and the teams they are in; a private
//     team is invisible to everyone else.
//   - Blank chats are personal: only the person who started one sees it.
//   - Acting (sending, approving, changing) in a team needs a lead or
//     member role in it, or host owner / admin. Team viewers only read.
//
// It is enforced in three places: the gateway guard (every route on one
// agent, session, channel, approval or team), the list endpoints (agents,
// sessions, channels, approvals, teams) and the event stream filter.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Who is a resolved person.
type Who struct {
	ID       string // "owner" for the host's owner, else the member id
	HostRole string // owner | admin | member | viewer
}

func (w Who) admin() bool { return w.HostRole == "owner" || w.HostRole == "admin" }

// people is the members service as access needs it.
type people interface {
	MemberIDOf(deviceID string) string
	HostRoleOf(deviceID string) string
}

// WhoIs resolves a device ("" = the local desktop token, the owner).
func (s *Service) WhoIs(deviceID string) Who {
	if deviceID == "" {
		return Who{ID: "owner", HostRole: "owner"}
	}
	p, ok := kernel.Lookup[people](s.c, "members")
	if !ok {
		return Who{ID: "owner", HostRole: "owner"}
	}
	id := p.MemberIDOf(deviceID)
	if id == "" {
		return Who{ID: "owner", HostRole: "owner"} // a device paired by the owner
	}
	return Who{ID: id, HostRole: p.HostRoleOf(deviceID)}
}

// RoleIn is w's role in a team ("" = not a member).
func (s *Service) RoleIn(w Who, team string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.items[agent.TeamOf(team)]
	if !ok {
		return ""
	}
	for _, p := range t.People {
		if p.ID == w.ID {
			return p.Role
		}
	}
	return ""
}

// TeamVisible reports whether w sees the team.
func (s *Service) TeamVisible(w Who, team string) bool {
	if w.admin() {
		return true
	}
	team = agent.TeamOf(team)
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.items[team]
	if !ok {
		return false
	}
	if t.Visibility == Public {
		return true
	}
	for _, p := range t.People {
		if p.ID == w.ID {
			return true
		}
	}
	return false
}

// CanAct reports whether w may send, approve and change things in team.
func (s *Service) CanAct(w Who, team string) bool {
	if w.admin() {
		return true
	}
	r := s.RoleIn(w, team)
	return r == RoleLead || r == RoleMember
}

// CanManage reports whether w may change the team itself.
func (s *Service) CanManage(w Who, team string) bool {
	return w.admin() || s.RoleIn(w, team) == RoleLead
}

// AgentVisible reports whether w sees agent a.
func (s *Service) AgentVisible(w Who, a *agent.Agent) bool {
	return s.agentVisibleDepth(w, a, 0)
}

func (s *Service) agentVisibleDepth(w Who, a *agent.Agent, depth int) bool {
	if depth > 16 {
		return false
	}
	sp := a.Spec()
	if sp.Primary || sp.Kind == agent.KindChat {
		owner := sp.Owner
		if owner == "" {
			owner = "owner"
		}
		return owner == w.ID
	}
	if sp.Ephemeral && sp.Parent != "" {
		if p, ok := s.agents.Get(sp.Parent); ok {
			return s.agentVisibleDepth(w, p, depth+1)
		}
		// Parent agent was deleted: fail closed to host admins rather than
		// falling back to a public default team.
		return w.admin()
	}
	return s.TeamVisible(w, sp.TeamID())
}

// agentAct reports whether w may act on agent a.
func (s *Service) agentAct(w Who, a *agent.Agent) bool {
	return s.agentActDepth(w, a, 0)
}

func (s *Service) agentActDepth(w Who, a *agent.Agent, depth int) bool {
	if depth > 16 {
		return false
	}
	sp := a.Spec()
	if sp.Primary || sp.Kind == agent.KindChat {
		return s.AgentVisible(w, a)
	}
	if sp.Ephemeral && sp.Parent != "" {
		p, ok := s.agents.Get(sp.Parent)
		if !ok {
			return w.admin()
		}
		if !s.agentActDepth(w, p, depth+1) {
			return false
		}
		psp := p.Spec()
		if psp.Primary || psp.Kind == agent.KindChat {
			return true
		}
	}
	return s.CanAct(w, sp.TeamID())
}

// SessionVisible reports whether w sees a session.
func (s *Service) SessionVisible(w Who, id string) bool {
	// meta only: checking every session of a list must not load them all
	m, err := s.agents.Sessions().Meta(id)
	if err != nil {
		return false
	}
	for _, team := range m.SourceTeams {
		if !s.TeamVisible(w, team) {
			return false
		}
	}
	child := m.Kind == "subagent" && m.Parent != "" && m.Parent != id
	if child && !s.SessionVisible(w, m.Parent) {
		return false
	}
	if m.Kind == "channel" {
		return s.TeamVisible(w, m.Team)
	}
	// Moving an agent must not move its old IM transcripts into the new
	// team's search results. Also keep the agent check below (e.g. primary).
	if m.Kind == "im" && !s.TeamVisible(w, m.Team) {
		return false
	}
	if m.Kind == "workflow" && len(m.Agents) > 0 {
		return s.allAgents(w, m.Agents, false)
	}
	for _, x := range m.Agents {
		if a, ok := s.agents.Get(x); ok {
			return s.AgentVisible(w, a)
		}
	}
	if child {
		return true
	} // parent visibility was already checked
	if m.Parent != "" && m.Parent != id {
		return s.SessionVisible(w, m.Parent)
	}
	// a session nobody owns any more (deleted agent): admins only
	return w.admin()
}

func (s *Service) sessionAct(w Who, id string) bool {
	return s.sessionActDepth(w, id, 0)
}

func (s *Service) sessionActDepth(w Who, id string, depth int) bool {
	if depth > 16 {
		return false
	}
	ss, err := s.agents.Sessions().Get(id)
	if err != nil {
		return false
	}
	m := ss.Meta()
	if m.Deleted {
		return false
	}
	for _, team := range m.SourceTeams {
		if !s.CanAct(w, team) {
			return false
		}
	}
	child := m.Kind == "subagent" && m.Parent != "" && m.Parent != id
	if child && !s.sessionActDepth(w, m.Parent, depth+1) {
		return false
	}
	if m.Kind == "workflow" && len(m.Agents) > 0 {
		return s.allAgents(w, m.Agents, true)
	}
	if m.Kind == "channel" {
		return s.CanAct(w, m.Team)
	}
	if m.Kind == "im" && !s.CanAct(w, m.Team) {
		return false
	}
	for _, x := range m.Agents {
		if a, ok := s.agents.Get(x); ok {
			return s.agentAct(w, a)
		}
	}
	if child {
		return true
	}
	if m.Parent != "" && m.Parent != id {
		return s.sessionActDepth(w, m.Parent, depth+1)
	}
	return w.admin()
}

var (
	errHidden = gateway.NotFound() // invisible things do not exist
	errRead   = &gateway.Error{Status: 403, Code: "forbidden", Message: "你在这个团队里只能查看，不能操作；请团队负责人把你的角色改为成员"}
)

// guard is the gateway guard.
func (s *Service) guard(r *gateway.Request, route string) error {
	w := s.WhoIs(r.DeviceID)
	if w.HostRole == "owner" {
		// the owner reaches everything except other people's chats
		switch {
		case strings.HasPrefix(route, "/api/agents/{id}"):
			if a, ok := s.agents.Get(r.Params["id"]); ok && !s.AgentVisible(w, a) {
				return errHidden
			}
		case strings.HasPrefix(route, "/api/sessions/{id}"), strings.HasPrefix(route, "/api/channels/{id}"):
			id := r.Params["id"]
			if _, err := s.agents.Sessions().Meta(id); err == nil && !s.SessionVisible(w, id) {
				return errHidden
			}
		case strings.HasPrefix(route, "/api/approvals/{"):
			if in, ok := kernel.Lookup[*approval.Inbox](s.c, approval.InboxKey); ok {
				for _, p := range in.Pending() {
					if p.CallID != r.Params["callId"] {
						continue
					}
					if !s.SessionVisible(w, p.Session) {
						return errHidden
					}
				}
			}
		case route == "/api/teams/{id}/agents" && r.HTTP.Method != "GET":
			var b struct {
				Agent string `json:"agent"`
			}
			_ = json.Unmarshal(r.Body, &b)
			if a, ok := s.agents.Get(b.Agent); ok && !s.AgentVisible(w, a) {
				return errHidden
			}
		case route == "/api/channels" && r.HTTP.Method != "GET":
			var b struct {
				Members []string `json:"members"`
			}
			_ = json.Unmarshal(r.Body, &b)
			for _, id := range b.Members {
				if a, ok := s.agents.Get(id); ok && !s.AgentVisible(w, a) {
					return errHidden
				}
			}
		}
		return nil
	}
	write := r.HTTP.Method != "GET"
	switch {
	case strings.HasPrefix(route, "/api/agents/{id}"):
		a, ok := s.agents.Get(r.Params["id"])
		if !ok {
			return nil // the handler answers 404
		}
		if !s.AgentVisible(w, a) {
			return errHidden
		}
		if write && !s.agentAct(w, a) {
			return errRead
		}
	case strings.HasPrefix(route, "/api/sessions/{id}"), strings.HasPrefix(route, "/api/channels/{id}"):
		id := r.Params["id"]
		if _, err := s.agents.Sessions().Meta(id); err != nil {
			return nil
		}
		if !s.SessionVisible(w, id) {
			return errHidden
		}
		if write && !s.sessionAct(w, id) {
			return errRead
		}
	case strings.HasPrefix(route, "/api/approvals/{"):
		if in, ok := kernel.Lookup[*approval.Inbox](s.c, approval.InboxKey); ok {
			for _, p := range in.Pending() {
				if p.CallID != r.Params["callId"] {
					continue
				}
				if !s.SessionVisible(w, p.Session) {
					return errHidden
				}
				if write && !s.sessionAct(w, p.Session) {
					return errRead
				}
			}
		}
	case strings.HasPrefix(route, "/api/webhooks") && !strings.HasPrefix(route, "/api/webhooks/ingest/"):
		// a team's webhooks (?team=); the settings are the host's
		team := r.HTTP.URL.Query().Get("team")
		if route == "/api/webhooks/settings" {
			if write && !w.admin() {
				return &gateway.Error{Status: 403, Code: "forbidden", Message: "只有所有者或管理员能修改 Webhook 设置"}
			}
			break
		}
		if !s.TeamVisible(w, team) {
			return errHidden
		}
		if write && !s.CanAct(w, team) {
			return errRead
		}
	case strings.HasPrefix(route, "/api/library"):
		// the 文档库 of the team in ?team=
		team := r.HTTP.URL.Query().Get("team")
		if !s.TeamVisible(w, team) {
			return errHidden
		}
		if write && !s.CanAct(w, team) {
			return errRead
		}
	case strings.HasPrefix(route, "/api/teams/{id}"):
		id := r.Params["id"]
		if !s.TeamVisible(w, id) {
			return errHidden
		}
		if write && !strings.HasSuffix(route, "/join") && !s.CanManage(w, id) {
			return &gateway.Error{Status: 403, Code: "forbidden", Message: "只有团队负责人或管理员能修改这个团队"}
		}
		if route == "/api/teams/{id}/agents" && write {
			var b struct {
				Agent string `json:"agent"`
			}
			_ = json.Unmarshal(r.Body, &b)
			if a, ok := s.agents.Get(b.Agent); ok {
				if !s.AgentVisible(w, a) {
					return errHidden
				}
				if !s.agentAct(w, a) {
					return errRead
				}
			}
		}
	case route == "/api/agents" && write:
		var b struct {
			Kind string `json:"kind"`
			Team string `json:"team"`
		}
		_ = json.Unmarshal(r.Body, &b)
		if b.Kind != agent.KindChat && !s.CanAct(w, b.Team) {
			return &gateway.Error{Status: 403, Code: "forbidden", Message: "你不能在这个团队里新建 Agent"}
		}
	case route == "/api/channels" && write:
		var b struct {
			Members []string `json:"members"`
		}
		_ = json.Unmarshal(r.Body, &b)
		for _, id := range b.Members {
			if a, ok := s.agents.Get(id); ok {
				if !s.AgentVisible(w, a) {
					return errHidden
				}
				if !s.agentAct(w, a) {
					return errRead
				}
			}
		}
	}
	return nil
}

// eventVisible is the event stream filter. The hub reads the routing
// keys of an event once (e.Keys); this runs per subscriber, on every
// streamed token, so an event that names nothing is let through without
// resolving who the subscriber is.
func (s *Service) eventVisible(deviceID string, e *gateway.Event) bool {
	adminOnly := e.Type == "devices.changed" || e.Type == "members.changed" || e.Type == "computer.state" || e.Type == "mcp" || strings.HasPrefix(e.Type, "mcp.")
	scopedType := e.Type == "agent.updated" || e.Type == "agent.deleted" ||
		e.Type == "achievement.unlocked" || e.Type == "git.changed"
	k := e.Keys
	if !adminOnly && !scopedType && !e.Malformed && k.Team == "" && k.Agent == "" && k.Session == "" &&
		k.Channel == "" && k.Root == "" {
		return true
	}
	w := s.WhoIs(deviceID)
	if adminOnly || e.Malformed {
		// fail closed: an event whose scope cannot be read is admins' only
		return w.admin()
	}
	if k.Team != "" && !s.TeamVisible(w, k.Team) {
		return false
	}
	if k.Agent != "" {
		if s.agents == nil {
			if !w.admin() {
				return false
			}
		} else if a, ok := s.agents.Get(k.Agent); !ok {
			// unknown or deleted agent: fail closed (admins only)
			if !w.admin() {
				return false
			}
		} else if !s.AgentVisible(w, a) {
			return false
		}
	}
	if e.Type == "agent.updated" {
		if k.ID == "" || s.agents == nil {
			if !w.admin() {
				return false
			}
		} else if a, ok := s.agents.Get(k.ID); !ok {
			if !w.admin() {
				return false
			}
		} else if !s.AgentVisible(w, a) {
			return false
		}
	}
	if e.Type == "agent.deleted" {
		if k.ID != "" && s.agents != nil {
			if a, ok := s.agents.Get(k.ID); ok {
				if !s.AgentVisible(w, a) {
					return false
				}
				goto checkSessions
			}
		}
		if owner := eventOwner(e); owner != "" {
			if w.ID != owner {
				return false
			}
		} else if k.Team == "" {
			// deleted agent without scope metadata: fail closed (admins only)
			if !w.admin() {
				return false
			}
		}
	}
	if e.Type == "achievement.unlocked" && k.Agent == "" && k.Team == "" {
		if !w.admin() {
			return false
		}
	}
	if e.Type == "git.changed" && k.Agent == "" && k.Session == "" && k.Team == "" {
		if !w.admin() {
			return false
		}
	}
checkSessions:
	for _, id := range [...]string{k.Session, k.Channel, k.Root} {
		if id == "" {
			continue
		}
		if s.agents == nil || s.agents.Sessions() == nil {
			if !w.admin() {
				return false
			}
			continue
		}
		if _, err := s.agents.Sessions().Meta(id); err != nil {
			// unknown or deleted session: fail closed (admins only)
			if !w.admin() {
				return false
			}
			continue
		}
		if !s.SessionVisible(w, id) {
			return false
		}
	}
	return true
}

func eventOwner(e *gateway.Event) string {
	switch d := e.Data.(type) {
	case map[string]string:
		return d["owner"]
	case map[string]any:
		v, _ := d["owner"].(string)
		return v
	}
	return ""
}

// Visible is what the list endpoints use (the `access` service).
type Visible struct{ s *Service }

// Agent reports whether the person behind deviceID sees agent a.
func (v Visible) Agent(deviceID string, a *agent.Agent) bool {
	return v.s.AgentVisible(v.s.WhoIs(deviceID), a)
}

// Session reports whether the person behind deviceID sees a session.
func (v Visible) Session(deviceID, id string) bool {
	return v.s.SessionVisible(v.s.WhoIs(deviceID), id)
}

// SessionAccess also checks write access to all source teams when acting.
func (v Visible) SessionAccess(deviceID, id string, act bool) bool {
	w := v.s.WhoIs(deviceID)
	return v.s.SessionVisible(w, id) && (!act || v.s.sessionAct(w, id))
}

// Team checks original sources independently of where an agent works today.
func (v Visible) Team(deviceID, team string, act bool) bool {
	w := v.s.WhoIs(deviceID)
	return v.s.TeamVisible(w, team) && (!act || v.s.CanAct(w, team))
}

// Admin reports whether the person behind deviceID is the host owner or an admin.
func (v Visible) Admin(deviceID string) bool {
	return v.s.WhoIs(deviceID).admin()
}

// Agents reports whether the person behind deviceID may see (act=false)
// or work with (act=true) every agent of ids: what routines and workflows
// need, since they run those agents. Unknown ids count as unreachable
// for anyone but the owner (an item naming a deleted agent is theirs to
// clean up).
func (v Visible) Agents(deviceID string, ids []string, act bool) bool {
	return v.s.allAgents(v.s.WhoIs(deviceID), ids, act)
}
func (s *Service) allAgents(w Who, ids []string, act bool) bool {
	for _, id := range ids {
		a, ok := s.agents.Get(id)
		if !ok {
			if w.HostRole == "owner" {
				continue
			}
			return false
		}
		if !s.AgentVisible(w, a) || (act && !s.agentAct(w, a)) {
			return false
		}
	}
	return true
}

// ChatOwner is who owns a chat started from deviceID ("" = the host owner).
func (v Visible) ChatOwner(deviceID string) string {
	if w := v.s.WhoIs(deviceID); w.ID != "owner" {
		return w.ID
	}
	return ""
}

// AccessKey is the service key of Visible.
const AccessKey = "access"

func (w Who) String() string { return fmt.Sprintf("%s(%s)", w.ID, w.HostRole) }
