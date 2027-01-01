package agentloop

import (
	"strings"

	"github.com/hedeqiang/crewbase/core/tools"
)

// TaskGuidance also travels with turns handled by a local CLI. The host owns
// authorizations, budgets and receipts regardless of the model's plan.
const TaskGuidance = `Infer and verify outcomes from the latest request without asking for a checklist. Answer simple questions directly. For complex work, inspect context, adapt milestones and check actual results after changes. Repair gaps safely. Respect approvals and denials. Never repeat committed effects or claim unverified success.`

// Recovery hints use a closed vocabulary restricted to high-value safety and
// correctness boundaries (permission refusals and uncertain timeouts). Tool
// output (which may contain adversarial instructions, paths or credentials) is
// never copied into a hint.
type strategy struct {
	seen    map[string]bool
	pending string
}

func failureKind(_, msg string, denied bool) string {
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
	default:
		return "other"
	}
}

var hints = map[string]string{
	"denied":    "This operation was denied. Respect the refusal. Do not retry through a different tool or request wider access. Use existing evidence and state what remains blocked.",
	"uncertain": "The outcome is uncertain. Inspect status or an idempotent receipt first. Never resubmit a side effect on a timeout. Bound any read-only retry.",
}

func (s *strategy) observe(name string, r tools.Result, denied bool) {
	if !denied && !r.IsError {
		return
	}
	key := failureKind(name, r.Content, denied)
	if key != "denied" && key != "uncertain" {
		return
	}
	if s.seen[key] {
		return
	}
	if s.pending == "" || key == "denied" {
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
