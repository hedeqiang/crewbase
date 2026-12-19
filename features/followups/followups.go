// Package followups lets an agent wake itself later (plugin
// @crewbase/followups): "check whether CI passed in 20 minutes", "see
// whether the vendor replied tomorrow at 9". A follow-up is a one-shot
// schedule job (owner "followup"); when it is due the note comes back as a
// new input in the conversation that set it, so the agent picks up where it
// left off instead of polling or forgetting.
//
// Tools: followup_set {in | at, note}, followup_list, followup_cancel {id}.
// API:   GET /api/agents/{id}/followups, DELETE /api/agents/{id}/followups/{fid}
//
// Limits: at least a minute and at most 90 days ahead; at most MaxPerAgent
// pending per agent. Follow-ups of a deleted agent are removed.
package followups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/kernel"
)

// Owner is the schedule owner kind of follow-ups.
const Owner = "followup"

// Limits.
const (
	MaxPerAgent = 20
	MinDelay    = time.Minute
	MaxDelay    = 90 * 24 * time.Hour
	MaxNote     = 2000
)

// Payload is stored in the schedule job.
type Payload struct {
	Scope   string `json:"scope,omitempty"`
	Agent   string `json:"agent"`
	Session string `json:"session"`
	// Thread is the channel topic it was set in; it comes back there.
	Thread int64     `json:"thread,omitempty"`
	Note   string    `json:"note"`
	Set    time.Time `json:"set"`
}

// Followup is a pending follow-up as tools and the UI see it.
type Followup struct {
	scope         string
	Miss          *schedule.Miss `json:"miss,omitempty"`
	ScheduleError string         `json:"scheduleError,omitempty"`
	ID            string         `json:"id"`
	Agent         string         `json:"agent"`
	Session       string         `json:"session"`
	Note          string         `json:"note"`
	Due           time.Time      `json:"due"`
	Set           time.Time      `json:"set"`
}

// Service manages follow-ups.
type Service struct {
	c      *kernel.Context
	sched  *schedule.Service
	agents *agent.Registry
	now    func() time.Time
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

var dayRe = regexp.MustCompile(`^(\d+)d(.*)$`)

// parseIn accepts Go durations plus days: "20m", "2h30m", "1d", "3d12h".
func parseIn(v string) (time.Duration, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	var d time.Duration
	if m := dayRe.FindStringSubmatch(v); m != nil {
		n, _ := strconv.Atoi(m[1])
		d = time.Duration(n) * 24 * time.Hour
		v = m[2]
	}
	if v != "" {
		x, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("in: want a duration such as 20m, 2h or 1d (%v)", err)
		}
		d += x
	}
	return d, nil
}

// parseAt accepts RFC 3339 or local "2006-01-02 15:04" / "15:04" (today,
// or tomorrow if already past).
func parseAt(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(f, v, now.Location()); err == nil {
			return t, nil
		}
	}
	if t, err := time.ParseInLocation("15:04", v, now.Location()); err == nil {
		d := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !d.After(now) {
			d = d.AddDate(0, 0, 1)
		}
		return d, nil
	}
	return time.Time{}, fmt.Errorf("at: want a time such as 2026-11-16 09:00, 09:00 or RFC 3339")
}

// Set schedules a follow-up.
func (s *Service) Set(agentID, sessionID string, due time.Time, note string) (Followup, error) {
	return s.set(agentID, sessionID, 0, due, note)
}

// set is Set for a follow-up made in a channel topic (thread > 0).
func (s *Service) set(agentID, sessionID string, thread int64, due time.Time, note string) (Followup, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return Followup{}, errors.New("note is required: say what to check and why")
	}
	if r := []rune(note); len(r) > MaxNote {
		note = string(r[:MaxNote])
	}
	now := s.clock()
	if d := due.Sub(now); d < MinDelay-time.Second {
		return Followup{}, fmt.Errorf("a follow-up must be at least a minute ahead (%s is %s)", due.Format("2006-01-02 15:04"), humanDur(d))
	} else if d > MaxDelay {
		return Followup{}, errors.New("a follow-up can be at most 90 days ahead")
	}
	if n := len(s.List(agentID)); n >= MaxPerAgent {
		return Followup{}, fmt.Errorf("this agent already has %d pending follow-ups; cancel some first", n)
	}
	if sessionID == "" {
		if a, ok := s.agents.Get(agentID); ok {
			sessionID = a.Spec().Session
		}
	}
	scope := s.agents.ConversationScope(agentID, sessionID)
	if scope == "" {
		return Followup{}, errors.New("original conversation unavailable")
	}
	p := Payload{Scope: scope, Agent: agentID, Session: sessionID, Thread: thread, Note: note, Set: now.UTC()}
	b, _ := json.Marshal(p)
	j, err := s.sched.Add(schedule.Job{Owner: Owner, MissPolicy: schedule.Ask, Name: "跟进：" + clip(note, 40), Spec: "at " + due.UTC().Format(time.RFC3339), Payload: b})
	if err != nil {
		return Followup{}, err
	}
	return toFollowup(j)
}

