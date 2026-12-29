package primary

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/git"
	"github.com/hedeqiang/crewbase/features/library"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
)

// Built on demand for the owner's UI. Never persist a second copy of chat
// text or add the digest to model context, notifications or IM.
type dayEntry struct {
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Agent   string    `json:"agent"`
	Session string    `json:"session,omitempty"`
	Seq     int64     `json:"seq,omitempty"`
	Title   string    `json:"title,omitempty"`
	Summary string    `json:"summary,omitempty"`
	Status  string    `json:"status,omitempty"`
	Review  string    `json:"review,omitempty"`
	File    int64     `json:"file,omitempty"`
	Release string    `json:"release,omitempty"`
}

type dailyWork struct {
	Entries []dayEntry `json:"entries"`
	Partial bool       `json:"partial,omitempty"`
}
type dayWindow struct{ from, until time.Time }

func (w dayWindow) includes(t time.Time) bool { return !t.Before(w.from) && t.Before(w.until) }

// Read the tail, including the queue events for turns that ran across
// midnight. In the common case no older inputs need to be decoded.
func (w dayWindow) recent(events []session.Event, actor string) []session.Event {
	start := len(events)
	pending := map[string]bool{}
	for start > 0 {
		ev := events[start-1]
		before := ev.Time.Before(w.from)
		if before && len(pending) == 0 {
			break
		}
		start--
		if ev.Agent != actor {
			continue
		}
		switch ev.Type {
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			if !before && ev.Decode(&end) == nil && end.Status == "completed" && end.InputID != "" {
				pending[end.InputID] = true
			}
		case session.TypeInputQueued:
			if len(pending) > 0 {
				var in struct {
					ID string `json:"id"`
				}
				if ev.Decode(&in) == nil {
					delete(pending, in.ID)
				}
			}
		}
	}
	return session.Visible(events[start:], actor)
}

func (s *Service) today(ctx context.Context, r *gateway.Request) (any, error) {
	q := r.HTTP.URL.Query()
	from, err := time.Parse(time.RFC3339, q.Get("from"))
	until, err2 := time.Parse(time.RFC3339, q.Get("until"))
	window := dayWindow{from, until}
	// The viewing device sends two local midnights. DST can change day length.
	if err != nil || err2 != nil || until.Sub(from) < 21*time.Hour || until.Sub(from) > 27*time.Hour || !window.includes(time.Now()) {
		return nil, gateway.BadRequest("invalid local day")
	}
	return s.day(ctx, window, agent.TeamOf(q.Get("team")), r.DeviceID), nil
}

