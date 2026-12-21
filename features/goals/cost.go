package goals

import (
	"slices"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// Only follow explicit delegation edges rooted in this goal. A copied
// receipt in a fork or the late completion of a pre-goal task cannot
// inflate the current goal's cost. Read live work until its receipt lands.
func (s *Service) spend(events []session.Event, id, sid string, after int64, seen map[string]bool, price func(llm.ModelRef, llm.Usage) float64) (int, float64) {
	if seen[sid] {
		return 0, 0
	}
	seen[sid] = true
	var tokens int
	var usd float64
	extras := map[string]bool{}
	pending := map[string]string{}
	for _, e := range events {
		if e.Seq <= after || e.Agent != id {
			continue
		}
		switch e.Type {
		case subagent.TypeSpawned:
			var d subagent.SpawnedData
			if e.Decode(&d) == nil && d.ParentSession == sid && d.Parent == id && d.ChildSession != "" && d.Child != "" {
				pending[d.ChildSession] = d.Child
			}
		case subagent.TypeFinished:
			var d subagent.FinishedData
			if e.Decode(&d) != nil || d.Child == "" || pending[d.ChildSession] != d.Child || d.Receipt == nil || seen[d.ChildSession] {
				continue
			}
			tokens += d.Receipt.Tokens + d.Receipt.NestedTokens
			usd += d.Receipt.USD + d.Receipt.NestedUSD
			seen[d.ChildSession] = true
			delete(pending, d.ChildSession)
		case session.TypeAssistantMessage, agentloop.TypeExtraUsage:
			if model, u, ok := agentloop.ModelUsage(e, extras); ok {
				tokens += u.InputTokens + u.OutputTokens
				usd += price(model, u)
			}
		}
	}
	for childID, child := range pending {
		ss, err := s.session(childID)
		if err != nil || ss.Meta().Parent != sid || ss.Meta().Kind != "subagent" {
			continue
		}
		log := ss.View()
		if ss.Meta().ParentSeq > 0 {
			// Fork renumbers copied events and deliberately omits queued
			// inputs. A teammate may already have replied in the parent.
			// Charge only work after the first new child input.
			first := slices.IndexFunc(log, func(e session.Event) bool {
				return e.Agent == child && e.Type == session.TypeInputQueued
			})
			if first < 0 {
				continue
			}
			log = log[first:]
		}
		t, c := s.spend(log, child, childID, 0, seen, price)
		tokens += t
		usd += c
	}
	return tokens, usd
}

// A running child also checks its originating goal before starting a new
// request. Branches, old goals and independent children have no such gate.
func (s *Service) budgetOwner(ss *session.Session, id string) (*session.Session, *Goal) {
	for depth := 0; depth < 64; depth++ {
		meta := ss.Meta()
		if meta.Kind != "subagent" || meta.Parent == "" {
			g := s.get(ss)
			if g != nil && g.Agent == id {
				return ss, g
			}
			return ss, nil
		}
		parent, err := s.session(meta.Parent)
		if err != nil {
			return ss, nil
		}
		found := false
		for e := range parent.Backward() {
			if e.Type == TypeSet || e.Type == TypeCleared {
				break
			}
			if e.Type != subagent.TypeSpawned {
				continue
			}
			var d subagent.SpawnedData
			if e.Decode(&d) == nil && d.ChildSession == ss.ID() && d.Child == id && d.ParentSession == meta.Parent && d.Parent == e.Agent {
				ss, id, found = parent, d.Parent, true
				break
			}
		}
		if !found {
			break
		}
	}
	return ss, nil
}
