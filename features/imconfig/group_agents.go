package imconfig

import (
	"errors"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/features/im"
)

// Each edit replaces only the named group's rule. An empty object resets
// that group to inheritance. Never mutate a running gateway's map in place.
func (g *Gateway) patchChatAgents(patch map[string]im.GroupAgents) error {
	if len(patch) == 0 && len(g.ChatAgents) == 0 {
		return nil
	}
	known := func(chat string) bool {
		if g.Platform != "feishu" || g.ChatMode == "private" || chat == "" || strings.TrimSpace(chat) != chat {
			return false
		}
		if len(g.AllowChats) > 0 {
			return slices.Contains(g.AllowChats, chat)
		}
		_, listed := g.ChatUsers[chat]
		return chat == g.Channel || listed
	}
	next := make(map[string]im.GroupAgents)
	for chat, rule := range g.ChatAgents {
		if known(chat) {
			next[chat] = rule
		}
	}
	for chat, rule := range patch {
		if !known(chat) || g.BriefOnly {
			return errors.New("agent routing requires a configured Feishu or Lark conversation group")
		}
		if rule.DefaultAgent == nil && rule.Allowed == nil {
			delete(next, chat)
			continue
		}
		for _, id := range rule.Allowed {
			if id == "" || strings.TrimSpace(id) != id {
				return errors.New("invalid group agent ID")
			}
		}
		if id := rule.DefaultAgent; id != nil && *id != "" && (strings.TrimSpace(*id) != *id || !rule.Allows(*id)) {
			return errors.New("the default agent must be allowed in this group")
		}
		next[chat] = rule
	}
	g.ChatAgents = next
	return nil
}
