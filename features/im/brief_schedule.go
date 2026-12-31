package im

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// An independent daily claim must survive the eviction of old thread
// bindings. Keep only the latest run for each destination and metric.
type BriefRun struct {
	Day    string `json:"day"`
	Metric string `json:"metric"`
	Chat   string `json:"chat"`
	State  string `json:"state"`
}
type briefLedger struct {
	mu   sync.Mutex
	runs []BriefRun
	path string
}

func (g *Gateway) loadRuns() error {
	l := &g.daily
	l.path = filepath.Join(g.cfg.StateDir, "im-"+safeFile(g.name)+"-briefs.json")
	data, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &l.runs) != nil || l.runs == nil {
		return errors.New("invalid brief ledger")
	}
	for i, r := range l.runs {
		if r.State == "preparing" || r.State == "pending" {
			l.runs[i].State = "interrupted"
		}
	}
	return nil
}

func (g *Gateway) BriefRuns() []BriefRun {
	g.daily.mu.Lock()
	defer g.daily.mu.Unlock()
	return append([]BriefRun(nil), g.daily.runs...)
}

func (g *Gateway) recordRun(s brief.Scope, state string) bool {
	if s.Day == "" {
		return false
	}
	l := &g.daily
	l.mu.Lock()
	defer l.mu.Unlock()
	next := append([]BriefRun(nil), l.runs...)
	i := 0
	for ; i < len(next); i++ {
		r := next[i]
		if r.Metric == s.Metric && r.Chat == s.Chat {
			break
		}
	}
	if state == "preparing" {
		if i < len(next) && next[i].Day >= s.Day {
			return false
		}
		if i == len(next) {
			next = append(next, BriefRun{})
		}
	} else if i == len(next) || next[i].Day != s.Day {
		return false
	}
	next[i] = BriefRun{Day: s.Day, Metric: s.Metric, Chat: s.Chat, State: state}
	data, err := json.Marshal(next)
	if err == nil {
		err = atomicfile.WriteFile(l.path, data, 0600)
	}
	if err != nil {
		g.log.Warn("saving brief schedule", "err", err)
		return false
	}
	l.runs = next
	return true
}

func (g *Gateway) watchBriefs(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		if g.Status().Connected {
			if _, ready := kernel.Lookup[brief.Source](g.c, "datasources"); ready {
				g.resumeBriefs()
			}
		}
		g.runDueBriefs()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (g *Gateway) runDueBriefs() {
	ds, ok := kernel.Lookup[brief.Planner](g.c, "datasources")
	if !ok {
		return
	}
	a, ok := g.defaultAgent()
	if !ok {
		return
	}
	now := g.now()
	for _, s := range ds.DueBriefs(g.name, a.ID(), now) {
		if !s.Valid() || s.Gateway != g.name || s.Agent != a.ID() || s.Day != brief.Date(now) || s.Version == "" || !g.allowsChat(s.Chat) || !g.cfg.ChatAgents[s.Chat].Allows(s.Agent) || !g.recordRun(s, "preparing") {
			continue
		}
		// A scheduled post has no inbound parent. Never pass a synthetic
		// message ID to the platform, even on retries.
		in := Inbound{Chat: s.Chat}
		b, err := g.conversation(in, a, false)
		if err != nil || g.saveBindings() != nil {
			g.recordRun(s, "failed")
			continue
		}
		g.startBrief(in, a, b, s, "")
	}
}
