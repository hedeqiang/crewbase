package agentloop

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func (tr *turnRunner) finish(te TurnEnd) {
	// Shutdown may withdraw the SSH service before cancelling the driver.
	// Preserve the unfinished turn instead of logging a terminal failure.
	if tr.in.Remote != "" && te.Status == "failed" && tr.l.c.Host().Closing() {
		te.Status, te.Error = StatusInterrupted, ""
	}
	tr.ended = true
	tr.l.endTurn(tr.a, tr.ss, tr.in, tr.joined, te)
}

func (tr *turnRunner) recoverPanic() {
	tr.l.toolsReg.Unpark(tr.a.ID())
	if rec := recover(); rec != nil {
		tr.l.c.Log().Error("turn panic", "agent", tr.a.ID(), "session", tr.in.Session, "panic", rec, "stack", string(debug.Stack()))
		if !tr.ended {
			errText := fmt.Sprintf("internal error: %v", rec)
			if tr.ss != nil {
				tr.l.endTurn(tr.a, tr.ss, tr.in, tr.joined, TurnEnd{Status: "failed", Error: errText, Steps: tr.steps})
			} else {
				tr.a.SetStatus(agent.StatusFailed, errText)
				TurnEnded.Emit(tr.d, TurnEndEvent{Agent: tr.a.ID(), Session: tr.in.Session, Input: tr.in, TurnEnd: TurnEnd{Status: "failed", Error: errText, Steps: tr.steps}})
			}
		}
	}
}

func (tr *turnRunner) verifyAnswer(answer string) *Verification {
	var updates []string
	if len(tr.wanted) > 1 {
		updates = append(updates, tr.wanted[1:]...)
	}
	for _, x := range tr.joined {
		if x.Logged && x.Text != "" {
			updates = append(updates, x.Text)
		}
	}
	return tr.l.verify(tr.ctx, tr.a, tr.ss, tr.in, answer, updates)
}

func (tr *turnRunner) repairVerification(v *Verification) bool {
	if !v.Retryable || tr.state.replans >= 2 || tr.steps >= tr.l.cfg.MaxSteps || tr.ctx.Err() != nil {
		return false
	}
	tr.state.replans++
	_, err := tr.ss.Append(session.TypeInject, tr.a.ID(), session.InjectData{Source: "verify", Text: replan(v)})
	return err == nil
}

// runExternal executes a turn delegated to a local external CLI runtime.
func (tr *turnRunner) runExternal(localTarget string) {
	l, a, ss, in := tr.l, tr.a, tr.ss, tr.in
	if in.RecheckFrom != "" {
		tr.finish(TurnEnd{Status: "blocked", Error: "本机 CLI 不支持受限补验。"})
		return
	}
	if in.Resumed {
		tr.finish(TurnEnd{Status: "blocked", Error: "本机 Agent 上次执行被中断，请先检查工作区再手动重试。"})
		return
	}
	if in.Remote != "" {
		tr.finish(TurnEnd{Status: "rejected", Error: "本机 Agent 仅支持在本机目录运行，请先断开 SSH 远端工作区。"})
		return
	}
	runner, ok := kernel.Lookup[ExternalRunner](l.c, ExternalRunnerKey)
	if !ok {
		tr.finish(TurnEnd{Status: "failed", Error: "本机 Agent 驱动服务未启用。"})
		return
	}
	localRef := llm.ModelRef{Provider: "local", Model: localTarget}
	if tr.state.answer == nil && !tr.state.stop {
		if _, err := ss.Append(session.TypeTurnStart, a.ID(), TurnStart{Input: in.ID, Model: localRef, Tag: in.Tag, Thread: in.Thread}); err != nil {
			tr.finish(TurnEnd{Status: "failed", Error: "could not record turn start: " + err.Error()})
			return
		}
	}
	TurnStarted.Emit(tr.d, TurnStartEvent{Agent: a, Session: ss, Input: in})
	if tr.state.stop {
		v := l.verify(tr.ctx, a, ss, in, "", nil)
		if v != nil && !v.Passed {
			tr.finish(TurnEnd{Status: "blocked", Verification: v, Error: "缺少验收证据，任务未完成。"})
			return
		}
		tr.finish(TurnEnd{Status: "completed", StopReason: "stop_turn", Verification: v})
		return
	}
	res, runErr := runner.RunTurn(tr.ctx, tr.d, a, ss, in, localTarget)
	stCount := max(1, res.Steps)
	if tr.ctx.Err() != nil || errors.Is(runErr, context.Canceled) {
		tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: stCount})
		return
	}
	if runErr != nil {
		tr.finish(TurnEnd{Status: "failed", Error: runErr.Error(), Steps: stCount, StopReason: res.StopReason})
		return
	}
	v := l.verify(tr.ctx, a, ss, in, res.Answer, nil, res.ChangedFiles...)
	if v != nil {
		v.Retryable, v.CanRecheck = false, false
	}
	if v != nil && !v.Passed {
		tr.finish(TurnEnd{Status: "blocked", Steps: stCount, StopReason: res.StopReason, Verification: v, Error: "缺少验收证据，任务未完成。"})
		return
	}
	stopReason := res.StopReason
	if stopReason == "" {
		stopReason = "end_turn"
	}
	tr.finish(TurnEnd{Status: "completed", Steps: stCount, StopReason: stopReason, Verification: v})
}

