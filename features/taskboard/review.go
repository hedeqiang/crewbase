package taskboard

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/session"
)

const maxReviewNote = 2000

type delivery struct {
	parent, child      *session.Session
	run                subagent.SpawnedData
	finish             subagent.FinishedData
	review             subagent.ReviewData
	reviewSeq          int64
	successor          string
	successorReviewSeq int64
}

// A child ID or a task title alone is not evidence of a delivery. In
// particular, forked logs may contain receipts from another conversation.
func (s *Service) delivery(parent, child, member string) (delivery, error) {
	var d delivery
	ss, err := s.sessions.Get(parent)
	if err != nil || ss.Meta().Deleted {
		return d, ErrNotFound
	}
	css, err := s.sessions.Get(child)
	if err != nil || css.Meta().Deleted || css.Meta().Parent != parent {
		return d, ErrNotFound
	}
	d.parent, d.child = ss, css
	for e := range ss.All() {
		switch e.Type {
		case subagent.TypeSpawned:
			var x subagent.SpawnedData
			if e.Decode(&x) != nil || x.ParentSession != parent || x.CallID == "" {
				continue
			}
			if x.ChildSession == child {
				d.run = x
			}
			if x.Revision != nil && x.Revision.Previous == child {
				d.successor, d.successorReviewSeq = x.ChildSession, x.Revision.ReviewSeq
			}
		case subagent.TypeFinished:
			var x subagent.FinishedData
			if e.Decode(&x) == nil && x.ChildSession == child && d.run.Child != "" && d.run.Child == x.Child {
				d.finish = x
			}
		case subagent.TypeReviewed:
			var x subagent.ReviewData
			if e.Decode(&x) == nil && x.ChildSession == child && x.Member == member {
				d.review, d.reviewSeq = x, e.Seq
			}
		}
	}
	if d.finish.StopReason != subagent.StopCompleted {
		return d, errors.New("only completed delegations may be reviewed")
	}
	return d, nil
}

// Recording a decision never starts a model, completes a task or merges code.
func (s *Service) review(parent string, d subagent.ReviewData) (subagent.ReviewData, error) {
	d.Note = strings.TrimSpace(d.Note)
	if d.Decision != "accepted" && d.Decision != "returned" {
		return d, errors.New("expected accepted or returned")
	}
	if utf8.RuneCountInString(d.Note) > maxReviewNote {
		return d, errors.New("review note exceeds 2000 characters")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.delivery(parent, d.ChildSession, d.Member)
	if err != nil {
		return d, err
	}
	if current.review.Decision == d.Decision && current.review.Note == d.Note {
		return current.review, nil
	}
	if current.successor != "" || s.revising[d.ChildSession] {
		return d, errNewRevision
	}
	_, err = current.parent.Append(subagent.TypeReviewed, "", d)
	return d, err
}
