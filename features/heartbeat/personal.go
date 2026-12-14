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
	if (sp.Kind != agent.KindAssistant && !sp.IsLead()) || sp.Ephemeral || a.Paused() {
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
	if !ok || !a.AssistantActive() || e.Status == "interrupted" || e.Status == "cancelled" {
		return
	}
	sp := a.Spec()
	if sp.Ephemeral || (sp.Kind != agent.KindAssistant && !(sp.IsLead() && sp.Session == e.Session)) {
		return
	}
	receipts, failed := s.followupReceipts(e)
	title, body := "跟进结果", strings.TrimSpace(e.Text)
	if e.Status != "completed" {
		title, body = "跟进未完成", e.Error
	} else if failed {
		title = "跟进待核实"
		body = "本轮有工具调用失败或回执无法核对。请查看原对话中的记录和助理回复。"
	}
	if body == "" {
		body = "请查看原对话中的执行记录。"
	}
	body = "本轮工具回执 · " + receipts + "\n" + body
	s.recordPersonal(s.c.Context(), a, e.Session, e.Input.Tag, title, textutil.FitRunes(body, 600), "")
}

// Summarize the actual log independently of the model's claims. Never
// attribute tools from an earlier input or include arguments or output.
func (s *Service) followupReceipts(e agentloop.TurnEndEvent) (string, bool) {
	const unknown = "无法核对，请查看原对话"
	ss, err := s.agents.Sessions().Get(e.Session)
	if err != nil || e.Input.ID == "" {
		return unknown, true
	}
	var receipts []string
	count, failures := 0, 0
	for ev := range ss.Backward() {
		if ev.Agent != e.Agent {
			continue
		}
		switch ev.Type {
		case session.TypeTurnStart:
			var start agentloop.TurnStart
			if ev.Decode(&start) != nil || start.Input != e.Input.ID {
				return unknown, true
			}
			if count == 0 {
				return "无，未取得新的工具证据", false
			}
			summary := strings.Join(receipts, "、")
			if count > len(receipts) {
				summary = fmt.Sprintf("共 %d 条，失败 %d 条，最近三条为 %s", count, failures, summary)
			}
			return summary, failures > 0
		case session.TypeToolResult:
			count++
			var result struct {
				Name    string
				IsError bool
			}
			if ev.Decode(&result) != nil || result.Name == "" {
				return unknown, true
			}
			if result.IsError {
				failures++
			}
			if len(receipts) == 3 {
				continue
			}
			label := fmt.Sprintf("%s #%d", textutil.FitRunes(result.Name, 48), ev.Seq)
			if result.IsError {
				label += "（失败）"
			}
			receipts = append(receipts, label)
		}
	}
	return unknown, true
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
	// Keep lead summaries in the permission-filtered inbox. Never forward
	// conversation content to an external notification channel.
	if a.Spec().IsLead() {
		return
	}
	if ns, ok := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey); ok {
		ns.Send(ctx, notify.Notification{Kind: notify.KindRoutine, Agent: a.ID(), Session: sid, Title: title, Body: body})
	}
}
