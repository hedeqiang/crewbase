package routines

import (
	"strings"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/textutil"
)

// Never use raw tool output in notifications. Only inspect host-recorded
// outcomes between this input's turn boundaries, even for overlapping webhooks.
func checkEvidence(ss *session.Session, agent, input string, requireResult bool) string {
	const missing = "检查不完整，本次执行缺少可核对的工具结果。"
	const denied = "检查不完整，部分操作被权限策略或沙箱拒绝。"
	const failed = "检查不完整，部分工具执行失败。"
	var ended, observed bool
	var issue string
	results := make(map[string]string)
	succeeded := make(map[string]bool)
	for ev := range ss.Backward() {
		if ev.Agent != agent {
			continue
		}
		if !ended {
			var end agentloop.TurnEnd
			if ev.Type == session.TypeTurnEnd && ev.Decode(&end) == nil && end.InputID == input {
				ended = true
			}
			continue
		}
		switch ev.Type {
		case session.TypeTurnEnd:
			return missing
		case session.TypeTurnStart:
			var start agentloop.TurnStart
			if ev.Decode(&start) != nil || start.Input != input {
				return missing
			}
			if issue != "" {
				return issue
			}
			if len(results) != 0 || (requireResult && !observed) {
				return missing
			}
			return ""
		case session.TypeToolResult:
			var result session.ToolResultData
			if ev.Decode(&result) != nil || result.CallID == "" {
				return missing
			}
			switch {
			case result.Denied || result.Blocked:
				results[result.CallID] = denied
			case result.IsError:
				results[result.CallID] = failed
			case result.Parked:
				results[result.CallID] = missing
			default:
				results[result.CallID] = ""
			}
		case session.TypeToolCall:
			var call session.ToolCallData
			if ev.Decode(&call) != nil {
				return missing
			}
			c := call.Call
			outcome, ok := results[c.ID]
			if !ok {
				return missing
			}
			delete(results, c.ID)
			// A later successful retry of this exact operation clears its
			// error. An unrelated successful command cannot clear it.
			key := c.Name + "\x00" + string(c.Args)
			if outcome == "" {
				succeeded[key] = true
				if c.Name != "tool_search" {
					observed = true
				}
			} else if !succeeded[key] && (issue == "" || outcome == denied) {
				issue = outcome
			}
		}
	}
	return missing
}

func completedCheck(ss *session.Session, e agentloop.TurnEndEvent, webhook bool) (status, summary string) {
	text := strings.TrimSpace(e.Text)
	quiet := strings.Trim(text, ".` \n") == Sentinel
	// A webhook can be evaluated solely from the supplied event. Scheduled
	// checks need a fresh observation to support a silent all-clear.
	issue := checkEvidence(ss, e.Agent, e.Input.ID, quiet && !webhook)
	if issue != "" {
		if !quiet && text != "" {
			issue += "\n助手回复：" + text
		}
		return StatusIncomplete, textutil.TruncateBytes(issue, 2000)
	}
	if text == "" {
		return StatusIncomplete, "检查不完整，助手没有返回检查结论。"
	}
	if quiet {
		return StatusQuiet, ""
	}
	return StatusAttention, textutil.TruncateBytes(text, 2000)
}
