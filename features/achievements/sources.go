package achievements

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/features/devices"
	"github.com/hedeqiang/crewbase/features/hooks"
	"github.com/hedeqiang/crewbase/features/terminal"
	"github.com/hedeqiang/crewbase/kernel"
)

// listenSources wires live signals that never reach the session log:
// terminal shells, lifecycle hook runs, browser takeovers and mobile use.
func (s *Service) listenSources(c *kernel.Context) {
	terminal.Started.Listen(c, func(agentID string) {
		s.Record(CustomEvent{AgentID: agentID, Metric: "pty_sessions", Delta: 1})
	})
	browser.TakeoverStarted.Listen(c, func(ev browser.TakeoverEvent) {
		s.Record(CustomEvent{AgentID: ev.Agent, Metric: "browser_takeovers", Delta: 1, At: ev.At})
	})
	// hooks.Changed carries no payload: diff each hook's last run on the
	// worker (never on the emitting goroutine, which may hold hooks' lock).
	hooks.Changed.Listen(c, func(struct{}) {
		s.enqueueApply(func() []UnlockEvent { return s.syncHooksLocked(c) })
	})
	c.GoLoop("achievements/devices", kernel.Supervised(func(ctx context.Context) { s.pollDevices(ctx, c) }))
}

func (s *Service) syncHooksLocked(c *kernel.Context) []UnlockEvent {
	svc, ok := kernel.Lookup[*hooks.Service](c, hooks.ServiceKey)
	if !ok || svc == nil {
		return nil
	}
	seen := s.counterLocked(ScopeGlobal, "hook_last_runs")
	var out []UnlockEvent
	for _, h := range svc.List() {
		if h.LastRun == nil || h.LastRun.At.IsZero() {
			continue
		}
		at := nowISO(h.LastRun.At)
		if prev, _ := seen.extra[h.ID].(string); prev == at {
			continue
		}
		first := seen.extra[h.ID] == nil && s.prefs["hooks_seeded"] != "1"
		seen.extra[h.ID] = at
		seen.updatedAt = at
		seen.dirty = true
		if first {
			// a run from before this version: remember it, do not count it
			continue
		}
		out = append(out, s.incLocked(ScopeGlobal, "hook_executions", 1, at, "", false)...)
	}
	if s.prefs["hooks_seeded"] != "1" {
		s.prefs["hooks_seeded"] = "1"
		s.dirtyPrefs["hooks_seeded"] = true
	}
	return out
}

// pollDevices records each day a paired phone talked to the daemon.
func (s *Service) pollDevices(ctx context.Context, c *kernel.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		svc, ok := kernel.Lookup[*devices.Service](c, devices.ServiceKey)
		if !ok || svc == nil {
			continue
		}
		for _, d := range svc.List() {
			if d.Tier != "mobile" || d.LastSeen.IsZero() {
				continue
			}
			day := d.LastSeen.In(time.Local).Format("2006-01-02")
			s.Record(CustomEvent{Metric: "remote_active_days", Unique: day, At: d.LastSeen})
		}
	}
}