func (l *loop) endTurn(a *agent.Agent, ss *session.Session, in agent.Input, joined []agent.Input, te TurnEnd) {
	l.toolsReg.Unpark(a.ID())
	te.InputID = in.ID
	if _, err := ss.Append(session.TypeTurnEnd, a.ID(), te); err != nil {
		te.Status, te.Error = "failed", "could not record turn end: "+err.Error()
	}
	if te.Status == "failed" {
		a.SetStatus(agent.StatusFailed, te.Error)
	} else {
		a.SetStatus(agent.StatusIdle, "")
	}
	text, seq := turnAnswer(ss, a.ID(), in.ID)
	TurnEnded.Emit(kernel.For(l.c, a.ID()), TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, Joined: joined, Text: text, AnswerSeq: seq, TurnEnd: te})
}

// turnAnswer finds the text and sequence of the agent's last reply in the turn that just
// ended: none when the turn wrote no reply (stopped before the model
// answered, failed on its first step), never an earlier turn's. When the reply
// was extended across automatic max_tokens continuations, all continued chunks
// are stitched in order.
func turnAnswer(ss *session.Session, agentID, inputID string) (string, int64) {
	return readTurnAnswer(ss, agentID, inputID, true)
}

// currentTurnAnswer extracts the agent's current reply from the session log
// before TypeTurnEnd is recorded, using the exact same continuation-stitching
// rules as turnAnswer so verification and TurnEndEvent never drift.
func currentTurnAnswer(ss *session.Session, agentID, inputID string) string {
	text, _ := readTurnAnswer(ss, agentID, inputID, false)
	return text
}

func readTurnAnswer(ss *session.Session, agentID, inputID string, afterTurnEnd bool) (string, int64) {
	// Walk backward from the end: past this turn's own turn/end when afterTurnEnd
	// is true (other agents may have written after it in a channel), up to the
	// turn's start or a conversation/tool boundary.
	own := !afterTurnEnd
	var chunks []string
	var answerSeq int64
	expectContinuation := false
	for e := range ss.Backward() {
		if e.Type == session.TypeUserMessage {
			if answerSeq != 0 {
				var m session.UserMessage
				if e.Decode(&m) == nil && (m.To == "" || m.To == agentID || slices.Contains(m.Also, agentID)) {
					break
				}
			}
			continue
		}
		if e.Agent != agentID {
			continue
		}
		if answerSeq != 0 {
			switch e.Type {
			case session.TypeTurnStart, session.TypeTurnEnd, session.TypeToolCall, session.TypeToolResult:
				goto done
			case session.TypeInject:
				var d session.InjectData
				if !expectContinuation && e.Decode(&d) == nil && d.Source == "continue" {
					expectContinuation = true
					continue
				}
				goto done
			case session.TypeAssistantMessage:
				var m session.AssistantMessage
				if expectContinuation && e.Decode(&m) == nil && m.Stop == "max_tokens" && len(m.Message.ToolCalls()) == 0 {
					chunks = append(chunks, m.Message.FinalText())
					expectContinuation = false
					continue
				}
				goto done
			default:
				// Skip benign operational events (step markers, extra usage,
				// model switches, compaction records, loaded tools, notices).
				continue
			}
		}
		switch e.Type {
		case session.TypeTurnEnd:
			if !own {
				own = true
				continue
			}
			var prev TurnEnd
			if e.Decode(&prev) == nil && prev.Status == StatusInterrupted && prev.InputID == inputID {
				continue
			}
			return "", 0 // the turn before: this one wrote nothing
		case session.TypeTurnStart:
			return "", 0
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			if e.Decode(&m) == nil {
				answerSeq = e.Seq
				chunks = append(chunks, m.Message.FinalText())
				continue
			}
			return "", 0
		}
	}
done:
	if answerSeq == 0 {
		return "", 0
	}
	slices.Reverse(chunks)
	return strings.Join(chunks, ""), answerSeq
}

// keepPartial records the text a reply had streamed when a person stopped
// it. They had read it, and the live view drops its stream buffer when the
// turn ends: without a record the text vanishes and the next turn's model
// cannot tell what it had said. Only the text is kept: a half-received tool
// call never ran, and a call without a result breaks the history. A turn cut
// off by a shutdown is answered again after the restart, so it keeps none.
func (l *loop) keepPartial(ctx context.Context, d kernel.Dispatcher, a *agent.Agent, ss *session.Session, ref llm.ModelRef, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	// The turn's context is cancelled; the listeners that scrub a complete
	// reply still have to see this one. Fail closed, as for a full reply.
	out, err := Response.Run(d, context.WithoutCancel(ctx), llm.Response{Message: llm.TextMessage(llm.RoleAssistant, text), StopReason: "cancelled"}, func(_ context.Context, r llm.Response) (llm.Response, error) { return r, nil })
	if err != nil || strings.TrimSpace(out.Message.Text()) == "" || len(out.Message.ToolCalls()) > 0 {
		return
	}
	if _, err := ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: out.Message, Model: ref, Stop: "cancelled"}); err != nil {
		l.c.Log().Warn("stopped reply: could not record the partial answer", "agent", a.ID(), "session", ss.ID(), "err", err)
	}
}

// stopStatus is how a cancelled turn ends: "interrupted" when the host is
// shutting down (picked up again after the restart), "cancelled" when a
// person stopped it.
func (l *loop) stopStatus(parent context.Context) string {
	// The gateway can close before the driver in the shutdown sequence.
	if parent.Err() != nil || l.c.Host().Closing() {
		return StatusInterrupted
	}
	return "cancelled"
}
