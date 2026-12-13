package taskboard

import (
	"errors"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
)

// Review only records what the member decided about this run. It cannot
// complete a task, merge a worktree, approve a tool or initiate a retry.
func (s *Service) review(parent string, d subagent.ReviewData) (subagent.ReviewData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.Decision != "accepted" && d.Decision != "returned" {
		return d, errors.New("expected accepted or returned")
	}
	ss, err := s.sessions.Get(parent)
	if err != nil || ss.Meta().Deleted {
		return d, ErrNotFound
	}
	child, err := s.sessions.Get(d.ChildSession)
	if err != nil || child.Meta().Deleted || child.Meta().Parent != parent {
		return d, ErrNotFound
	}

	// Forked logs may include another conversation's receipts.
	var spawn subagent.SpawnedData
	var complete bool
	var previous string
	for e := range ss.All() {
		switch e.Type {
		case subagent.TypeSpawned:
			var x subagent.SpawnedData
			if e.Decode(&x) == nil && x.ParentSession == parent && x.ChildSession == d.ChildSession && x.CallID != "" {
				spawn = x
			}
		case subagent.TypeFinished:
			var x subagent.FinishedData
			if e.Decode(&x) == nil && x.ChildSession == d.ChildSession && spawn.Child != "" && spawn.Child == x.Child {
				complete = x.StopReason == subagent.StopCompleted
			}
		case subagent.TypeReviewed:
			var x subagent.ReviewData
			if e.Decode(&x) == nil && x.ChildSession == d.ChildSession && x.Member == d.Member {
				previous = x.Decision
			}
		}
	}
	if !complete {
		return d, errors.New("only completed delegations may be reviewed")
	}
	if previous == d.Decision {
		return d, nil
	}
	_, err = ss.Append(subagent.TypeReviewed, "", d)
	return d, err
}
