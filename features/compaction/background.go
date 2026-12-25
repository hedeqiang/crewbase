package compaction

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// Stop spending tokens on an obsolete candidate as soon as possible. A
// provider may still finish, so commit also checks the event sequence.
func (s *Service) cancelStale(ev session.Appended) {
	switch ev.Event.Type {
	case session.TypeInputQueued, session.TypeUserMessage, session.TypeRewind, session.TypeModelChosen:
		if cancel, ok := s.background.Load(ev.Session); ok {
			cancel.(context.CancelFunc)()
		}
	}
}

// Only an agent's own direct conversation can trigger a speculative bill.
// Never promote a one-time model override into an automatic route.
func (s *Service) eligible(a *agent.Agent, ss *session.Session, ref llm.ModelRef) bool {
	sp, m := a.Spec(), ss.Meta()
	return !sp.Ephemeral && sp.LocalAgent == "" && sp.Host == "" && sp.Session == ss.ID() &&
		!m.Deleted && m.Kind == "agent" && m.Parent == "" && len(m.SourceTeams) == 0 &&
		len(m.Agents) == 1 && m.Agents[0] == a.ID() && !a.Paused() &&
		slices.ContainsFunc(sp.Models, func(r llm.ModelRef) bool { return r.Provider == ref.Provider && r.Model == ref.Model }) && !s.llms.ModelOff(ref)
}

func (s *Service) afterTurn(e agentloop.TurnEndEvent) {
	if e.Status != "completed" || strings.TrimSpace(e.Text) == "" || e.Input.Tag != "" || e.Input.Remote != "" || e.Input.LocalAgent != "" || e.Input.Model != nil {
		return
	}
	a, ok := s.agents.Get(e.Agent)
	if !ok || a.Spec().Session != e.Session {
		return
	}
	ss, err := a.Session()
	if err != nil || ss.ID() != e.Session {
		return
	}
	seq := ss.LastSeq()
	s.c.Go(func(ctx context.Context) {
		// Let the queue settle. Neither the debounce nor the model call holds
		// the agent queue or the lock used for overflow/manual compaction.
		select {
		case <-ctx.Done():
			return
		case <-time.After(750 * time.Millisecond):
		}
		if !a.Idle() || historyTip(ss, seq) < 0 {
			return
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if _, busy := s.background.LoadOrStore(ss.ID(), cancel); busy {
			return
		}
		defer s.background.Delete(ss.ID())
		ref := s.currentModel(a, ss.View())
		if !s.eligible(a, ss, ref) {
			return
		}
		_, err := s.compactAt(ctx, a, ss, ref, "background", seq)
		if err != nil && ctx.Err() == nil && !errors.Is(err, session.ErrSessionChanged) && !errors.Is(err, ErrNothingToCompact) {
			s.c.Log().Warn("background compaction", "agent", a.ID(), "err", err)
		}
	})
}

// Title generation updates metadata asynchronously. Advance over those
// events only. Recheck audience and retirement before the conditional write.
func historyTip(ss *session.Session, seq int64) int64 {
	for _, ev := range ss.Since(seq) {
		if ev.Type != "session/meta" {
			return -1
		}
		seq = ev.Seq
	}
	return seq
}

// Scheduled compaction has no overflow emergency. Never split the latest
// turn or reduce the amount the owner asked us to retain verbatim.
func backgroundCut(events []session.Event, id string, after int64, keep int) (int64, bool) {
	var cut int64
	for _, c := range Cuts(events, id, after) {
		if c.Turn && c.Kept >= keep {
			cut = c.Upto
		}
	}
	return cut, cut > after
}
