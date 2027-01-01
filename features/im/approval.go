package im

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

// Approval button verbs.
const (
	VerbAllow = "allow"
	VerbDeny  = "deny"
	VerbLater = "later"
)

// Labels (docs/06 §4, docs/03 §5.7).
const (
	LabelAllow = "批准"
	LabelDeny  = "拒绝"
	LabelLater = "稍后在桌面处理"
)

// NoApprove reports whether IM may only reject or defer requests of this
// category (code push: diffs are hard to review on a phone; payment is
// always blocked).
func NoApprove(category string) bool { return category == "push" || category == "payment" }

type pendingCard struct {
	req       approval.Request
	ref       Ref
	posted    time.Time
	noApprove bool
	claimed   bool
	decided   *approval.DecidedData // decision received before respond returned
	ch        chan verdict
}

type verdict struct {
	verb string
	user User
}

type closedCard struct {
	ref     Ref
	card    Message
	req     *approval.Request
	user    User
	interim <-chan struct{}
}

// awaitCard waits up to d for an approval card for agent+session posted
// in the last minute.
func (g *Gateway) awaitCard(ctx context.Context, agentID, sess string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	stop := context.AfterFunc(ctx, func() { g.mu.Lock(); g.cardWait.Broadcast(); g.mu.Unlock() })
	defer stop()
	t := time.AfterFunc(d, func() { g.mu.Lock(); g.cardWait.Broadcast(); g.mu.Unlock() })
	defer t.Stop()
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		for _, p := range g.pending {
			if p.req.Agent == agentID && p.req.Session == sess && !p.posted.IsZero() && time.Since(p.posted) < time.Minute {
				return true
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return false
		}
		g.cardWait.Wait()
	}
}

type responder struct{ g *Gateway }

func (r responder) Name() string { return "im:" + r.g.name }

func (r responder) Respond(ctx context.Context, req approval.Request) (approval.Decision, bool) {
	return r.g.respond(ctx, req)
}

