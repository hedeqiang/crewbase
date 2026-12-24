package primary

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
)

// Limit the complete review input, never the prefix of a successful result.
const reviewBytes = 32 << 10

// Never put model-authored failures, provider errors or paths in the overview.
func workIssue(reason string) string {
	switch reason {
	case "submission exceeds verification coverage":
		return "coverage"
	case "review evidence no longer available", "deliverable changed during review":
		return "evidence"
	case "independent review unavailable", "review unavailable":
		return "review"
	case "permission or budget changed", "delegation permission changed":
		return "permission"
	}
	return ""
}

func reportKey(j Job) string {
	if j.ReportAttempt == 0 {
		return j.ID
	}
	return j.ID + "@" + strconv.Itoa(j.ReportAttempt)
}

func (s *Service) validReport(in agent.Input) bool {
	if in.From != "primary-report" || in.ID == "" {
		return false
	}
	keys := strings.Split(strings.TrimPrefix(in.Tag, reportTag), ",")
	matches := make(map[string]bool)
	for _, j := range s.snapshot().Jobs {
		if j.ReportInput == in.ID && j.Session == in.Session && j.Report == "queued" && s.allowedWork(j) {
			matches[reportKey(j)] = true
		}
	}
	for _, k := range keys {
		if !matches[k] {
			return false
		}
	}
	return true
}

func (s *Service) finishReport(e agentloop.TurnEndEvent) {
	if e.Agent != s.a.ID() || !strings.HasPrefix(e.Input.Tag, reportTag) {
		return
	}
	s.delivery.Lock()
	defer s.delivery.Unlock()
	seq := int64(0)
	if e.Status == "completed" && strings.TrimSpace(e.Text) != "" && s.validReport(e.Input) {
		seq = e.AnswerSeq
	}
	if err := s.change(func(d *state) error {
		for i := range d.Jobs {
			j := &d.Jobs[i]
			if j.Session == e.Session && j.ReportInput == e.Input.ID && j.Report == "queued" && j.Status != "cancelled" {
				j.reportDone(seq)
			}
		}
		return nil
	}); err != nil {
		s.c.Log().Warn("cannot record report completion", "err", err)
	}
	s.notifyChange()
}

func (j *Job) reportDone(seq int64) {
	j.Report, j.Pending, j.ReplySeq = "failed", false, seq
	if seq > 0 {
		j.Report = "delivered"
	}
	j.Updated = time.Now()
}

// Reconcile the two crash windows: queue committed before primary state,
// and final reply committed before TurnEnded. A claim or a partial message
// alone is never a delivery receipt. Do not rebill an uncertain attempt.
func (s *Service) restoreReports(boot bool) error {
	sid := s.a.Spec().Session
	wanted := map[string]Job{}
	first := int64(0)
	for _, j := range s.snapshot().Jobs {
		if !j.Background || j.Session != sid || j.Status == "cancelled" || j.Status == "queued" || j.Status == "running" || j.Status == "reviewing" {
			continue
		}
		if j.Pending || j.Report == "queued" || boot && j.Report == "" {
			wanted[reportKey(j)] = j
			if first == 0 || j.Ticket < first {
				first = j.Ticket
			}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	ss, err := s.reg.Sessions().Get(sid)
	if err != nil {
		return err
	}
	inputs := map[string]string{}
	replies := map[string]int64{}
	events := ss.View()
	start := len(events)
	for start > 0 && events[start-1].Seq > first {
		start--
	}
	var turn string
	var answer int64
	for _, ev := range events[start:] {
		if ev.Agent != s.a.ID() {
			continue
		}
		switch ev.Type {
		case session.TypeInputQueued:
			var in agent.Input
			if ev.Decode(&in) != nil || in.From != "primary-report" || !strings.HasPrefix(in.Tag, reportTag) {
				continue
			}
			for _, k := range strings.Split(strings.TrimPrefix(in.Tag, reportTag), ",") {
				if j, ok := wanted[k]; ok && ev.Seq > j.Ticket {
					inputs[k] = in.ID
				}
			}
		case session.TypeTurnStart:
			var st agentloop.TurnStart
			turn, answer = "", 0
			if ev.Decode(&st) == nil && strings.HasPrefix(st.Tag, reportTag) {
				turn = st.Input
			}
		case session.TypeAssistantMessage:
			var msg session.AssistantMessage
			if turn != "" && ev.Decode(&msg) == nil && strings.TrimSpace(msg.Message.Text()) != "" {
				answer = ev.Seq
			}
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			if turn != "" && ev.Decode(&end) == nil && end.InputID == turn && end.Status == "completed" {
				replies[turn] = answer
			}
			turn, answer = "", 0
		}
	}
	active := map[string]bool{s.a.CurrentInput(): true}
	for _, in := range s.a.Queue() {
		active[in.ID] = true
	}
	updates := map[string]Job{}
	for k, j := range wanted {
		id := inputs[k]
		if id == "" && j.Pending {
			continue
		}
		if id != "" && active[id] && replies[id] == 0 {
			if j.ReportInput == id && j.Report == "queued" {
				continue
			}
			j.Report, j.ReportInput, j.Pending = "queued", id, false
		} else {
			j.ReportInput = id
			j.reportDone(replies[id])
		}
		updates[k] = j
	}
	if len(updates) == 0 {
		return nil
	}
	err = s.change(func(d *state) error {
		for i := range d.Jobs {
			j := &d.Jobs[i]
			if u, ok := updates[reportKey(*j)]; ok && j.Status == u.Status && j.Version == u.Version {
				j.Report, j.ReportInput, j.Pending, j.ReplySeq = u.Report, u.ReportInput, u.Pending, u.ReplySeq
			}
		}
		return nil
	})
	if err == nil {
		s.notifyChange()
	}
	return err
}

// Re-report only existing evidence. A retry never dispatches a worker.
func (s *Service) reportAction(b action) (any, error) {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	for _, j := range s.snapshot().Jobs {
		if j.ID != b.ID || j.Version != b.Version || !s.sameScope(j) || j.Status == "cancelled" {
			continue
		}
		if b.Action == "result" {
			ss, err := s.reg.Sessions().Get(j.Session)
			var sub submission
			if err != nil || !j.Reviewed || j.Status != "completed" || !readWorkEvent(ss, j.Submission, submitted, j.ID, &sub) || sub.Version != j.Version {
				return nil, gateway.NotFound()
			}
			return map[string]any{"text": sub.Output, "complete": sub.Complete}, nil
		}
		if !s.allowedWork(j) || j.Report != "failed" || exhausted(s.snapshot()) {
			return nil, gateway.Conflict("report unavailable")
		}
		err := s.change(func(d *state) error {
			for _, r := range d.Jobs {
				if r.Matter == j.Matter && r.Version > j.Version {
					return errors.New("superseded")
				}
			}
			for i := range d.Jobs {
				x := &d.Jobs[i]
				if x.ID == j.ID && x.Report == "failed" && x.Status != "cancelled" {
					x.ReportAttempt++
					x.Report, x.ReportInput, x.Pending, x.Updated = "waiting", "", true, time.Now()
					return nil
				}
			}
			return errors.New("report changed")
		})
		if err != nil {
			return nil, gateway.Conflict("report changed")
		}
		s.notifyChange()
		s.signal()
		return map[string]bool{"ok": true}, nil
	}
	return nil, gateway.NotFound()
}