func (s *Service) day(ctx context.Context, w dayWindow, team, device string) dailyWork {
	out := dailyWork{Entries: []dayEntry{}}
	access, controlled := kernel.Lookup[interface {
		Session(string, string) bool
		Agents(string, []string, bool) bool
	}](s.c, "access")
	if device != "" && !controlled {
		return out
	}
	visible := func(sid string) bool { return !controlled || access.Session(device, sid) }
	d := s.snapshot()
	agents := map[string]*agent.Agent{}
	direct := map[string]*agent.Agent{}
	for _, a := range s.reg.List() {
		if ctx.Err() != nil {
			return dailyWork{Partial: true}
		}
		sp := a.Spec()
		if a != s.a && (sp.TeamID() != team || !s.allowed(sp, d)) {
			continue
		}
		if controlled && !access.Agents(device, []string{sp.ID}, false) {
			continue
		}
		agents[sp.ID] = a
		if !visible(sp.Session) {
			continue
		}
		meta, err := s.reg.Sessions().Meta(sp.Session)
		if err != nil || meta.Deleted || meta.IsBranch() || meta.Kind != "agent" || len(meta.Agents) != 1 || meta.Agents[0] != sp.ID || len(meta.SourceTeams) > 0 {
			continue
		}
		direct[sp.Session] = a
		ss, err := s.reg.Sessions().Get(sp.Session)
		if err != nil {
			out.Partial = true
			continue
		}
		out.collectTurns(w, a, ss, d.Jobs)
	}
	if rs, ok := kernel.Lookup[*routines.Service](s.c, routines.ServiceKey); ok {
		for _, rt := range rs.List() {
			if agents[rt.Agent] == nil || !visible(rt.Session) || rt.Scope == "" || rt.Scope != s.reg.ConversationScope(rt.Agent, rt.Session) ||
				rt.Origin != "" && (!visible(rt.Origin) || rt.OriginScope == "" || rt.OriginScope != s.reg.ConversationScope(rt.Agent, rt.Origin)) {
				continue
			}
			ss, err := s.reg.Sessions().Get(rt.Session)
			if err != nil {
				out.Partial = true
				continue
			}
			out.collectRoutine(w, rt, ss)
		}
	}
	if lib, ok := kernel.Lookup[*library.Service](s.c, library.ServiceKey); ok {
		// The library is already filtered to the owner's selected team. Do not
		// guess a message number or attach a file to a turn based on timestamps.
		for _, source := range []string{library.SourceAgent, library.SourceGenerated} {
			items, err := lib.List(library.Viewer{Team: team}, library.ListOptions{Source: source, Limit: 500})
			if err != nil || len(items) == 500 && w.includes(items[499].Updated) {
				out.Partial = true
			}
			for _, it := range items {
				if !w.includes(it.Updated) || agents[it.Agent] == nil || it.Session != "" && !visible(it.Session) {
					continue
				}
				row := dayEntry{Kind: "file", At: it.Updated, Agent: it.Agent, File: it.ID, Title: it.Name}
				if direct[it.Session] == agents[it.Agent] {
					row.Session = it.Session
				}
				out.Entries = append(out.Entries, row)
			}
		}
	}
	if g, ok := kernel.Lookup[*git.Service](s.c, git.ServiceKey); ok {
		for _, rv := range g.Reviews("") {
			if ctx.Err() != nil {
				return dailyWork{Partial: true}
			}
			if !w.includes(rv.Updated) {
				continue
			}
			a := direct[rv.Session]
			if rv.Session == "" {
				if author, ok := strings.CutPrefix(rv.Author, "agent:"); ok {
					if worker := agents[author]; worker != nil {
						a = direct[worker.Spec().Session]
					}
				}
			}
			if a == nil {
				continue
			}
			info, err := g.Repo(ctx, a.Workspace())
			if err != nil || info.ID != rv.Repo {
				continue
			}
			out.Entries = append(out.Entries, dayEntry{Kind: "review", Agent: a.ID(), Session: a.Spec().Session, At: rv.Updated, Review: rv.ID, Title: rv.Title, Status: rv.State})
		}
	}
	slices.SortStableFunc(out.Entries, func(a, b dayEntry) int { return b.At.Compare(a.At) })
	return out
}

// A release link is a navigation target, never proof that publication succeeded.
var releasePage = regexp.MustCompile(`(?:^|[[:space:](<：])(https://github\.com/[A-Za-z0-9_-]+/[A-Za-z0-9_-][A-Za-z0-9_.-]*/releases/tag/[A-Za-z0-9_+-][A-Za-z0-9_.+-]*(?:/[A-Za-z0-9_+-][A-Za-z0-9_.+-]*)*)(?:$|[[:space:])>?，。])`)

func releaseURL(text string) string {
	match := releasePage.FindStringSubmatch(text)
	if len(match) == 0 || len(match[1]) > 512 || redact.Redact(match[1]) != match[1] {
		return ""
	}
	return strings.TrimRight(match[1], ".")
}

func summary(text string) string {
	return trim(strings.Join(strings.Fields(redact.Redact(text)), " "), 420)
}