func newToken() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ActionValue encodes an approval button payload (≤ 32 bytes, fits
// Telegram's 64-byte callback_data).
func ActionValue(token, verb string) string { return "ap:" + token + ":" + verb }

func parseAction(v string) (token, verb string, ok bool) {
	rest, ok := strings.CutPrefix(v, "ap:")
	if !ok {
		return "", "", false
	}
	token, verb, ok = strings.Cut(rest, ":")
	return token, verb, ok
}

// ApprovalCard builds the card for req. Push/payment requests have no
// approve button; "以后都允许" is never offered in IM.
func ApprovalCard(req approval.Request, agentName, token string) Message {
	if agentName == "" {
		agentName = req.Agent
	}
	var body strings.Builder
	body.WriteString(req.Summary)
	if req.Reason != "" {
		body.WriteString("\n规则：" + req.Reason)
	}
	if req.Category != "" {
		body.WriteString("\n类别：" + req.Category)
	}
	m := Message{Title: agentName + " 等你批准", Body: body.String(), Agent: agentName}
	if !NoApprove(req.Category) {
		m.Buttons = append(m.Buttons, Button{Value: ActionValue(token, VerbAllow), Label: LabelAllow, Style: "primary"})
	} else {
		m.Body += "\n（这类操作只能在桌面批准）"
	}
	m.Buttons = append(m.Buttons,
		Button{Value: ActionValue(token, VerbDeny), Label: LabelDeny, Style: "danger"},
		Button{Value: ActionValue(token, VerbLater), Label: LabelLater},
	)
	return m
}

// approvable: req belongs in this chat, as messages do (reachable): an
// agent of the gateway's team, not someone's personal chat. A request of
// a sub-agent or a workflow is judged by its session's agents.
func (g *Gateway) approvable(req approval.Request) bool {
	// an MCP server's question (a form, a link to open) needs the app:
	// a chat card has only yes and no. Briefs need the private desktop
	// preview and must never fan out to other approval channels.
	if req.DesktopOnly || req.Elicit != nil || req.Tool == briefTool {
		return false
	}
	r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
	if !ok {
		return g.cfg.Team == ""
	}
	var ids []string
	if req.Agent != "" {
		ids = append(ids, req.Agent)
	}
	if ss, err := r.Sessions().Get(req.Session); err == nil {
		meta := ss.Meta()
		if meta.Deleted {
			return false
		}
		if meta.Kind == "im" {
			// An IM turn's review must never fan out to another gateway or
			// its default notification room. The desktop remains available.
			return g.reviewInOriginalRoom(ss, req.Agent, req.OriginInput)
		}
		ids = append(ids, meta.Agents...)
	} else if req.Session != "" {
		return false
	}
	seen := false
	for _, id := range ids {
		a, ok := r.Get(id)
		if !ok {
			continue
		}
		sp := a.Spec()
		if sp.Ephemeral && sp.Parent != "" {
			if p, ok := r.Get(sp.Parent); ok {
				a = p
			}
		}
		if !g.reachable(a) || !g.cfg.ChatAgents[g.cfg.Channel].Allows(a.ID()) {
			return false
		}
		seen = true
	}
	return seen || g.cfg.Team == ""
}

// Team membership and pairings can change while waiting for a rate limit.
func (g *Gateway) postReview(ctx context.Context, req approval.Request, m Message) (Ref, error) {
	return g.postChecked(ctx, m, func() error {
		if g.c.Context().Err() != nil || !g.approvable(req) {
			return errors.New("im: review no longer authorized in this chat")
		}
		return nil
	})
}

func (g *Gateway) respond(ctx context.Context, req approval.Request) (approval.Decision, bool) {
	if g.c.Context().Err() != nil || !g.approvable(req) {
		return approval.Decision{}, false
	}
	// The approval service owns the request, which may remain pending on
	// desktop after this gateway (and its list of approvers) is replaced.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.c.Context(), cancel)
	defer stop()
	defer cancel()
	tok := newToken()
	p := &pendingCard{req: req, noApprove: NoApprove(req.Category), ch: make(chan verdict, 1)}
	g.mu.Lock()
	g.pending[tok] = p
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.pending, tok)
		g.mu.Unlock()
	}()

	card := ApprovalCard(req, g.agentName(req.Agent), tok)
	if r, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey); ok {
		if ss, err := r.Sessions().Get(req.Session); err == nil && ss.Meta().Kind == "im" {
			if b, msgID := g.originReview(ss, req.Agent, req.OriginInput); b != nil {
				card.Chat = b.chat
				card.Thread = b.threadFor(msgID)
				card.ReplyTo = msgID
				card.Private = b.private
			}
		}
	}
	ref, err := g.postReview(ctx, req, card)
	if err != nil {
		if ctx.Err() == nil {
			g.log.Warn("post approval card", "err", err.Error())
		}
		return approval.Decision{}, false
	}
	g.mu.Lock()
	p.ref, p.posted = ref, time.Now()
	g.cardWait.Broadcast()
	g.mu.Unlock()

	// The first responder wins. Even after a local click, only the
	// approval service knows which decision was actually recorded.
	cc := closedCard{ref: ref, card: card, req: &req}
	defer func() { g.awaitOutcome(p, cc) }()
	select {
	case v := <-p.ch:
		if v.verb == "" || g.c.Context().Err() != nil || !g.approvable(req) {
			return approval.Decision{}, false
		}
		cc.user = v.user
		by := "im:" + g.name + ":" + v.user.ID
		switch v.verb {
		case VerbAllow:
			return approval.Decision{Outcome: approval.OutcomeAllowedOnce, By: by}, true
		case VerbDeny:
			return approval.Decision{Outcome: approval.OutcomeRejected, Message: "rejected in " + g.name + " by " + v.user.display(), By: by}, true
		default: // later: leave it to the desktop inbox
			done := make(chan struct{})
			cc.interim = done
			g.later(func(ctx context.Context) {
				defer close(done)
				g.editLog(ctx, ref, resolvedCard(card, "待桌面处理", "🖥 稍后在桌面处理 · "+v.user.display()), &req)
			})
			return approval.Decision{}, false
		}
	case <-ctx.Done():
		return approval.Decision{}, false
	}
}

// Chat lists often show only the header. Keep it in sync with the
// decision even when the original body and the footer are collapsed.
func resolvedCard(card Message, status, footer string) Message {
	card.Title = status + " · " + card.Agent
	card.Buttons, card.Footer = nil, footer
	return card
}

func (g *Gateway) editLog(ctx context.Context, ref Ref, m Message, req *approval.Request) {
	if err := g.edit(ctx, ref, m, req); err != nil && ctx.Err() == nil {
		g.log.Debug("edit card", "err", err.Error())
	}
}