func toFollowup(j schedule.Job) (Followup, error) {
	var p Payload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return Followup{}, err
	}
	due := j.NextFire
	if due.IsZero() {
		if j.Miss != nil {
			due = j.Miss.At
		} else if at, err := time.Parse(time.RFC3339, strings.TrimPrefix(j.Spec, "at ")); err == nil {
			due = at
		} else {
			due = j.LastFire
		}
	}
	return Followup{scope: p.Scope, Miss: j.Miss, ScheduleError: j.LastErr, ID: j.ID, Agent: p.Agent, Session: p.Session, Note: p.Note, Due: due, Set: p.Set}, nil
}

// List returns the agent's pending follow-ups, soonest first ("" = all).
func (s *Service) List(agentID string) []Followup {
	var out []Followup
	for _, j := range s.sched.List(Owner) {
		if j.NextFire.IsZero() && j.LastErr == "" && (j.Miss == nil || j.Miss.Token == "") {
			continue // fired
		}
		f, err := toFollowup(j)
		if err != nil || (agentID != "" && f.Agent != agentID) {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Due.Before(out[k].Due) })
	return out
}

func (s *Service) current(f Followup) bool {
	return f.scope != "" && f.scope == s.agents.ConversationScope(f.Agent, f.Session)
}

// The append-only input log is authoritative even if the queue has since
// been claimed, completed or cancelled. A queue snapshot cannot tell.
func (s *Service) receipt(j schedule.Job) (bool, error) {
	f, err := toFollowup(j)
	if err != nil || !s.current(f) {
		return false, errors.New("original conversation unavailable or participants changed")
	}
	var found bool
	var invalid error
	err = s.agents.Sessions().Scan(f.Session, 0, func(e session.Event) bool {
		if e.Type != session.TypeInputQueued || e.Agent != f.Agent {
			return true
		}
		var in agent.Input
		if invalid = e.Decode(&in); invalid != nil {
			return false
		}
		if in.Tag != "followup:"+f.ID {
			return true
		}
		if in.From != Owner || in.Scope != f.scope || in.Session != f.Session || in.Agent != f.Agent || in.ID == "" {
			invalid = errors.New("inconsistent follow-up receipt")
			return false
		}
		found = true
		return false
	})
	return found, errors.Join(err, invalid)
}

// Cancel removes a pending follow-up of agentID.
func (s *Service) Cancel(agentID, id string) error {
	j, ok := s.sched.Get(id)
	if !ok || j.Owner != Owner {
		return fmt.Errorf("no follow-up %s", id)
	}
	if f, err := toFollowup(j); err != nil || f.Agent != agentID {
		return fmt.Errorf("no follow-up %s", id)
	}
	return s.sched.Remove(id)
}

