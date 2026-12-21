package api

import (
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
)

// Add a tightly scoped follow-up. The failed turn, including receipts for
// successful actions, remains in history. No caller-supplied checks or grants.
func (h *handlers) recheck(a *agent.Agent, r *gateway.Request, ss *session.Session, b resendBody) (any, error) {
	if b.Remote != "" || b.LocalAgent != "" || a.Spec().LocalAgent != "" || b.Text != nil || b.Model != "" {
		return nil, gateway.BadRequest("补验仅适用于原工作区中的普通 Agent。")
	}
	var end agentloop.TurnEnd
	var original session.UserMessage
	for _, ev := range slices.Backward(session.Visible(ss.View(), a.ID())) {
		if ev.Type == session.TypeTurnEnd && ev.Agent == a.ID() && end.InputID == "" {
			if ev.Seq != b.Seq || ev.Decode(&end) != nil || end.InputID == "" {
				break
			}
		}
		if ev.Type == session.TypeUserMessage {
			if ev.Decode(&original) != nil || original.To != a.ID() || original.InputID != end.InputID {
				original = session.UserMessage{}
			}
			break
		}
	}
	v := end.Verification
	if !original.ChecksKnown || original.Remote != "" || original.Recheck || end.Status != "blocked" || v == nil || v.Passed || !v.CanRecheck || !v.Retryable || len(v.Missing) == 0 {
		return nil, gateway.Conflict("只能补验最新一轮中允许重试的缺项。")
	}
	if v.RecheckScope != a.VerificationScope(ss.ID()) {
		return nil, gateway.Conflict("工作区或会话成员已变更，请先核对原任务。")
	}
	in := agent.Input{
		Session: ss.ID(), RecheckFrom: original.InputID, RecheckAllowed: v.Missing, RecheckScope: v.RecheckScope,
		AcceptanceCriteria: original.AcceptanceCriteria, Deliverables: original.Deliverables, Mode: agent.Stricter(original.Mode, agent.ModeAsk),
		Text: "只补验上一轮缺项，保留已完成的操作。", Personal: h.personalAudience(a, r, ss.ID()),
	}
	for _, check := range v.Missing {
		if strings.HasPrefix(check, "tool:") {
			return nil, gateway.Conflict("需要先核对工具操作结果。")
		}
		if !slices.Contains(original.AcceptanceCriteria, check) && !slices.Contains(original.Deliverables, check) {
			return nil, gateway.Conflict("无法确认原始验收要求。")
		}
	}
	if err := agentloop.ValidateChecks(in.AcceptanceCriteria, in.Deliverables); err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	q, err := a.Enqueue(in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"reason": "recheck", "inputs": []agent.Input{q}}, nil
}