func (g *Gateway) awaitOutcome(p *pendingCard, cc closedCard) {
	if g.c.Context().Err() != nil {
		return
	}
	g.mu.Lock()
	p.claimed = true
	if p.decided != nil {
		d := *p.decided
		g.mu.Unlock()
		g.applyOutcome(cc, d)
		return
	}
	if len(g.closed) > 500 {
		clear(g.closed)
	}
	g.closed[p.req.CallID] = cc
	g.mu.Unlock()
}

func (g *Gateway) onDecided(d approval.DecidedData) {
	g.mu.Lock()
	cc, ok := g.closed[d.CallID]
	delete(g.closed, d.CallID)
	if !ok {
		// A desktop or another gateway can decide while Post or the
		// callback is still in progress. Keep the result with the request.
		for _, p := range g.pending {
			if p.req.CallID == d.CallID {
				p.decided = &d
				break
			}
		}
	}
	g.mu.Unlock()
	if ok {
		g.applyOutcome(cc, d)
	}
}

func (g *Gateway) applyOutcome(cc closedCard, d approval.DecidedData) {
	local := cc.user.ID != "" && d.By == "im:"+g.name+":"+cc.user.ID
	by := d.By
	if local {
		by = cc.user.display()
	}
	var status, footer string
	switch d.Outcome {
	case approval.OutcomeAllowedOnce:
		status, footer = "已批准", "✅ 已在其他端批准"
		if local {
			footer = "✅ 已批准"
		}
	case approval.OutcomeRejected:
		status, footer = "已拒绝", "❌ 已在其他端拒绝"
		if local {
			footer = "❌ 已拒绝"
		}
	case approval.OutcomeCancelled:
		status, footer = "已取消", "⏹ 已取消"
	default:
		status, footer = "已失效", "⌛ 已失效（"+string(d.Outcome)+"）"
	}
	if by != "" {
		footer += " · " + by
	}
	card := resolvedCard(cc.card, status, footer)
	g.afterEdit(cc.interim, func(ctx context.Context) { g.editLog(ctx, cc.ref, card, cc.req) })
}

// Action implements Events: an approval button press.
func (g *Gateway) Action(_ context.Context, a Action) string {
	if g.c.Context().Err() != nil {
		return "这个网关已停用"
	}
	tok, verb, ok := parseAction(a.Value)
	if !ok {
		return ""
	}
	if !g.member(g.cfg.Channel, a.User.ID) || (g.cfg.Approvers != nil && !slices.Contains(g.cfg.Approvers, a.User.ID)) {
		g.log.Info("im approval press from non-allowed user ignored", "user", a.User.ID)
		return "你没有权限处理这个审批"
	}
	g.mu.Lock()
	p, ok := g.pending[tok]
	if !ok || p.claimed || p.decided != nil {
		g.mu.Unlock()
		return "这个审批已经处理过了"
	}
	// Feishu includes both IDs in card.action.trigger. A forwarded card
	// must not claim the original request, even for an allowed user.
	if g.provider == "feishu" && (a.Ref.Chat == "" || a.Ref.ID == "" ||
		a.Ref.Chat != p.ref.Chat || a.Ref.ID != p.ref.ID) {
		g.mu.Unlock()
		return "请在原审批卡片中操作"
	}
	if verb == VerbAllow && p.noApprove {
		g.mu.Unlock()
		return "这类操作只能在桌面批准"
	}
	if verb != VerbAllow && verb != VerbDeny && verb != VerbLater {
		g.mu.Unlock()
		return ""
	}
	p.claimed = true // keep tracking the request until respond registers the card
	g.mu.Unlock()
	// approvable can look up a binding under g.mu. Check after claiming
	// so a replay cannot win while the original click is being checked.
	if !g.approvable(p.req) {
		p.ch <- verdict{} // withdraw this responder, keep the desktop request
		return "审批权限已变更，请在桌面处理"
	}
	p.ch <- verdict{verb: verb, user: a.User}
	switch verb {
	case VerbAllow:
		return "已提交批准，最终结果请看卡片"
	case VerbDeny:
		return "已提交拒绝，最终结果请看卡片"
	}
	return "好的，稍后在桌面处理"
}
