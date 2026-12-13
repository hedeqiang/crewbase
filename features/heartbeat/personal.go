package heartbeat

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

type attentionSource interface {
	Attention(*agent.Agent, time.Time) ([]string, string, error)
}

// CheckBrief runs at the first eligible tick after 09:00 local time.
// The persisted day key also prevents double delivery across restarts.
func (s *Service) CheckBrief(ctx context.Context, a *agent.Agent) {
	sp := a.Spec()
	if sp.Kind != agent.KindAssistant || sp.Ephemeral || a.Paused() {
		return
	}
	source, ok := kernel.Lookup[attentionSource](s.c, "workitems")
	if !ok {
		return
	}
	now := s.clock()
	if now.Hour() < 9 {
		return
	}
	if !a.AssistantActive() {
		return
	}
	s.mu.Lock()
	enabled, _, _ := s.agentSettingsLocked(a.ID())
	rt := s.runtimeLocked(a.ID())
	if !enabled || now.Before(rt.nextBrief) {
		s.mu.Unlock()
		return
	}
	rt.nextBrief = now.Add(5 * time.Minute)
	s.mu.Unlock()
	if s.QuietNow() {
		return
	}
	signals, body, err := source.Attention(a, now)
	if err != nil || body == "" {
		return
	}
	day := now.Format("2006-01-02")
	key := "daily:" + day
	s.recordPersonal(ctx, a, sp.Session, key, "今日工作简报", body, fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(signals, "\n")))))
}

// A one-shot follow-up returns to its original thread. Persist the result
// even in quiet hours. Notification preferences still control delivery.
func (s *Service) followup(e agentloop.TurnEndEvent) {
	if !strings.HasPrefix(e.Input.Tag, "followup:") || e.Input.Scope == "" || e.Input.Scope != s.agents.ConversationScope(e.Agent, e.Session) {
		return
	}
	a, ok := s.agents.Get(e.Agent)
	if !ok || a.Spec().Kind != agent.KindAssistant || a.Spec().Ephemeral || !a.AssistantActive() || e.Status == "interrupted" || e.Status == "cancelled" {
		return
	}
	title, body := "跟进结果", strings.TrimSpace(e.Text)
	if e.Status != "completed" {
		title, body = "跟进未完成", e.Error
	}
	if body == "" {
		body = "请查看原对话中的执行记录。"
	}
	s.recordPersonal(s.c.Context(), a, e.Session, e.Input.Tag, title, textutil.FitRunes(body, 600), "")
}

func (s *Service) recordPersonal(ctx context.Context, a *agent.Agent, sid, key, title, body, digest string) {
	now := s.clock()
	s.mu.Lock()
	for _, n := range s.nudges {
		if n.Agent != a.ID() {
			continue
		}
		if n.Source == key || (digest != "" && n.Digest == digest && (n.Status == NudgeUnread || n.Status == NudgeSnoozed || (n.Status == NudgeDismissed && now.Sub(n.Time) < dismissedWindow))) {
			s.mu.Unlock()
			return
		}
	}
	if digest != "" && s.nudgesTodayLocked(now) >= s.cfg.MaxNudgesPerDay {
		s.mu.Unlock()
		return
	}
	n := Nudge{ID: session.NewID("ndg"), Agent: a.ID(), Session: sid, Title: title, Body: body, Time: now.UTC(), Status: NudgeUnread, Source: key, Digest: digest}
	old := s.nudges
	s.nudges = append(s.nudges, n)
	if len(s.nudges) > MaxNudges {
		s.nudges = s.nudges[len(s.nudges)-MaxNudges:]
	}
	if err := s.saveNudgesLocked(); err != nil {
		s.nudges = old
		s.mu.Unlock()
		s.c.Log().Error("save personal reminder", "err", err)
		return
	}
	s.mu.Unlock()
	s.emitChanged(a.ID())
	if ns, ok := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey); ok {
		ns.Send(ctx, notify.Notification{Kind: notify.KindRoutine, Agent: a.ID(), Session: sid, Title: title, Body: body})
	}
}
