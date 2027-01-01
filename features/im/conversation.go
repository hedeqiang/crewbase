package im

import (
	"fmt"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// A reply address is not a conversation. Only reuse a dedicated IM session
// owned by this agent in its current team. Old bindings pointed at the
// desktop conversation: keep their routing hints but never import that log.
func (g *Gateway) conversation(in Inbound, a *agent.Agent, listen bool) (*binding, error) {
	g.routeMu.Lock()
	defer g.routeMu.Unlock()
	st := kernel.Use[*session.Store](g.c, session.ServiceKey)
	sp := a.Spec()
	anchor := in.Thread
	if anchor == "" {
		anchor = in.MessageID
	}
	key := anchor
	if in.Private && in.Thread == "" {
		key = "dm:" + a.ID() + ":" + in.User.ID
	}
	if !listen {
		if b := g.lookupBinding(in, key); b != nil && b.agent == a.ID() {
			meta, err := st.Meta(b.session)
			if err == nil && !meta.Deleted && meta.Kind == "im" && meta.Team == sp.TeamID() && len(meta.Agents) == 1 && meta.Agents[0] == a.ID() {
				g.bind(b, in.Chat, in.MessageID)
				return b, nil
			}
		}
	}
	// A private reply can have a thread. The binding's dm flag only means
	// top-level DM reuse, so it cannot tell the UI which kind of chat this is.
	chatType := "group"
	if in.Private {
		chatType = "private"
	} else if g.provider == "discord" {
		// The Discord transport does not distinguish DMs from mentions.
		chatType = ""
	}
	ss, err := st.Create(session.Meta{
		Kind: "im", Agents: []string{a.ID()}, Title: fmt.Sprintf("%s · %s", g.platform(), sp.Name),
		Team: sp.TeamID(), Folder: sp.Folder, IMPlatform: g.platform(), IMChatType: chatType,
	})
	if err != nil {
		return nil, err
	}
	b := &binding{owner: g.owner(in), id: newToken(), agent: a.ID(), session: ss.ID(), chat: in.Chat, anchor: anchor, dm: in.Private && in.Thread == "", private: in.Private}
	if listen {
		b.listen = in.MessageID
		g.bind(b, in.Chat)
	} else {
		g.bind(b, in.Chat, key, anchor, in.MessageID)
	}
	return b, nil
}
