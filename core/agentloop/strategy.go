package agentloop

import (
	"strings"

	"github.com/hedeqiang/crewbase/core/tools"
)

// TaskGuidance also travels with turns handled by a local CLI. The host owns
// authorizations, budgets and receipts regardless of the model's plan.
const TaskGuidance = `Infer and verify outcomes from the latest request without asking for a checklist. Answer simple questions directly. For complex work, inspect context, adapt milestones and check actual results after changes. Repair gaps safely. Respect approvals and denials. Never repeat committed effects or claim unverified success.`

// Recovery hints use a closed vocabulary. Tool output (which may contain
// adversarial instructions, paths or credentials) is never copied into a hint.
type strategy struct {
	seen    map[string]bool
	reads   int
	changed bool
	pending string
}

func failureKind(name, msg string, denied bool) string {
	s := strings.ToLower(msg)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case denied || has("permission denied", "not permitted", "not authorized", "forbidden", "拒绝", "无权限"):
		return "denied"
	case has("timed out", "timeout", "deadline exceeded", "超时", "connection reset", "rate limit", "429"):
		return "uncertain"
	case has("command not found", "executable file not found", "not installed", "module not found", "cannot find module", "缺少依赖"):
		return "dependency"
	case has("no such file", "does not exist", "file not found", "not a directory", "路径不存在", "找不到文件"):
		return "path"
	case name == "edit_file" || has("read it first", "must read", "has changed", "conflict"):
		return "stale"
	case has("invalid argument", "invalid parameter", "invalid json", "missing required", "unknown tool", "tool not found", "参数"):
		return "schema"
	case name == "bash" || has("test failed", "assertion", "compile", "测试失败"):
		return "diagnose"
	default:
		return "other"
	}
}

var hints = map[string]string{
	"empty":      "No hits in this search. Check the search root, use a shorter distinctive term or search by filename. Try the project's own terminology.",
	"narrow":     "Results were truncated. Scope the search by module, file type or exact symbol, then read just the relevant ranges. Inspect the caller and a related test together when available.",
	"plan":       "Check the final change with a focused read-back or test. Update any active plan with what actually passed and address remaining milestones.",
	"denied":     "This operation was denied. Respect the refusal. Do not retry through a different tool or request wider access. Use existing evidence and state what remains blocked.",
	"uncertain":  "The outcome is uncertain. Inspect status or an idempotent receipt first. Never resubmit a side effect on a timeout. Bound any read-only retry.",
	"dependency": "Check the project's runtime, lockfile and installed commands. Prefer an available project-local equivalent. Do not install anything without permission.",
	"path":       "Check the working directory and locate the target with a focused listing or search. Read the discovered path before changing it.",
	"stale":      "Re-read the current target and locate a unique span. Preserve intervening changes and apply the smallest valid edit.",
	"schema":     "Inspect available tools and required parameters. Correct the call shape or choose a supported operation.",
	"diagnose":   "Isolate the first failing assertion or diagnostic. Inspect the relevant source, fix its cause and rerun the narrowest reproducer before broader checks.",
	"other":      "Compare the failed operation with the last successful observation. Test a different hypothesis with a safe read before attempting another change.",
	"explore":    "Summarize what the reads establish internally. Identify the one remaining unknown, narrow the next lookup or proceed with the evidence already found. Update any active plan.",
	"check":      "Check the resulting state against the request. Use a focused read-back or test after the final edit. If further edits are needed, update the remaining plan.",
}

func (s *strategy) observe(name string, r tools.Result, denied bool) {
	var key string
	switch {
	case denied || r.IsError:
		key = failureKind(name, r.Content, denied)
	case (name == "grep_search" || name == "glob_files") && strings.Contains(r.Content, "(no matches)"):
		key = "empty"
	case (name == "grep_search" || name == "glob_files" || name == "read_file") && strings.Contains(r.Content, "truncated"):
		key = "narrow"
	case name == "read_file" || name == "read_batch" || name == "grep_search" || name == "glob_files":
		s.reads++
		if s.reads >= 4 && !s.changed {
			key = "explore"
		}
	case name == "write_file" || name == "edit_file":
		if s.reads > 0 && s.seen["explore"] {
			key = "plan"
		} else {
			key = "check"
		}
		s.changed = true
	}
	if key == "" || s.seen[key] {
		return
	}
	if s.pending == "" || key == "denied" || r.IsError && s.pending != "denied" {
		s.pending = key
	}
}

func (s *strategy) next() string {
	key := s.pending
	s.pending = ""
	if key == "" {
		return ""
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[key] = true
	return "[Strategy/" + key + "] " + hints[key]
}
