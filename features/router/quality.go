package router

import (
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

type qualityKey struct{ agent, task, model string }
type quality struct {
	checked int
	pass    float64
}

// Transport success is not task success. Attribute only single-model turns
// with explicit evidence; permission denials and user interruptions are not
// quality labels. Never retain task contents or evidence in the router.
func (r *Router) observeVerification(e agentloop.TurnEndEvent) {
	v := e.Verification
	if v == nil || (e.Status != "completed" && e.Status != "blocked") || !v.Passed && !v.Retryable || e.Session == "" {
		return
	}
	store, ok := kernel.Lookup[*session.Store](r.c, session.ServiceKey)
	if !ok {
		return
	}
	ss, err := store.Get(e.Session)
	if err != nil {
		return
	}
	for ev := range ss.Backward() {
		if ev.Agent != e.Agent {
			continue
		}
		if ev.Type == session.TypeModelSwitched {
			return
		}
		if ev.Type != session.TypeTurnStart {
			continue
		}
		var ts agentloop.TurnStart
		if ev.Decode(&ts) != nil || ts.Input != e.InputID || ts.Model.Provider == "" {
			return
		}
		key := qualityKey{e.Agent, Classify(e.Input), ts.Model.Full()}
		r.mu.Lock()
		q := r.verified[key]
		q.checked++
		q.pass = smooth(q.pass, success(v.Passed && e.Status == "completed"), q.checked)
		r.verified[key] = q
		r.mu.Unlock()
		return
	}
}

// Cost only breaks ties after repeated evidence. A lower price can never
// cancel even one recent failed verification, nor the context/vision guards.
func qualityAdjustment(q quality, p *llm.Pricing) float64 {
	if q.checked == 0 {
		return 0
	}
	score := -2 * min(1, float64(q.checked)/4) * (1 - q.pass)
	if q.checked >= 4 && q.pass >= .95 && p.Known() {
		score += .11 / (1 + p.Input + p.Output)
	}
	return score
}

// StepStart already contains the planned system, history, attachments and
// tools. Reuse this lower bound without rendering plugins or doing network IO.
func (r *Router) recentContext(a *agent.Agent, id string) (int, llm.ModelRef) {
	var none llm.ModelRef
	if id == "" || r.c == nil {
		return 0, none
	}
	store, ok := kernel.Lookup[*session.Store](r.c, session.ServiceKey)
	if !ok {
		return 0, none
	}
	ss, err := store.Get(id)
	if err != nil {
		return 0, none
	}
	for ev := range ss.Backward() {
		if ev.Agent != a.ID() {
			continue
		}
		switch ev.Type {
		case session.TypeCompaction, session.TypeRewind:
			return 0, none
		case session.TypeStepStart:
			var step agentloop.StepStart
			if ev.Decode(&step) != nil {
				return 0, none
			}
			if r.now().Sub(ev.Time) > 5*time.Minute {
				return step.ContextTokens, none
			}
			return step.ContextTokens, step.Model
		}
	}
	return 0, none
}
