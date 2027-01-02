package im

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/kernel"
)

// Restricted Feishu groups require all three explicit allowlists. This never
// authorizes the owner's DM audience or enables gateway approvals.
func (g *Gateway) primaryChat(chat string) bool {
	return g.provider == "feishu" && g.cfg.BriefOnly && g.cfg.RelayReplies && g.cfg.DefaultAgent != "" && g.cfg.ChatAgents[chat].Allows(g.cfg.DefaultAgent) &&
		chat != "" && slices.Contains(g.cfg.PrimaryGroups, chat) && slices.Contains(g.cfg.AllowChats, chat) &&
		len(g.cfg.ChatUsers[chat]) > 0 && len(g.cfg.AllowUsers) > 0
}

func (g *Gateway) primaryGroup(chat, sender string) bool {
	return g.primaryChat(chat) && g.member(chat, sender)
}

// PrimaryGroupWorker revalidates queued inputs and restricts named delegation
// to this gateway's data agent. No desktop grants apply.
func (g *Gateway) PrimaryGroupWorker(in agent.Input) (string, bool) {
	if in.Personal != "" || in.Mode != agent.ModeReadOnly {
		return "", false
	}
	b := g.authorizedBinding(in)
	if b == nil || !g.primaryGroup(b.chat, in.SenderID) {
		return "", false
	}
	return g.cfg.DefaultAgent, true
}

func (g *Gateway) member(chat, user string) bool {
	if g.cfg.ChatMode != "" && !g.allowsGroup(chat) {
		dm, owner := g.privateContact()
		return chat != "" && chat == dm && user != "" && user == owner
	}
	return g.Allowed(user) && (len(g.cfg.ChatUsers) == 0 || slices.Contains(g.cfg.ChatUsers[chat], user))
}

// reachable: agents a chat may address — not personal chats, and only the
// bound team's when there is one.
func (g *Gateway) reachable(a *agent.Agent) bool {
	sp := a.Spec()
	if sp.Primary || sp.Kind == agent.KindChat || sp.Ephemeral {
		return false
	}
	return g.cfg.Team == "" || sp.TeamID() == agent.TeamOf(g.cfg.Team)
}

func (g *Gateway) findAgent(name string) (*agent.Agent, bool) {
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return nil, false
	}
	if a, ok := r.Get(name); ok && g.reachable(a) {
		return a, true
	}
	if a, ok := r.Get(agent.Slug(name)); ok && g.reachable(a) {
		return a, true
	}
	for _, a := range r.List() {
		if strings.EqualFold(a.Spec().Name, name) && g.reachable(a) {
			return a, true
		}
	}
	return nil, false
}

// ParseMention splits "@kai do this" into ("kai", "do this").
func ParseMention(text string) (name, rest string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") || len(text) < 2 {
		return "", "", false
	}
	name, rest, _ = strings.Cut(text[1:], " ")
	if i := strings.IndexAny(name, "\n\t"); i >= 0 {
		rest = name[i+1:] + " " + rest
		name = name[:i]
	}
	name = strings.TrimRight(name, ":：,，")
	return name, strings.TrimSpace(rest), name != ""
}

// DispatchMessage acknowledges the transport promptly while keeping the
// handler bound to this gateway through reconnects and configuration reloads.
func (g *Gateway) DispatchMessage(ev Events, in Inbound) {
	g.c.Go(func(ctx context.Context) { ev.Message(ctx, in) })
}

