package agentloop

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// Loaded names remain callable. Keep a separate set for spending context on
// their schemas: explicit selections and successful calls, never every hit.
type useRecord struct {
	successes int
	last      int64
}

func (p *planState) used(name string, seq int64, success bool) {
	if _, ok := p.loads.First[name]; !ok {
		return
	}
	if p.activity == nil {
		p.activity = make(map[string]useRecord)
	}
	v := p.activity[name]
	v.last = seq
	if success {
		v.successes++
	}
	p.activity[name] = v
}

func (p *planState) coldStart(seq int64) {
	p.cold = seq
	p.frozen = p.activity
	p.activity = nil
}

func (p *planState) trackUsage(e session.Event) {
	switch e.Type {
	case tools.TypeToolsLoaded:
		var d tools.LoadedData
		if e.Decode(&d) == nil && d.Via == tools.ViaSelect {
			for _, n := range d.Names {
				p.used(n, e.Seq, false)
			}
		}
	case session.TypeToolResult:
		if len(p.loads.Order) == 0 {
			return
		}
		// Skip possibly large content and attachments.
		var d struct {
			Name                              string
			IsError, External, Denied, Parked bool
		}
		if e.Decode(&d) == nil && !d.IsError && !d.External && !d.Denied && !d.Parked {
			p.used(d.Name, e.Seq, true)
		}
	case session.TypeRewind:
		// Never let an undone branch seed the next request.
		p.frozen = nil
		p.activity = nil
	}
}

// Freeze the most useful subset at the same boundary as the prompt cache.
// Rank before spending; emit in original order to preserve the stable prefix.
func (p *planState) promotions(now time.Time, available map[string]*tools.Tool, budget int) map[string]bool {
	recent := p.frozen
	if !p.last.IsZero() && now.Sub(p.last) > cacheTTL && !p.justCompacted {
		recent = p.activity
	}
	candidates := slices.Collect(maps.Keys(recent))
	slices.SortFunc(candidates, func(a, b string) int {
		if c := cmp.Compare(recent[b].successes, recent[a].successes); c != 0 {
			return c
		}
		if c := cmp.Compare(recent[b].last, recent[a].last); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	keep := make(map[string]bool)
	for _, name := range candidates {
		if t := available[name]; t != nil {
			n := tools.SchemaTokens([]*tools.Tool{t})
			if n <= budget {
				budget -= n
				keep[name] = true
			}
		}
	}
	return keep
}
