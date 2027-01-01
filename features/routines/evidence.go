package routines

import (
	"encoding/json"
	"strings"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/textutil"
)

// Older logs kept a 2000-byte preview. Reconstruct it only when the final
// message belongs to this completed input and reproduces that exact preview.
// This changes the local projection only, never history or delivery.
func restoreSummary(run *Run, answer, end session.Event) {
	if run.Input == "" || len(run.Summary) < 2000 || len(run.Summary) > 2000+len(textutil.Ellipsis) ||
		!strings.HasSuffix(run.Summary, textutil.Ellipsis) || answer.Seq >= end.Seq {
		return
	}
	var finish agentloop.TurnEnd
	var msg session.AssistantMessage
	if end.Decode(&finish) != nil || finish.Status != "completed" || finish.InputID != run.Input || answer.Decode(&msg) != nil {
		return
	}
	body := strings.TrimSpace(msg.Message.FinalText())
	switch run.Status {
	case StatusIncomplete:
		header, _, ok := strings.Cut(run.Summary, "\n助手回复：")
		if !ok {
			return
		}
		body = header + "\n助手回复：" + body
	case StatusAttention:
	default:
		return
	}
	if textutil.TruncateBytes(body, 2000) == run.Summary {
		run.Summary = body
	}
}

// Collect references from successful calls, never from assistant text. An
// unresolved reference must fail closed if we try to export the report.
type reportSources map[string]bool

func (refs reportSources) record(call session.ToolCallData) {
	switch call.Call.Name {
	case "ds_query", "ds_metric", "ds_describe", "ds_list_targets", "ds_search_schema":
		var args struct {
			Datasource string `json:"datasource"`
		}
		if json.Unmarshal(call.Call.Args, &args) != nil {
			refs[""] = true
			return
		}
		refs[args.Datasource] = true
	}
}

// Never use raw tool output in notifications. Only inspect host-recorded
// outcomes between this input's turn boundaries, even for overlapping webhooks.
func checkEvidence(ss *session.Session, agent, input string, requireResult bool, refs reportSources) string {
	const missing = "检查不完整，本次执行缺少可核对的工具结果。"
	const denied = "检查不完整，部分操作被权限策略或沙箱拒绝。"
	const sourceDenied = "检查不完整，部分数据源或项目未获授权。请核对执行助手与数据源的访问范围。"
	const failed = "检查不完整，部分工具执行失败。"
	var ended, observed bool
	// An incomplete log cannot establish which sources supplied the report.
	matched := false
	defer func() {
		if !matched {
			refs[""] = true
		}
	}()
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
			matched = len(results) == 0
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
			case result.IsError && strings.HasPrefix(result.Name, "ds_") && strings.Contains(result.Content, "not authorized"):
				results[result.CallID] = sourceDenied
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
				refs.record(call)
				succeeded[key] = true
				if c.Name != "tool_search" && c.Name != "task_plan" && c.Name != "skill_load" {
					observed = true
				}
			} else if !succeeded[key] && (issue == "" || outcome == sourceDenied || outcome == denied && issue != sourceDenied) {
				issue = outcome
			}
		}
	}
	return missing
}

func completedCheck(ss *session.Session, e agentloop.TurnEndEvent, webhook bool, refs reportSources) (status, summary string) {
	text := strings.TrimSpace(e.Text)
	quiet := strings.Trim(text, ".` \n") == Sentinel
	// A webhook can be evaluated solely from the supplied event. Scheduled
	// checks need a fresh observation to support a silent all-clear.
	issue := checkEvidence(ss, e.Agent, e.Input.ID, quiet && !webhook, refs)
	if issue != "" {
		if !quiet && text != "" {
			issue += "\n\n" + text
		}
		return StatusIncomplete, issue
	}
	if text == "" {
		return StatusIncomplete, "检查不完整，助手没有返回检查结论。"
	}
	if quiet {
		return StatusQuiet, ""
	}
	return StatusAttention, text
}