// Message implements Events.
func (g *Gateway) Message(ctx context.Context, in Inbound) {
	if g.c.Context().Err() != nil || in.Chat == "" || g.handlePair(ctx, in) {
		return
	}
	ownerDM := in.Private && g.cfg.ChatMode != ""
	if ownerDM {
		dm, owner := g.privateContact()
		if dm != in.Chat || owner != in.User.ID || owner == "" {
			return
		}
	} else if !g.allowsGroup(in.Chat) {
		return
	}
	if len(g.cfg.ChatUsers) > 0 && !g.member(in.Chat, in.User.ID) {
		return
	}
	groupPrimary := false
	if g.cfg.BriefOnly {
		_, _, command := briefCommand(in.Text)
		groupPrimary = !command && g.primaryGroup(in.Chat, in.User.ID)
		addressedBrief := in.Direct || (in.Thread != "" && g.lookupBinding(in, in.Thread) != nil)
		if g.provider != "feishu" || (!command && !groupPrimary) || !addressedBrief || in.Private || len(in.Attachments) > 0 || !g.member(in.Chat, in.User.ID) || (groupPrimary && strings.HasPrefix(strings.TrimSpace(in.Text), "/")) {
			return
		}
	}
	if !g.claimMessage(in) {
		return
	}
	defer g.releaseMessage(in)
	group := g.provider == "feishu" && !in.Private && !g.cfg.BriefOnly
	parse := ParseMention
	if group && in.Direct {
		parse = g.groupMention
	}
	name, rest, mention := parse(in.Text)
	var target *agent.Agent
	var b *binding
	if ownerDM {
		target = g.linkedAssistant(in.Chat, in.User.ID)
		if target == nil {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if groupPrimary {
		p, ok := kernel.Lookup[interface{ Assistant() *agent.Agent }](g.c, "primary")
		if !ok {
			return
		}
		target = p.Assistant()
		if target == nil || g.cfg.Team != "" && agent.TeamOf(g.cfg.Team) != target.Spec().TeamID() {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if g.cfg.BriefOnly {
		// Always route a brief to the designated data agent, even in a primary thread.
		var ok bool
		target, ok = g.defaultAgent()
		if !ok || !g.cfg.ChatAgents[in.Chat].Allows(target.ID()) {
			return
		}
		rest = strings.TrimSpace(in.Text)
	} else if mention {
		target, _ = g.findAgent(name)
		if target != nil && !g.cfg.ChatAgents[in.Chat].Allows(target.ID()) {
			target = nil
		}
	}
	// A blocked mention must not silently run on the thread's previous agent.
	_, scoped := g.cfg.ChatAgents[in.Chat]
	blockedMention := target == nil && mention && (scoped || group)
	if target == nil && !blockedMention {
		b = g.lookupBinding(in, in.Thread)
	}
	addressed := in.Direct || target != nil || b != nil
	if !addressed {
		if !blockedMention {
			g.listen(in)
		}
		return
	}
	if !g.member(in.Chat, in.User.ID) {
		g.refuse(ctx, in)
		return
	}
	reply := Message{Chat: in.Chat, Thread: in.Thread, ReplyTo: in.MessageID, Private: in.Private}
	if reply.Thread == "" {
		reply.Thread = in.MessageID
	}
	// Legacy allowlisted chats also support a paired primary alongside
	// ordinary agents. A managed private chat always routes to the owner.
	if in.Private && !ownerDM && in.User.ID != "" {
		if a := g.linkedAssistant(in.Chat, in.User.ID); a != nil &&
			(target == nil && b == nil && !mention || b != nil && b.agent == a.ID() || mention && (name == a.ID() || name == a.Spec().Name)) {
			target = a
			if !mention {
				rest = strings.TrimSpace(in.Text)
			}
		}
	}
	// Never let the classifier override an explicit address or a known thread.
	if target == nil && b == nil && !mention {
		d, ok := g.routeQuestion(ctx, in)
		if ctx.Err() != nil || g.c.Context().Err() != nil {
			return
		}
		if ok {
			rest = strings.TrimSpace(in.Text)
			if rest == "" && len(in.Attachments) == 0 {
				return
			}
			target = d
		}
	}
	switch {
	case target != nil:
		if rest == "" && len(in.Attachments) == 0 {
			reply.Body = "要对 " + target.Spec().Name + " 说什么？用法：@" + target.ID() + " 你的消息"
			g.postLog(ctx, reply)
			return
		}
	case b != nil:
		target, _ = g.chatAgentByID(in.Chat, b.agent)
		if target == nil && (scoped || group) {
			reply.Body = "原助手已不可用，请重新点名。" + g.agentHelp(in.Chat)
			g.postLog(ctx, reply)
			return
		}
		if rest == "" {
			rest = strings.TrimSpace(in.Text)
		}
	default:
		help := g.agentHelp(in.Chat)
		switch {
		case (scoped || group) && help == "":
			reply.Body = "本群暂无可用助手，请联系管理员。"
		case scoped && mention:
			reply.Body = "本群无法使用该助手。" + help
		case mention:
			reply.Body = "找不到 Agent「" + name + "」。" + help
		case group:
			reply.Body = "请用「助手ID：问题」或「@助手ID 问题」指定助手。" + help
		default:
			reply.Body = "用「@agent 消息」把消息发给某个 Agent。" + help
		}
		g.postLog(ctx, reply)
		return
	}
	a := target
	if a == nil || (rest == "" && len(in.Attachments) == 0) {
		return
	}
	var personal string
	if in.Private && in.User.ID != "" && !g.cfg.BriefOnly {
		personal = g.dmKey(a, in.Chat, in.User.ID)
		if personal != "" && (rest == "/memory" || strings.HasPrefix(rest, "/memory ")) {
			if svc, ok := kernel.Lookup[interface {
				DirectCommand(*agent.Agent, string, string) string
			}](g.c, agentloop.PrivateContextKey); ok {
				if a.Spec().Primary {
					personal = a.PersonalAudience("desktop", "owner")
				}
				reply.Body = svc.DirectCommand(a, personal, rest)
				g.postLog(ctx, reply)
				return
			}
		}
	}
	b, err := g.conversation(in, a, false)
	if err != nil {
		g.log.Warn("im conversation failed", "err", err)
		reply.Body = "没能创建会话，请稍后再试。"
		g.postLog(ctx, reply)
		return
	}
	if metric, question, ok := briefCommand(rest); ok && g.provider == "feishu" {
		if err := g.reserveBrief(b, in.MessageID); err != nil {
			g.log.Warn("brief receipt unavailable", "err", err)
			return
		}
		g.startBrief(in, a, b, brief.Scope{Target: brief.Target{Metric: metric, Gateway: g.name, Chat: b.chat}, Agent: a.ID()}, question)
		return
	}
	if g.cfg.BriefOnly && !groupPrimary {
		return
	}
	var llmAtts []llm.Attachment
	if len(in.Attachments) > 0 {
		llmAtts = g.saveInboundAttachments(ctx, a, in)
		if rest == "" {
			if len(llmAtts) > 0 {
				rest = "请查看附件并处理。"
			} else {
				reply.Body = "收到附件但下载失败，请稍后重试。"
				g.postLog(ctx, reply)
				return
			}
		}
	}
	from := in.User.display()
	id := session.NewID("in")
	streaming := !a.Spec().Primary && g.cfg.RelayReplies && g.supportsStreaming()
	reply.Thread = b.threadFor(in.MessageID)
	ack := func() {
		g.react(in.MessageID, ReactionWorking)
		// Feishu acknowledges the original message with a reaction. Keep
		// the desktop-only notice when no answer will follow in the chat.
		if streaming {
			reply.Agent = a.Spec().Name
			reply.Body = "思考中…"
			reply.Footer = "生成中"
		} else if g.provider == "feishu" && g.cfg.RelayReplies {
			return
		} else {
			reply.Body = "已转给 " + a.Spec().Name
			if !g.cfg.RelayReplies {
				reply.Body += "（回复请在桌面查看）"
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if ref, err := g.Post(cctx, reply); err == nil {
			g.bind(b, in.Chat, ref.ID, ref.Thread)
			if streaming {
				g.registerStreamCard(id, b, a.Spec().Name, ref, reply.Thread)
			}
		}
	}
	input := agent.Input{ID: id, Personal: personal, Session: b.session, Text: rest, From: from, SenderID: in.User.ID, Attachments: llmAtts, Tag: g.tag(b.id, in.MessageID)}
	if groupPrimary {
		input.Mode = agent.ModeReadOnly
	}
	if err := g.enqueue(a, b, in.MessageID, input, ack); err != nil {
		g.dropStreamCard(id)
		g.log.Warn("im enqueue failed", "agent", b.agent, "err", err.Error())
		reply.Body = "没能把消息交给 " + a.Spec().Name + "，请稍后再试。"
		reply.Footer = ""
		g.postLog(ctx, reply)
		return
	}
}

// defaultAgent is the gateway's default agent, when it exists and may be
// reached from this chat.
func (g *Gateway) defaultAgent() (*agent.Agent, bool) {
	if g.cfg.DefaultAgent == "" {
		return nil, false
	}
	return g.findAgent(g.cfg.DefaultAgent)
}

func (g *Gateway) agentHelp(chat string) string {
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return ""
	}
	var ids []string
	for _, a := range r.List() {
		if g.reachable(a) && g.cfg.ChatAgents[chat].Allows(a.ID()) {
			ids = append(ids, "@"+a.ID())
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return "可用：" + strings.Join(ids, " ")
}

func (g *Gateway) postLog(ctx context.Context, m Message) {
	if _, err := g.Post(ctx, m); err != nil && ctx.Err() == nil {
		g.log.Debug("im reply", "err", err.Error())
	}
}

// refuse answers a non-allowed user politely, at most every 10 minutes.
func (g *Gateway) refuse(ctx context.Context, in Inbound) {
	g.log.Info("im message from non-allowed user ignored", "user", in.User.ID)
	g.mu.Lock()
	last, seen := g.refused[in.User.ID]
	if seen && g.now().Sub(last) < 10*time.Minute {
		g.mu.Unlock()
		return
	}
	g.refused[in.User.ID] = g.now()
	g.mu.Unlock()
	th := in.Thread
	if th == "" {
		th = in.MessageID
	}
	g.postLog(ctx, Message{Chat: in.Chat, Thread: th, ReplyTo: in.MessageID, Private: in.Private,
		Body: "抱歉，你还没有被授权使用这个 Crewbase 机器人。请让管理员把你的用户 ID（" + in.User.ID + "）加到 allowUsers。"})
}

func (g *Gateway) tag(bindingID, msgID string) string {
	return "im:" + g.name + ":" + bindingID + ":" + msgID
}

func (g *Gateway) onTurnEnded(e agentloop.TurnEndEvent) {
	rest, ok := strings.CutPrefix(e.Input.Tag, "im:"+g.name+":")
	if !ok {
		return
	}
	if bid, _, ok := strings.Cut(rest, ":"); ok {
		g.settle(bid, e.Input.ID)
	}
	if !g.cfg.RelayReplies {
		return
	}
	sc := g.takeStreamCard(e.Input.ID, e.Agent, e.Session)
	g.forgetChatInput(e.Input.ID)
	_, msgID, _ := strings.Cut(rest, ":")
	finishCardAsync := func(chat, body string) {
		if sc == nil {
			return
		}
		sc.mu.Lock()
		b := sc.binding
		thread := sc.thread
		agentName := sc.agentName
		if chat == "" && b != nil {
			chat = b.chat
		}
		private := b != nil && b.private
		sc.mu.Unlock()
		g.c.Go(func(ctx context.Context) {
			fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			_ = g.finishCard(fctx, sc, Message{
				Chat:    chat,
				Thread:  thread,
				Private: private,
				Agent:   agentName,
				Body:    body,
			})
		})
	}
	b := g.authorizedBinding(e.Input)
	if b == nil || b.agent != e.Agent || b.session != e.Session {
		finishCardAsync("", "本次会话已中断。")
		return
	}
	text := strings.TrimSpace(e.Text)
	switch {
	case e.Unsuccessful():
		text = "任务没有完成：" + e.Error
		if g.cfg.BriefOnly {
			text = "主助理未能完成任务，请稍后重试。"
		}
	case e.Status == "cancelled" && text == "":
		text = "已停止。"
	}
	if e.Status == "interrupted" {
		finishCardAsync(b.chat, "任务已中断。")
		return
	}
	if b.listen != "" {
		if quiet(text) || text == "" {
			return
		}
		g.bind(b, b.chat, b.listen)
	}
	var atts []Attachment
	if e.Status == "completed" && !g.cfg.BriefOnly {
		atts = g.collectTurnAttachments(e.Agent, e.Session, e.Input.ID)
	}
	completed := e.Status == "completed" && (text != "" || len(atts) != 0)
	if text == "" {
		if len(atts) > 0 {
			text = "附件已生成。"
		} else {
			text = "本次任务没有返回可发送的内容，请在桌面查看。"
		}
	}
	text = g.scrubOutboundKnown(text)
	g.stageDelivery(b, msgID, SplitReply(text, MaxRelay), atts, sc, e.Input, completed)
}

// quiet reports a listening agent's "nothing to add".
func quiet(text string) bool {
	t := strings.Trim(strings.TrimSpace(text), "`*_.。 \n")
	return t == NoReply || strings.HasPrefix(t, NoReply+"\n") || strings.HasSuffix(t, "\n"+NoReply)
}

// listen hands a message nobody addressed to the listening agent, after
// the program filter (fast path); the agent decides whether to speak.
func (g *Gateway) listen(in Inbound) {
	l := g.cfg.Listen
	if l == nil || l.Agent == "" || in.Chat != g.cfg.Channel || !g.member(in.Chat, in.User.ID) {
		return
	}
	text := strings.TrimSpace(in.Text)
	min := l.MinChars
	if min <= 0 {
		min = 8
	}
	if utf8.RuneCountInString(text) < min {
		return
	}
	if len(l.Keywords) > 0 {
		low := strings.ToLower(text)
		hit := false
		for _, k := range l.Keywords {
			if k = strings.ToLower(strings.TrimSpace(k)); k != "" && strings.Contains(low, k) {
				hit = true
				break
			}
		}
		if !hit {
			return
		}
	}
	g.mu.Lock()
	if g.listenLim == nil {
		per := l.PerHour
		if per <= 0 {
			per = 20
		}
		g.listenLim = rate.NewLimiter(rate.Every(time.Hour/time.Duration(per)), 3)
	}
	ok := g.listenLim.Allow()
	g.mu.Unlock()
	if !ok {
		return
	}
	a, found := g.findAgent(l.Agent)
	if !found || !g.cfg.ChatAgents[in.Chat].Allows(a.ID()) {
		return
	}
	b, err := g.conversation(in, a, true)
	if err != nil {
		g.log.Warn("im listen conversation failed", "err", err)
		return
	}
	from := in.User.display()
	id := session.NewID("in")
	if err := g.enqueue(a, b, in.MessageID, agent.Input{ID: id, Session: b.session, Text: fmt.Sprintf(ListenPrompt, from, text), From: from, SenderID: in.User.ID,
		Tag: g.tag(b.id, in.MessageID), Mode: agent.ModeReadOnly}, nil); err != nil {
		g.log.Warn("im listen enqueue failed", "agent", a.ID(), "err", err.Error())
	}
}
