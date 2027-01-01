// Package alerts turns product events into notifications: approvals and
// takeovers (urgent), failed turns and channel handovers. Model switches
// never notify (quiet by default). Notifications are also pushed to the
// gateway's event stream for the desktop UI.
package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	notifyWorkers     = 4
	notifyQueueSize   = 64
	notifySendTimeout = 15 * time.Second
)

// Plugin wires events to the notify service.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/alerts",
	Inject:      []string{notify.ServiceKey, agent.ServiceKey},
	Description: "Approval / failure / handover notifications.",
	Apply: func(c *kernel.Context) error {
		n := kernel.Use[*notify.Service](c, notify.ServiceKey)
		agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)
		name := func(id string) string {
			if a, ok := agents.Get(id); ok {
				return a.Spec().Name
			}
			return id
		}
		queue := make(chan notify.Notification, notifyQueueSize)
		for range notifyWorkers {
			c.Go(func(ctx context.Context) {
				for {
					select {
					case <-ctx.Done():
						return
					case x := <-queue:
						sctx, cancel := context.WithTimeout(ctx, notifySendTimeout)
						n.Send(sctx, x)
						cancel()
					}
				}
			})
		}
		send := func(x notify.Notification) {
			if c.Disposed() {
				return
			}
			select {
			case queue <- x:
			default:
				c.Log().Warn("alerts: notification queue full; dropping", "kind", x.Kind, "agent", x.Agent)
			}
		}
		// Waiting on a person shows amber everywhere (docs/03 §7).
		approval.Decided.Listen(c, func(d approval.DecidedData) {
			if a, ok := agents.Get(d.Agent); ok {
				a.SetApprovalWaiting(d.Session, d.CallID, false)
			}
		})
		approval.Asked.Listen(c, func(r approval.Request) {
			if a, ok := agents.Get(r.Agent); ok {
				a.SetApprovalWaiting(r.Session, r.CallID, true)
			}
			// The originating gateway handles its own approval card. Generic
			// reminders must not copy its summary into other chats.
			meta, err := agents.Sessions().Meta(r.Session)
			private := r.DesktopOnly || (r.Session != "" && (err != nil || meta.Deleted || meta.Kind == "im"))
			send(notify.Notification{DesktopOnly: private, Kind: notify.KindNeedsYou, Urgent: true, Agent: r.Agent, Session: r.Session,
				Title: name(r.Agent) + " 等你批准", Body: r.Summary})
		})
		agentloop.TurnEnded.Listen(c, func(e agentloop.TurnEndEvent) {
			if e.Unsuccessful() && e.Input.Tag == "" {
				send(notify.Notification{Kind: notify.KindFailed, Agent: e.Agent, Session: e.Session,
					Title: name(e.Agent) + " 的任务失败", Body: e.Error})
			}
		})
		channel.OwnerChanged.Listen(c, func(e channel.OwnerEvent) {
			if e.Reason == "handover" {
				send(notify.Notification{Kind: notify.KindHandover, Agent: e.Owner, Session: e.Channel,
					Title: fmt.Sprintf("%s 把任务交给了 %s", name(e.Prev), name(e.Owner))})
			}
		})
		// The standard bundle loads alerts before the gateway. Resolve it
		// at dispatch time, including after a gateway reload.
		notify.Sent.Listen(c, func(x notify.Notification) {
			if g, ok := kernel.Lookup[*gateway.Gateway](c, gateway.ServiceKey); ok {
				if x.DesktopOnly {
					g.Hub().PublishDesktop("notify", x)
					return
				}
				g.Hub().Publish("notify", x)
			}
		})
		return nil
	},
})