// Keep failures visible. Remove the one-shot job only after enqueue succeeds.
func (s *Service) fire(_ context.Context, f schedule.Firing) error {
	var p Payload
	if err := json.Unmarshal(f.Job.Payload, &p); err != nil {
		return err
	}
	id := f.Job.ID

	a, ok := s.agents.Get(p.Agent)
	if !ok {
		return errors.New("original agent unavailable")
	}
	if p.Scope == "" || p.Scope != s.agents.ConversationScope(p.Agent, p.Session) {
		return errors.New("original conversation unavailable or participants changed")
	}
	text := fmt.Sprintf("[Follow-up reminder] Scheduled at %s and due now:\n\n%s\n\n"+
		"Check only the current status of this item; do not take on unrelated work. "+
		"If the user needs to know or decide something, report concisely (in the user's language). "+
		"If it is still pending, you may set another follow-up; if nothing is needed, state that in one sentence without fabricating progress.",
		p.Set.In(s.clock().Location()).Format("01-02 15:04"), p.Note)
	_, err := a.Enqueue(agent.Input{Scope: p.Scope, Session: p.Session, Thread: p.Thread, Text: text, From: "followup", Mode: agent.ModeReadOnly, Tag: "followup:" + id})
	if err == nil {
		return s.sched.Remove(id)
	}
	return err
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func humanDur(d time.Duration) string {
	if d < 0 {
		return "in the past"
	}
	return "only " + d.Round(time.Second).String() + " away"
}

// ---------------------------------------------------------------- tools

func (s *Service) tools() []*tools.Tool {
	return []*tools.Tool{
		{
			Name: "followup_set",
			Description: "Wake yourself later in this conversation. Use it when you are waiting on something you cannot speed up " +
				"(CI, a deploy, a reply, a long job) or the user asks you to check back: instead of polling or forgetting, " +
				"set a follow-up and end your turn. When it is due, the note comes back to you as a new message. " +
				"Give either `in` (20m, 2h, 1d) or `at` (2026-11-16 09:00 local time, or 09:00). " +
				"Write the note for your future self: what to check, how, and why.",
			Params: tools.Schema(map[string]any{
				"in":   tools.Prop("string", "Delay from now: 20m, 2h, 1d, 1d12h."),
				"at":   tools.Prop("string", "Local time: 2026-11-16 09:00, or 09:00 (today, or tomorrow if past)."),
				"note": tools.Prop("string", "What to check when it is due, and why."),
			}, "note"),
			Category: tools.CategoryNone,
			Classify: func(call tools.Call) (string, string) {
				return tools.CategoryNone, "followup: " + clip(call.String("note"), 80)
			},
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct{ In, At, Note string }
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid arguments: %v", err), nil
				}
				now := s.clock()
				var due time.Time
				switch {
				case a.In != "" && a.At != "":
					return tools.Errorf("give either in or at, not both"), nil
				case a.In != "":
					d, err := parseIn(a.In)
					if err != nil {
						return tools.Errorf("%v", err), nil
					}
					due = now.Add(d)
				case a.At != "":
					t, err := parseAt(a.At, now)
					if err != nil {
						return tools.Errorf("%v", err), nil
					}
					due = t
				default:
					return tools.Errorf("give in (20m, 2h, 1d) or at (2026-11-16 09:00)"), nil
				}
				sess := ""
				if call.Session != nil {
					sess = call.Session.ID()
				}
				f, err := s.set(call.Agent, sess, call.Thread, due, a.Note)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				return tools.Text(fmt.Sprintf("Follow-up %s set for %s. You can end your turn now; the note will come back to you then.",
					f.ID, f.Due.In(now.Location()).Format("Mon 2006-01-02 15:04"))), nil
			},
		},
		{
			Name:        "followup_list",
			Description: "List your pending follow-ups.",
			Params:      tools.Schema(map[string]any{}),
			Category:    tools.CategoryNone,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				fs := s.List(call.Agent)
				sess := ""
				if call.Session != nil {
					sess = call.Session.ID()
				}
				filtered := fs[:0]
				for _, f := range fs {
					if f.Session == sess && s.current(f) {
						filtered = append(filtered, f)
					}
				}
				fs = filtered
				if len(fs) == 0 {
					return tools.Text("No pending follow-ups."), nil
				}
				var b strings.Builder
				loc := s.clock().Location()
				for _, f := range fs {
					fmt.Fprintf(&b, "%s  %s  %s\n", f.ID, f.Due.In(loc).Format("2006-01-02 15:04"), clip(f.Note, 120))
				}
				return tools.Text(b.String()), nil
			},
		},
		{
			Name:        "followup_cancel",
			Description: "Cancel one of your pending follow-ups (when it is no longer needed).",
			Params:      tools.Schema(map[string]any{"id": tools.Prop("string", "Follow-up id from followup_set or followup_list.")}, "id"),
			Category:    tools.CategoryNone,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				j, ok := s.sched.Get(call.String("id"))
				f, err := toFollowup(j)
				sess := ""
				if call.Session != nil {
					sess = call.Session.ID()
				}
				if !ok || err != nil || f.Session != sess || !s.current(f) {
					return tools.Errorf("no such follow-up in this conversation"), nil
				}
				if err := s.Cancel(call.Agent, call.String("id")); err != nil {
					return tools.Errorf("%v", err), nil
				}
				return tools.Text("Cancelled."), nil
			},
		},
	}
}

