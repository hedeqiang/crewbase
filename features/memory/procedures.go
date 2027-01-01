package memory

import (
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/internal/semantic"
)

// A private, non-executable skill. Only a bounded vocabulary of observed
// operations is retained. Never store commands, paths, values, tool text,
// model-authored instructions or permission grants in these records.
type procedure struct {
	Session, Scope, Project string
	Topics, Steps           []string
	Successes, Failures     int
	Updated                 time.Time
}

var operations = map[string]string{
	"locate":    "locate relevant inputs with a targeted search",
	"inspect":   "inspect sources before deciding what to change",
	"change":    "make the requested change only within the authorized scope",
	"readback":  "re-open the result and compare it with the original inputs",
	"verify":    "check the outcome against the final tool results",
	"recompute": "independently recompute from the source before finalizing",
	"refresh":   "refresh stale context before preparing an edit",
}

func procedureSteps(events []session.Event, id, input string, hostReadback bool) []string {
	var steps []string
	add := func(s string) {
		if !slices.Contains(steps, s) {
			steps = append(steps, s)
		}
	}
	active, changed := false, false
	for _, ev := range events {
		if ev.Agent != id {
			continue
		}
		switch ev.Type {
		case session.TypeTurnStart:
			var ts agentloop.TurnStart
			active = ev.Decode(&ts) == nil && ts.Input == input
		case session.TypeInject:
			var d session.InjectData
			if active && ev.Decode(&d) == nil && d.Source == "verify" {
				add("recompute")
			}
		case session.TypeToolResult:
			var d session.ToolResultData
			if !active || ev.Decode(&d) != nil || d.External || d.Denied || d.Parked || d.Blocked {
				continue
			}
			if d.IsError {
				if d.Name == "edit_file" {
					add("refresh")
				}
				continue
			}
			switch d.Name {
			case "glob_files", "grep_search":
				add("locate")
			case "read_file", "read_batch":
				if changed {
					add("readback")
				} else {
					add("inspect")
				}
			case "edit_file", "write_file":
				changed = true
				add("change")
				steps = slices.DeleteFunc(steps, func(x string) bool { return x == "readback" || x == "verify" })
			case "bash":
				if changed {
					add("verify")
				}
			}
		}
	}
	// A byte-for-byte comparison by the host is stronger than inferring
	// verification from the mere presence of a subsequent tool call.
	if hostReadback && changed {
		add("readback")
	}
	if !slices.Contains(steps, "inspect") || !slices.Contains(steps, "readback") && !slices.Contains(steps, "verify") {
		return nil
	}
	return steps
}

func (f *personalFile) matchProcedure(project string, topics []string) int {
	best, score := -1, 0
	for i, item := range f.Procedures {
		if item.Project != project || item.Failures >= 2 || item.Successes == 0 {
			continue
		}
		shared := 0
		for _, topic := range topics {
			if slices.Contains(item.Topics, topic) {
				shared++
			}
		}
		if shared == 0 || shared*2 < max(len(topics), len(item.Topics)) {
			continue
		}
		rank := 10*shared + min(item.Successes, 4) - item.Failures*3
		if rank >= score {
			best, score = i, rank
		}
	}
	return best
}

func (f *personalFile) guidance(project, query string) string {
	i := f.matchProcedure(project, semantic.Describe(query).Topics)
	if i < 0 {
		return ""
	}
	var lines []string
	for _, k := range f.Procedures[i].Steps {
		if line := operations[k]; line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\nA verified approach from similar private work in this project, advisory only. Use applicable steps within the current request and permissions: " + strings.Join(lines, " → ") + "."
}

// Replace the route after a corrected run. A blocked route loses rank and
// stops being offered after two failures. New success can establish it again.
func (f *personalFile) evolve(p procedure, pass bool) bool {
	if !pass {
		i := f.matchProcedure(p.Project, p.Topics)
		if i < 0 {
			return false
		}
		f.Procedures[i].Failures++
		return true
	}
	if len(p.Steps) == 0 || len(p.Topics) == 0 || p.Scope == "" {
		return false
	}
	p.Successes = 1
	f.Procedures = slices.DeleteFunc(f.Procedures, func(old procedure) bool {
		if old.Project != p.Project || !slices.Equal(old.Topics, p.Topics) {
			return false
		}
		if slices.Equal(old.Steps, p.Steps) {
			p.Successes += old.Successes
		}
		return true
	})
	f.Procedures = append(f.Procedures, p)
	if len(f.Procedures) > 24 {
		f.Procedures = slices.Clone(f.Procedures[len(f.Procedures)-24:])
	}
	return true
}

func (s *personalService) learnProcedure(e agentloop.TurnEndEvent) {
	in := e.Input
	if in.Agent != e.Agent || in.Session != e.Session || in.Remote != "" || in.Tag != "" || len(e.Joined) > 0 || !candidateInput(in.Text) || e.Verification == nil {
		return
	}
	pass := e.Status == "completed" && e.Verification.Passed && e.Verification.Reviewed
	if !pass && (e.Status != "blocked" || !e.Verification.Retryable) {
		return
	}
	a, ok := s.agents.Get(in.Agent)
	if !ok {
		return
	}
	ss, err := s.agents.Sessions().Get(e.Session)
	if err != nil {
		return
	}
	p := procedure{Project: projectKey(a), Topics: semantic.Describe(in.Text).Topics, Updated: time.Now().UTC(), Session: e.Session, Scope: s.agents.ConversationScope(e.Agent, e.Session)}
	if len(p.Topics) == 0 {
		return
	}
	if pass {
		p.Steps = procedureSteps(ss.View(), e.Agent, in.ID, e.Verification.HostReadback)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.eligible(in) || p.Project != projectKey(a) {
		return
	}
	key := s.ownerKey(in)
	f, err := s.read(e.Agent, key)
	if err != nil || f.Paused || !in.Queued.After(f.Fence) || !f.evolve(p, pass) {
		return
	}
	if err := s.write(in.Agent, key, f); err != nil {
		s.c.Log().Warn("private procedure write failed", "agent", in.Agent, "err", err)
	}
}
