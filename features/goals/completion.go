package goals

import (
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// A tool can request completion, never commit it. A different agent in the
// same channel, replacing the goal, or restarting the host invalidates the
// request. Only a successfully recorded turn/end can promote it.
type completion struct {
	status StatusData
	setSeq int64
	checks []string
}

func structuredCriterion(c string) bool {
	kind, _, ok := strings.Cut(c, ":")
	if !ok {
		return false
	}
	switch kind {
	case "test", "tool", "file", "answer", "json":
		return true
	}
	return false
}

func (s *Service) requestCompletion(ss *session.Session, g *Goal, d StatusData) tools.Result {
	if strings.TrimSpace(d.Summary) == "" {
		return tools.Errorf("Provide a summary of what was achieved.")
	}
	if g.Verify != "" && !d.Verified {
		return tools.Errorf("Goal still open. Complete the requested self-check before setting verified=true. If blocked, use goal_blocked.")
	}
	var checks []string
	for _, c := range g.Criteria {
		if structuredCriterion(c) {
			checks = append(checks, c)
		}
	}
	// Structured criteria require host evidence regardless of any tick in
	// a checkpoint. They will only be recorded if the final check passes.
	d.CompletedCriteria = mergeCriteria(d.CompletedCriteria, checks, g.Criteria)
	g.CompletedCriteria = mergeCriteria(g.CompletedCriteria, d.CompletedCriteria, g.Criteria)
	if missing := remainingCriteria(g); len(missing) > 0 {
		return tools.Errorf("Goal still open. Finish these criteria and list them in completed_criteria: %s", strings.Join(missing, ", "))
	}
	s.pending[ss.ID()] = completion{status: d, setSeq: g.SetSeq, checks: checks}
	return tools.Result{Content: "Goal submitted for verification.", StopTurn: true}
}

func (s *Service) completionChecks(id, sid string) []string {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	p := s.pending[sid]
	if p.status.By != id {
		return nil
	}
	return p.checks
}

func (s *Service) commitCompletion(ss *session.Session, g *Goal, p completion, e agentloop.TurnEndEvent) error {
	if !g.Authorized || e.Status != "completed" || e.StopReason != "stop_turn" {
		return fmt.Errorf("completion requires an authorized successful turn")
	}
	v := e.Verification
	if (v != nil && !v.Passed) || (len(p.checks) > 0 && v == nil) {
		return fmt.Errorf("completion requires acceptance evidence")
	}
	if v != nil {
		p.status.Evidence = v.Evidence
	}
	return s.status(ss, g, p.status)
}
