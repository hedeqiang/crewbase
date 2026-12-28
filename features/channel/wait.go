package channel

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// TypeWait records that a member waits for another one's result: "@Kai
// fix it, @Lan write the note about it" starts both at once, and Lan's part
// can only be done after Kai's.
const TypeWait = "channel/wait"

// Wait is the payload of channel/wait.
type Wait struct {
	For    string `json:"for"`
	Thread int64  `json:"thread,omitempty"`
	// The permission ceiling of the turn that waits, for the one that
	// continues it.
	Mode           string `json:"mode,omitempty"`
	OwnerConfirmed bool   `json:"ownerConfirmed,omitempty"`
	// Cancelled takes back the wait before: there is nothing to wait for.
	Cancelled bool `json:"cancelled,omitempty"`
}

type openWait struct {
	Wait
	waiter string
	ended  bool // the turn that called the tool has ended
}

// foldWaits reads the waits from the log: those still open, and those that
// the turn/end of input ended.
func foldWaits(ss *session.Session, input string) (open map[string]*openWait, done []*openWait) {
	open = map[string]*openWait{}
	threads := map[string]int64{}
	for _, e := range ss.Events() {
		switch e.Type {
		case TypeWait:
			var w Wait
			if e.Decode(&w) != nil {
				continue
			}
			if delete(open, e.Agent); !w.Cancelled {
				open[e.Agent] = &openWait{Wait: w, waiter: e.Agent}
			}
		case TypeHandover:
			var h Handover
			if e.Decode(&h) == nil {
				delete(open, h.To) // it starts them already
			}
		case session.TypeTurnStart:
			var t turnStart
			if e.Decode(&t) == nil {
				threads[e.Agent] = t.Thread
			}
		case session.TypeTurnEnd:
			var te agentloop.TurnEnd
			if e.Decode(&te) != nil || te.Status == agentloop.StatusInterrupted {
				continue
			}
			if w := open[e.Agent]; w != nil {
				if !w.ended {
					w.ended = true
					continue // it only said that it waits: nobody's result yet
				}
				delete(open, e.Agent) // it went on for another reason
			}
			for _, w := range open {
				if w.For != e.Agent || w.Thread != threads[e.Agent] {
					continue
				}
				switch te.Status {
				case "completed":
					if te.InputID == input {
						done = append(done, w)
					}
					delete(open, w.waiter)
				case "cancelled", "rejected":
					delete(open, w.waiter)
				}
			}
		}
	}
	slices.SortFunc(done, func(a, b *openWait) int { return strings.Compare(a.waiter, b.waiter) })
	return open, done
}

// working reports whether a member has a turn running or queued here.
func working(ss *session.Session, a *agent.Agent) bool {
	if slices.ContainsFunc(a.Queue(), func(in agent.Input) bool { return in.Session == ss.ID() }) {
		return true
	}
	// Claim sets CurrentInput as it pops the queue, before input/claimed
	// reaches the log. The earlier input/queued already identifies its
	// channel. Conversely, turn/end closes it before CurrentInput clears.
	current := a.CurrentInput()
	if current == "" {
		return false
	}
	for e := range ss.Backward() {
		if e.Agent != a.ID() {
			continue
		}
		switch e.Type {
		case session.TypeInputQueued, session.TypeInputClaimed:
			var in struct{ ID string }
			if e.Decode(&in) == nil && in.ID == current {
				return true
			}
		case session.TypeTurnStart, session.TypeTurnEnd:
			var turn struct{ Input string }
			if e.Decode(&turn) == nil && turn.Input == current {
				return e.Type == session.TypeTurnStart
			}
		}
	}
	return false
}

func (s *Service) wait(ss *session.Session, waiter, member string, w Wait) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(ss.Meta().Agents, member) {
		id := s.memberHandles(ss)[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(member), "@"))]
		if id == "" {
			return "", fmt.Errorf("%s is not a unique member of this channel", member)
		}
		member = id
	}
	a, ok := s.agents.Get(member)
	if !ok || member == waiter {
		return "", fmt.Errorf("cannot wait for %s", member)
	}
	open, _ := foldWaits(ss, "")
	for id, n := member, 0; open[id] != nil && n <= len(open); n++ {
		if id = open[id].For; id == waiter {
			return "", fmt.Errorf("%s is waiting for you: do your part", a.Spec().Name)
		}
	}
	w.For = member
	if _, err := ss.Append(TypeWait, waiter, w); err != nil {
		return "", err
	}
	if !working(ss, a) {
		w.Cancelled = true
		_, err := ss.Append(TypeWait, waiter, w)
		if err == nil {
			err = fmt.Errorf("%s is not working on anything here. What they have posted is in the channel: use that, or tell the person what is missing", a.Spec().Name)
		}
		return "", err
	}
	return a.Spec().Name, nil
}

// wakeWaiting starts the members that waited for the turn that ended.
func (s *Service) wakeWaiting(ev agentloop.TurnEndEvent) {
	ss, err := s.channel(ev.Session)
	if err != nil {
		return
	}
	if _, ok := ss.Last(TypeWait); !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if State(ss) == StateArchived {
		return
	}
	_, done := foldWaits(ss, ev.Input.ID)
	name := ev.Agent
	if a, ok := s.agents.Get(ev.Agent); ok {
		name = a.Spec().Name
	}
	for _, w := range done {
		a, ok := s.agents.Get(w.waiter)
		if !ok || !slices.Contains(ss.Meta().Agents, w.waiter) {
			continue
		}
		if _, err := a.Enqueue(agent.Input{
			Session: ss.ID(), Thread: w.Thread, From: name, Mode: w.Mode, OwnerConfirmed: w.OwnerConfirmed,
			Text: handoverPrefix + name + " finished the part you were waiting for; the result is in the channel above. Do your part of the request now.",
		}); err != nil {
			s.c.Log().Warn("channel: could not start the waiting member", "channel", ss.ID(), "agent", w.waiter, "err", err)
		}
	}
}

func (s *Service) waitTool() *tools.Tool {
	return &tools.Tool{
		Name: "wait_for_member",
		Description: "Wait for another member of this channel whose result your part of the request needs, while they are still working on it. " +
			"First say in one short sentence what you wait for. This ends your turn; you are started again as soon as they are done.",
		Params:       tools.Schema(map[string]any{"member": tools.Prop("string", "agent id or name of the member you wait for")}, "member"),
		Category:     tools.CategoryNone,
		SessionKinds: []string{"channel"},
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			if call.Session == nil || call.Session.Meta().Kind != "channel" {
				return tools.Errorf("wait_for_member is only available inside a channel"), nil
			}
			name, err := s.wait(call.Session, call.Agent, call.String("member"), Wait{Thread: call.Thread, Mode: call.Mode, OwnerConfirmed: call.OwnerConfirmed})
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			return tools.Result{Content: "Waiting for " + name + ". You are started again when they are done.", StopTurn: true}, nil
		},
	}
}