func (out *dailyWork) collectTurns(w dayWindow, a *agent.Agent, ss *session.Session, jobs []Job) {
	owner := a.PersonalAudience("desktop", "owner")
	if owner == "" {
		return
	}
	// A report may cover multiple steps. Keep one row per actual reply and
	// suppress queue acknowledgements, rejected revisions and withdrawn turns.
	type report struct {
		seq   int64
		title string
	}
	reports := map[string]report{}
	suppressed := map[string]bool{}
	scope := a.VerificationScope(ss.ID())
	latest := map[string]int{}
	for _, j := range jobs {
		if j.Session == ss.ID() {
			latest[j.Matter] = max(latest[j.Matter], j.Version)
		}
	}
	for _, j := range jobs {
		if j.Session != ss.ID() {
			continue
		}
		if j.Background || j.Status != "completed" || latest[j.Matter] != j.Version {
			suppressed[j.Input] = true
		}
		if j.Background && j.Report == "delivered" && j.Status == "completed" && j.ReplySeq > 0 && j.ReportInput != "" && latest[j.Matter] == j.Version && j.Scope == scope {
			reports[j.ReportInput] = report{j.ReplySeq, j.Goal}
		}
	}
	queued := map[string]bool{}
	var input string
	var answer session.Event
	var usedTools bool
	events := w.recent(ss.View(), a.ID())
	cutoff := session.CompactedUpto(events, a.ID())
	for _, ev := range events {
		if ev.Seq <= cutoff || ev.Copied {
			continue
		}
		switch ev.Type {
		case session.TypeInputQueued:
			var in agent.Input
			if ev.Agent == a.ID() && ev.Decode(&in) == nil && in.Tag == "" && in.Personal == owner && in.Session == ss.ID() && !suppressed[in.ID] {
				queued[in.ID] = true
			}
		case session.TypeTurnStart:
			input, answer, usedTools = "", session.Event{}, false
			var start agentloop.TurnStart
			if ev.Agent == a.ID() && ev.Decode(&start) == nil {
				input = start.Input
			}
		case session.TypeToolResult:
			if ev.Agent == a.ID() {
				usedTools = true
			}
		case session.TypeAssistantMessage:
			if ev.Agent == a.ID() {
				answer = ev
			}
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			id := input
			input = ""
			if id == "" || ev.Agent != a.ID() || !w.includes(ev.Time) || ev.Decode(&end) != nil || end.InputID != id || end.Status != "completed" || answer.Seq == 0 {
				continue
			}
			r, reported := reports[id]
			if !queued[id] && (!reported || r.seq != answer.Seq) {
				continue
			}
			var msg session.AssistantMessage
			if answer.Decode(&msg) != nil {
				continue
			}
			text := strings.TrimSpace(msg.Message.Text())
			link := releaseURL(text)
			if text == "" || !reported && !usedTools && link == "" {
				continue
			}
			out.Entries = append(out.Entries, dayEntry{Kind: "reply", Agent: a.ID(), Session: ss.ID(), Seq: answer.Seq, At: ev.Time, Summary: summary(text), Release: link, Title: r.title})
		}
	}
}

func (out *dailyWork) collectRoutine(w dayWindow, rt routines.Routine, ss *session.Session) {
	events := w.recent(ss.View(), rt.Agent)
	cutoff := session.CompactedUpto(events, rt.Agent)
	answers := map[string]int64{}
	var input string
	for _, ev := range events {
		if ev.Seq <= cutoff || ev.Copied || ev.Agent != rt.Agent {
			continue
		}
		switch ev.Type {
		case session.TypeTurnStart:
			var start agentloop.TurnStart
			input = ""
			if ev.Decode(&start) == nil {
				input = start.Input
			}
		case session.TypeAssistantMessage:
			if input != "" {
				answers[input] = ev.Seq
			}
		case session.TypeTurnEnd:
			input = ""
		case routines.TypeRun:
			var run routines.Run
			if ev.Decode(&run) != nil || run.Routine != rt.ID || !w.includes(run.Ended) || run.Status == routines.StatusRunning {
				continue
			}
			row := dayEntry{Kind: "routine", At: run.Ended, Agent: rt.Agent, Session: ss.ID(), Title: rt.Name, Seq: answers[run.Input], Status: run.Status}
			if run.Status == routines.StatusAttention || run.Status == routines.StatusIncomplete {
				row.Summary = summary(run.Summary)
			}
			out.Entries = append(out.Entries, row)
		}
	}
}
