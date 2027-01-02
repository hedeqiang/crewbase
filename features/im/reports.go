package im

import (
	"context"
	"errors"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

// A notification destination is not blanket permission to publish a team's
// reports. Pin the original room (including a paired DM) across every page.
func (g *Gateway) reportDestination(id string) string {
	if id == "" || g.cfg.BriefOnly || g.cfg.NotifyTarget == "off" || g.c.Context().Err() != nil {
		return ""
	}
	if g.cfg.NotifyTarget == "private" {
		reg, ok := kernel.Lookup[*agent.Registry](g.c, agent.ServiceKey)
		if !ok {
			return ""
		}
		a, ok := reg.Get(id)
		if !ok || g.cfg.Team != "" && a.Spec().TeamID() != agent.TeamOf(g.cfg.Team) {
			return ""
		}
		chat, user := g.privateContact()
		if user == "" {
			return ""
		}
		return chat
	}
	if !g.allowsGroup(g.cfg.Channel) {
		return ""
	}
	if _, ok := g.chatAgentByID(g.cfg.Channel, id); !ok {
		return ""
	}
	return g.cfg.Channel
}

func (ch channel) SendReport(ctx context.Context, n notify.Notification, report notify.Report) notify.Receipt {
	g := ch.g
	if !n.Urgent && g.cfg.QuietHours.Active(g.now()) {
		return notify.Receipt{Status: "muted"}
	}
	chat := g.reportDestination(n.Agent)
	if chat == "" {
		return notify.Receipt{Status: "denied", Reason: "target"}
	}
	if report.Allowed == nil || !report.Allowed() {
		return notify.Receipt{Status: "denied", Reason: "policy"}
	}
	// Also release a rate-limit wait if this gateway is disconnected.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(g.c.Context(), cancel)
	defer stop()
	// Use native messages like conversation replies. Scrub known secrets
	// before splitting so secrets straddling a page boundary cannot leak.
	body := g.scrubOutboundKnown(strings.TrimSpace(n.Title + "\n" + report.Body))
	parts := SplitReply(body, MaxRelay)
	result := notify.Receipt{Status: "sent", Total: len(parts)}
	denied := errors.New("im: report no longer authorized")
	muted := errors.New("im: notifications muted")
	ns, _ := kernel.Lookup[*notify.Service](g.c, notify.ServiceKey)
	check := func() error {
		if ns == nil || !ns.Enabled(n.Kind, g.name) || !n.Urgent && (ns.Quiet() || g.cfg.QuietHours.Active(g.now())) {
			return muted
		}
		if g.reportDestination(n.Agent) != chat {
			result.Reason = "target"
			return denied
		}
		if !report.Allowed() {
			result.Reason = "policy"
			return denied
		}
		return nil
	}
	for _, part := range parts {
		if _, err := g.postChecked(ctx, Message{Chat: chat, Body: part}, check); err != nil {
			result.Status = "failed"
			var coded interface{ PlatformCode() int }
			switch {
			case errors.Is(err, muted):
				result.Status = "muted"
			case errors.Is(err, denied):
				result.Status = "denied"
			case g.reportDestination(n.Agent) != chat:
				result.Status, result.Reason = "denied", "target"
			case errors.As(err, &coded):
				result.Code = coded.PlatformCode()
			}
			break
		}
		result.Sent++
	}
	return result
}
