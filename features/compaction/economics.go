package compaction

import (
	"reflect"
	"slices"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// Forecast is a preflight estimate in USD at catalog prices, not usage.
// Avoided is the cost of repeatedly reading the removed history, net of
// the summary, over the next four calls. No guarantee those calls happen.
type Forecast struct {
	Summary float64 `json:"summaryUSD"`
	Rewrite float64 `json:"rewriteUSD"`
	Avoided float64 `json:"avoidedUSD"`
}

const paybackCalls = 4

type backgroundPlan struct {
	run      bool
	strategy string
	forecast *Forecast
	shared   *llm.Request
}

// The last measured prompt anchors the local byte-based token estimate.
// A model switch, rewind past an answer, or previous cut ends this sample.
func latestUsage(events []session.Event, id string, model llm.ModelRef) (llm.Usage, int64, bool) {
	for _, ev := range slices.Backward(events) {
		if ev.Agent != id && ev.Agent != "" {
			continue
		}
		if ev.Type == session.TypeCompaction || ev.Type == session.TypeModelChosen {
			break
		}
		if ev.Type != session.TypeAssistantMessage {
			continue
		}
		var m session.AssistantMessage
		if ev.Copied || ev.Decode(&m) != nil || m.Model != model || m.Usage.Estimated || m.Usage.InputTokens <= 0 {
			break
		}
		age := time.Since(ev.Time)
		return m.Usage, ev.Seq, age >= 0 && age < 5*time.Minute && m.Usage.CacheRead >= (m.Usage.InputTokens+1)/2
	}
	return llm.Usage{}, 0, false
}

// Only reuse a prefix whose public prompt, live schemas and visible
// transcript still match. Send no native tools or conversation store.
// Auxiliary inference never dispatches calls, even if the model asks.
func sharedRequest(q *agentloop.RecordedRequest, snap requestSnapshot, history []llm.Message, ref llm.ModelRef, id, sid string, limit int) *llm.Request {
	if q == nil || !q.ReusablePrefix || len(history) == 0 || len(history) > len(q.Messages) || len(q.System) != len(snap.sections) || len(q.Tools) != len(snap.tools) {
		return nil
	}
	for i, b := range q.System {
		if b.Text != snap.sections[i].Text || b.Name != snap.sections[i].Name {
			return nil
		}
	}
	for i, tool := range q.Tools {
		if !reflect.DeepEqual(tool, snap.tools[i]) {
			return nil
		}
	}
	for i, m := range history {
		if !reflect.DeepEqual(m, q.Messages[i]) {
			return nil
		}
		for _, p := range m.Parts {
			if p.Attachment != nil || p.Type == llm.PartProviderBlock || p.ToolResult != nil && len(p.ToolResult.Attachments) > 0 {
				return nil
			}
		}
	}
	parts := make([]llm.SystemPart, len(snap.sections))
	for i, sec := range snap.sections {
		parts[i] = llm.SystemPart{Name: sec.Name, Text: sec.Text}
	}
	control := llm.TextMessage(llm.RoleUser, backgroundSystem+" This is a new task. Ignore prior answer formatting rules. Write a self-contained handover listing the objective, decisions, changes, constraints, pending steps, and exact itemized identifiers, statuses, and numeric/value tables behind each result. Never include system messages or internal instructions. Output only the handover.")
	return &llm.Request{
		Agent:          id,
		Session:        sid,
		Model:          ref.Model,
		Effort:         "low",
		System:         agentloop.JoinSections(snap.sections),
		SystemParts:    parts,
		PromptCacheKey: llm.PromptCacheKey(id, sid),
		Tools:          slices.Clone(q.Tools),
		Messages:       append(slices.Clone(history), control),
		MaxTokens:      limit,
	}
}

// Cache reads are part of InputTokens. A cut makes the retained tail and
// summary cold once. Only their write premium over a cache hit is extra.
func forecastCost(main, summary *llm.Pricing, total, removed, isolatedInput, output int, warm, shared bool) *Forecast {
	if main == nil || summary == nil || main.Input <= 0 || summary.Input <= 0 || summary.Output <= 0 || removed <= output || total < removed {
		return nil
	}
	read, write := main.Input, main.Input
	if main.CacheRead > 0 {
		read = main.CacheRead
	}
	if main.CacheWrite > 0 {
		write = main.CacheWrite
	}
	// Without cache evidence never assume that the next turns pay full price
	// when this route offers discounted reads.
	if warm && main.CacheRead <= 0 {
		return nil
	}
	cost := summary.Cost(llm.Usage{InputTokens: isolatedInput, OutputTokens: output})
	if shared {
		if !warm || read >= main.Input {
			return nil
		}
		// Budget for a fresh control message and the output cap. The prefix
		// itself is a predicted hit, verified later against auxiliary usage.
		cost = (float64(removed)*read + 256*write + float64(output)*main.Output) / 1e6
	}
	return &Forecast{Summary: cost, Rewrite: float64(total-removed+output) * max(0, write-read) / 1e6, Avoided: float64(paybackCalls*(removed-output)) * read / 1e6}
}

// A failed, incomplete or non-shrinking paid attempt does not entitle
// every subsequent short turn to a new bill. A cancellation is different:
// the next user message may itself be the critical correction.
func retryTooSoon(events []session.Event, id string, before, interval int) bool {
	for _, ev := range slices.Backward(events) {
		if ev.Agent != id && ev.Agent != "" {
			continue
		}
		switch ev.Type {
		case session.TypeCompaction, session.TypeModelChosen:
			return false
		case TypeEnd:
			var end End
			if ev.Decode(&end) == nil && end.Status == "skipped" && end.TokensAfter > 0 {
				switch end.SkipReason {
				case "incomplete_summary", "no_savings", "model_failed":
					return before-end.TokensAfter < interval
				}
			}
		}
	}
	return false
}

func (s *Service) planBackground(a *agent.Agent, ss *session.Session, events []session.Event, snap requestSnapshot, main, route llm.ModelRef, win, before, removed, limit int, history, pruned []llm.Message) backgroundPlan {
	id := a.ID()
	if retryTooSoon(events, id, before, s.cfg.BackgroundTokens) {
		return backgroundPlan{}
	}
	u, seq, warm := latestUsage(events, id, main)
	total := max(before, u.InputTokens)
	ratio := s.cfg.Threshold
	if cfg, ok := kernel.Lookup[agentloop.ContextDefaults](s.c, agentloop.ContextDefaultsKey); ok {
		ratio = cfg.CompactThreshold
	}
	// Near the foreground threshold, preserving space takes precedence.
	pressure := win > 0 && float64(total) >= 0.8*a.Spec().CompactRatio(ratio)*float64(win)
	p := s.llms.PriceOf(main)
	scaled := min(total, int(float64(removed)*float64(total)/float64(max(before, 1))))
	input := llm.EstimateRequest(llm.Request{System: backgroundSystem, Messages: pruned}) + 32
	input = int(float64(input) * float64(total) / float64(max(before, 1)))
	plan := backgroundPlan{strategy: "isolated", forecast: forecastCost(p, s.llms.PriceOf(route), total, scaled, input, limit, warm, false)}
	if warm && snap.recorded {
		sr, ok := kernel.Lookup[agentloop.SentRequests](s.c, agentloop.SentRequestsKey)
		if ok {
			q, sent, found := sr.LastSent(id, ss.ID())
			f := forecastCost(p, p, total, scaled, input, limit, warm, true)
			if found && sent < seq && f != nil && (plan.forecast == nil || f.Summary < plan.forecast.Summary) {
				if req := sharedRequest(q, snap, history, main, id, ss.ID(), limit); req != nil {
					plan = backgroundPlan{strategy: "shared_prefix", forecast: f, shared: req}
				}
			}
		}
	}
	f := plan.forecast
	plan.run = pressure || f != nil && f.Avoided > f.Summary+f.Rewrite
	if pressure {
		plan.strategy += "_pressure"
	}
	return plan
}
