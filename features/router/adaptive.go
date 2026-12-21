package router

import (
	"slices"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// Recent model performance is local to this process. Keep no task content.
type performance struct {
	attempts, tools                      int
	success, toolSuccess, latency, first float64
}

func smooth(prev, x float64, n int) float64 { return prev + (x-prev)/float64(min(n, 8)) }
func success(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

func (r *Router) observe(c *kernel.Context) {
	r.stats = map[string]performance{}
	r.verified = map[qualityKey]quality{}
	agentloop.TurnEnded.Listen(c, r.observeVerification)
	agentloop.AttemptMeasured.Listen(c, func(m agentloop.AttemptMetric) {
		r.mu.Lock()
		defer r.mu.Unlock()
		k := m.Model.Full()
		p := r.stats[k]
		p.attempts++
		p.success = smooth(p.success, success(m.OK), p.attempts)
		p.latency = smooth(p.latency, m.Latency.Seconds(), p.attempts)
		p.first = smooth(p.first, m.First.Seconds(), p.attempts)
		r.stats[k] = p
	})
	agentloop.ToolMeasured.Listen(c, func(m agentloop.ToolMetric) {
		r.mu.Lock()
		defer r.mu.Unlock()
		k := m.Model.Full()
		p := r.stats[k]
		p.tools++
		p.toolSuccess = smooth(p.toolSuccess, success(m.OK), p.tools)
		r.stats[k] = p
	})
}

func (r *Router) manuallyChosen(a *agent.Agent, sid string) bool {
	if sid == "" {
		return false
	}
	store, ok := kernel.Lookup[*session.Store](r.c, session.ServiceKey)
	if !ok {
		return false
	}
	ss, err := store.Get(sid)
	if err != nil {
		return false
	}
	for e := range ss.Backward() {
		if e.Agent == a.ID() && e.Type == session.TypeModelChosen {
			return true
		}
	}
	return false
}

// Score only configured, usable chat models. Metadata comes from the
// in-process catalog, never a network call in the selection path.
func (r *Router) adaptiveModel(a *agent.Agent, in agent.Input, task string) (llm.ModelRef, bool) {
	var best llm.ModelRef
	bestScore := 0.0
	tokens := llm.EstimateTokens(in.Text)
	vision := false
	for i := range in.Attachments {
		at := &in.Attachments[i]
		vision = vision || at.IsImage()
		tokens += llm.EstimateAttachment(at)
	}
	prior, previous := r.recentContext(a, in.Session)
	tokens += prior
	for i, m := range a.Spec().Models {
		if !chatID(m) || !r.allowed(a, m) || !r.usable(m) {
			continue
		}
		info := r.llms.Enrich(m.Provider, []llm.ModelInfo{{ID: m.Model, Provider: m.Provider}})[0]
		// Preserve the configured order when there is no strong signal.
		score := -.08 * float64(i)
		if info.ContextWindow > 0 && tokens > info.ContextWindow*3/4 {
			score -= 4
		}
		if task == TaskLongDoc && info.ContextWindow > 0 {
			score += min(1, float64(info.ContextWindow)/256000)
		}
		if vision && slices.Contains(info.Capabilities, "vision") {
			score += 2
		}
		if task == TaskCode && slices.Contains(info.Capabilities, "tools") {
			score += .6
		}
		r.mu.Lock()
		p := r.stats[m.Full()]
		q := r.verified[qualityKey{a.ID(), task, m.Full()}]
		r.mu.Unlock()
		// Losing an active prefix can cost more than the nominal price difference.
		if m == previous && prior > 0 {
			score += .12
		}
		score += qualityAdjustment(q, info.Pricing)
		if (task == TaskRoutine || task == TaskSummarize) && q.checked == 0 {
			if r.local(m) {
				score += .5
			} else if info.Pricing.Known() {
				score += .5 / (1 + info.Pricing.Input + info.Pricing.Output)
			}
		}
		if p.attempts > 0 {
			score -= min(1, float64(p.attempts)/3) * (2*(1-p.success) + min(.35, p.latency/100) + min(.25, p.first/30))
		}
		if task == TaskCode && p.tools > 0 {
			score -= min(1, float64(p.tools)/3) * (1 - p.toolSuccess)
		}
		if best.Model == "" || score > bestScore {
			best, bestScore = m, score
		}
	}
	return best, best.Model != ""
}

// RetryAllowed prevents the normal all-exhausted fallback from immediately
// reusing a model that explicitly requested a cooldown.
func (r *Router) RetryAllowed(ref llm.ModelRef) (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.exhausted[ref.String()]
	if !ok || !st.retryAfter {
		return 0, true
	}
	wait := st.Until.Sub(r.now())
	return wait, wait <= 0
}
