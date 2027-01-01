package agentloop

import (
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// TypeExtraUsage is a turn-local cost record, not a message. Global usage
// consumes ExtraCallEnded separately and must not add this event again.
const TypeExtraUsage = "llm/auxiliary-usage"

func (l *loop) recordExtraUsage(c llm.ExtraCall) {
	// Only synchronous operations that belong to the active turn. A
	// background title or suggestion may finish during a different turn.
	if c.Purpose != "attempt" && c.Purpose != "compaction" && c.Purpose != "verification" {
		return
	}
	if c.ID == "" || c.Agent == "" || c.Session == "" || c.Usage.InputTokens+c.Usage.OutputTokens == 0 {
		return
	}
	ss, err := l.agents.Sessions().Get(c.Session)
	if err != nil {
		return
	}
	for e := range ss.Backward() {
		if e.Agent != c.Agent {
			continue
		}
		switch e.Type {
		case session.TypeTurnEnd, session.TypeRewind:
			return
		case session.TypeTurnStart:
			var turn TurnStart
			if e.Decode(&turn) != nil || turn.Input == "" || (c.InputID != "" && c.InputID != turn.Input) {
				return
			}
			c.InputID = turn.Input
			if _, err := ss.Append(TypeExtraUsage, c.Agent, c); err != nil {
				l.c.Log().Warn("recording extra turn usage", "agent", c.Agent, "err", err)
			}
			return
		}
	}
}

// ModelUsage reads usage from a main reply or a charge that did not
// produce one. seen is local to the accounting pass. Forks can contain
// events copied from another session and must not rebill them.
func ModelUsage(e session.Event, seen map[string]bool) (llm.ModelRef, llm.Usage, bool) {
	if e.Copied {
		return llm.ModelRef{}, llm.Usage{}, false
	}
	switch e.Type {
	case session.TypeAssistantMessage:
		var row struct {
			Model       llm.ModelRef
			Usage       llm.Usage
			Arena, Stop string
		}
		if e.Decode(&row) == nil && row.Arena == "" && !session.PartialReply(row.Stop, row.Usage) {
			return row.Model, row.Usage, true
		}
	case TypeExtraUsage:
		var extra llm.ExtraCall
		if e.Decode(&extra) == nil && extra.ID != "" && extra.Session == e.Session && extra.Agent == e.Agent && !seen[extra.ID] {
			seen[extra.ID] = true
			return extra.Model, extra.Usage, true
		}
	}
	return llm.ModelRef{}, llm.Usage{}, false
}