// ---------------------------------------------------------------- plugins

// ServiceKey of the *Service.
const ServiceKey = "followups"

// Plugin is @crewbase/followups.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/followups",
	Inject:      []string{schedule.ServiceKey, agent.ServiceKey, tools.ServiceKey},
	Description: "Agents wake themselves later: followup_set / list / cancel.",
	Apply: func(c *kernel.Context) error {
		s := &Service{c: c, sched: kernel.Use[*schedule.Service](c, schedule.ServiceKey), agents: kernel.Use[*agent.Registry](c, agent.ServiceKey)}
		if err := s.sched.MigratePayload(Owner, func(b json.RawMessage) json.RawMessage {
			var p Payload
			if json.Unmarshal(b, &p) != nil || p.Scope != "" {
				return nil
			}
			// Old reminders without a conversation cannot be safely redirected.
			p.Scope = s.agents.ConversationScope(p.Agent, p.Session)
			if p.Scope == "" {
				p.Scope = "unavailable"
			}
			data, _ := json.Marshal(p)
			return data
		}); err != nil {
			return err
		}
		if err := s.sched.ReconcileInterrupted(Owner, s.receipt); err != nil {
			return err
		}
		s.sched.Handle(c, Owner, s.fire)
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		for _, t := range s.tools() {
			t.Load, t.Group = tools.LoadDeferred, "followups"
			reg.Register(c, t)
		}
		agent.Deleted.Listen(c, func(id string) {
			for _, f := range s.List(id) {
				_ = s.sched.Remove(f.ID)
			}
		})
		// fired jobs left by a crash before their removal
		for _, j := range s.sched.List(Owner) {
			if j.NextFire.IsZero() && j.Fires > 0 && j.LastErr == "" && (j.Miss == nil || j.Miss.Token == "") {
				_ = s.sched.Remove(j.ID)
			}
		}
		return c.Provide(ServiceKey, s)
	},
})

// APIPlugin is @crewbase/followups-api.
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/followups-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Description: "List and cancel an agent's follow-ups.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		mobile := []string{"mobile"}
		allowed := func(r *gateway.Request, f Followup, act bool) bool {
			if r.DeviceID == "" {
				return true
			} // host can inspect and remove stale jobs
			if !s.current(f) {
				return false
			}
			a, _ := kernel.Lookup[interface {
				SessionAccess(string, string, bool) bool
				Agents(string, []string, bool) bool
			}](c, "access")
			if a == nil {
				_, configured := kernel.Lookup[any](c, "access")
				return !configured
			}
			return a.Agents(r.DeviceID, []string{f.Agent}, act) && a.SessionAccess(r.DeviceID, f.Session, act)
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/followups/missed", Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			out := []Followup{}
			for _, f := range s.List("") {
				if (f.Miss != nil || f.ScheduleError != "") && allowed(r, f, false) {
					out = append(out, f)
				}
			}
			return map[string]any{"followups": out}, nil
		}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/followups/{fid}/miss", Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			j, ok := s.sched.Get(r.Params["fid"])
			f, err := toFollowup(j)
			if !ok || err != nil || j.Owner != Owner || f.Agent != r.Params["id"] || !allowed(r, f, true) {
				return nil, gateway.NotFound()
			}
			run, err := s.sched.ResolveRequest(ctx, r, f.ID)
			if err != nil {
				return nil, err
			}
			if !run {
				if err := s.sched.Remove(f.ID); err != nil {
					return nil, gateway.Conflict("%v", err)
				}
			}
			return nil, nil
		}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/followups", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if _, ok := s.agents.Get(r.Params["id"]); !ok {
					return nil, gateway.NotFound()
				}
				fs := []Followup{}
				for _, f := range s.List(r.Params["id"]) {
					if allowed(r, f, false) {
						fs = append(fs, f)
					}
				}
				return map[string]any{"followups": fs}, nil
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/agents/{id}/followups/{fid}", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				j, ok := s.sched.Get(r.Params["fid"])
				f, err := toFollowup(j)
				if !ok || err != nil || j.Owner != Owner || !allowed(r, f, true) {
					return nil, gateway.NotFound()
				}
				if err := s.Cancel(r.Params["id"], r.Params["fid"]); err != nil {
					return nil, gateway.NotFound()
				}
				return nil, nil
			}})
		return nil
	},
})
