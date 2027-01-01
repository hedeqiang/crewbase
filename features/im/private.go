package im

import (
	"context"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

// Managed Feishu DMs are an owner-only route. Neither allowUsers nor a group
// membership is a substitute for the desktop-issued, bot-specific grant.
func (g *Gateway) privateEnabled() bool {
	return g.provider == "feishu" && (g.cfg.ChatMode == "private" || g.cfg.ChatMode == "both") &&
		g.cfg.PrivateScope != "" && !g.cfg.BriefOnly && g.cfg.RelayReplies
}

func (g *Gateway) privateContact() (chat, user string) {
	if g.privateEnabled() {
		if p, ok := kernel.Lookup[interface {
			PrivateContact(string, string) (string, string, string, time.Time)
		}](g.c, "primary"); ok {
			chat, user, _, _ = p.PrivateContact(g.name, g.cfg.PrivateScope)
			return chat, user
		}
	}
	return "", ""
}

// PairingScope is called by the desktop before issuing a code. A new bot
// reusing an old gateway name must not be able to redeem the old bot's code.
func (g *Gateway) PairingScope() (string, bool) {
	if !g.Status().Connected || !g.cfg.RelayReplies || g.cfg.BriefOnly || g.c.Context().Err() != nil {
		return "", false
	}
	if p, ok := kernel.Lookup[interface{ Assistant() *agent.Agent }](g.c, "primary"); !ok || p.Assistant() == nil {
		return "", false
	}
	if g.privateEnabled() {
		chat, _ := g.privateContact()
		return g.cfg.PrivateScope, chat == ""
	}
	return "", g.cfg.ChatMode == "" && len(g.cfg.AllowUsers) > 0
}

func (g *Gateway) dmKey(a *agent.Agent, chat, user string) string {
	if g.privateEnabled() {
		return a.PersonalAudience("dm", g.name, chat, user, g.cfg.PrivateScope)
	}
	return a.PersonalAudience("dm", g.name, chat, user)
}

func (g *Gateway) linkedAssistant(chat, user string) *agent.Agent {
	if !g.cfg.RelayReplies || g.cfg.BriefOnly || g.cfg.ChatMode == "groups" {
		return nil
	}
	p, ok := kernel.Lookup[interface {
		Assistant() *agent.Agent
		Linked(string) bool
	}](g.c, "primary")
	if !ok {
		return nil
	}
	a := p.Assistant()
	if a == nil || (!g.privateEnabled() && g.cfg.Team != "" && a.Spec().TeamID() != agent.TeamOf(g.cfg.Team)) ||
		!p.Linked(g.dmKey(a, chat, user)) {
		return nil
	}
	return a
}

// Reserve the command before mention parsing, listening, default-agent
// fallback or queueing. A malformed or misdirected code is never model input.
func (g *Gateway) handlePair(ctx context.Context, in Inbound) bool {
	words := strings.Fields(in.Text)
	for i, word := range words {
		if !strings.EqualFold(word, "/pair") && !strings.HasPrefix(strings.ToLower(word), "/pair@") {
			continue
		}
		if i != 0 || !in.Private || !in.Direct || in.User.ID == "" || !g.cfg.RelayReplies || g.cfg.BriefOnly ||
			g.cfg.ChatMode == "groups" || len(in.Attachments) != 0 {
			return true
		}
		if !g.claimMessage(in) {
			return true
		}
		defer g.releaseMessage(in)
		code := ""
		if len(words) == 2 {
			code = words[1]
		}
		paired := false
		if g.privateEnabled() {
			p, ok := kernel.Lookup[interface {
				PairPrivate(string, string, string, string, string) bool
			}](g.c, "primary")
			if !ok || g.allowsGroup(in.Chat) {
				return true
			}
			if linked, _ := g.privateContact(); linked != "" {
				return true
			}
			paired = p.PairPrivate(g.name, g.cfg.PrivateScope, in.Chat, in.User.ID, code)
		} else {
			if g.cfg.ChatMode != "" || !g.allowsGroup(in.Chat) || !g.member(in.Chat, in.User.ID) {
				return true
			}
			p, ok := kernel.Lookup[interface {
				Assistant() *agent.Agent
				Pair(string, string, string) bool
			}](g.c, "primary")
			if !ok || p.Assistant() == nil || g.cfg.Team != "" && p.Assistant().Spec().TeamID() != agent.TeamOf(g.cfg.Team) {
				return true
			}
			paired = p.Pair(g.dmKey(p.Assistant(), in.Chat, in.User.ID), g.name, code)
		}
		reply := Message{Chat: in.Chat, Thread: in.Thread, ReplyTo: in.MessageID, Private: in.Private, Body: "配对码无效或已过期，请在桌面确认机器人并重新生成。"}
		if paired {
			reply.Body = "已连接主助理。此私聊将使用主人的个人记忆，可在桌面解除连接。"
		}
		if !paired && g.privateEnabled() {
			// Before enrollment only this fixed, rate-limited reply is safe.
			if in.MessageID != "" && g.limiter.Wait(ctx) == nil && g.c.Context().Err() == nil {
				_, _ = g.t.Post(ctx, reply)
			}
		} else {
			g.postLog(ctx, reply)
		}
		return true
	}
	return false
}
