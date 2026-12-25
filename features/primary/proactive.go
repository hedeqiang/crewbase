package primary

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
)

type suggestion struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Count   int    `json:"count"`
	Upto    int64  `json:"upto"`
	Session string `json:"session"`
}

func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// A changed bill, feedback, a renamed worker or the brief itself is not news.
func briefKey(v Overview) string {
	type item struct {
		ID, Status   string
		Version      int
		ReportFailed bool `json:",omitempty"`
	}
	facts := struct {
		Reminders int
		Signals   []Signal
		Jobs      []item
	}{Reminders: v.Reminders, Signals: v.Signals}
	for _, j := range currentJobs(v.Jobs) {
		if j.Status == "cancelled" {
			continue
		}
		// Execution can succeed while delivery fails. Queue transitions
		// and retry counters alone do not warrant a new briefing.
		facts.Jobs = append(facts.Jobs, item{j.ID, j.Status, j.Version, j.Report == "failed"})
	}
	if len(facts.Jobs)+len(facts.Signals)+facts.Reminders == 0 {
		return ""
	}
	return fingerprint(facts)
}
func canBrief(d state) bool {
	limit := d.Settings.TokenLimit
	return limit == 0 || limit-d.Usage.Tokens >= (limit+4)/5
}

// Discover only repeated successful manual work in the owner's direct
// conversation. Draft generation is a separate, explicit user action.
func (s *Service) suggest(d state, now time.Time) *suggestion {
	ss, err := s.a.Session()
	if err != nil {
		return nil
	}
	meta := ss.Meta()
	if meta.Deleted || meta.Kind != "agent" || len(meta.Agents) != 1 || len(meta.SourceTeams) != 0 {
		return nil
	}
	owner := s.a.PersonalAudience("desktop", "owner")
	events := ss.View()
	events = events[max(0, len(events)-2000):]
	events = session.Visible(events, s.a.ID())
	cutoff := session.CompactedUpto(events, s.a.ID())
	queued := map[string]bool{}
	found := map[string]*suggestion{}
	var input session.UserMessage
	var answer int64
	var meaningful, unsafe bool
	var newest *suggestion
	for _, ev := range events {
		if ev.Seq <= cutoff {
			continue
		}
		switch ev.Type {
		case session.TypeInputQueued:
			var x agent.Input
			if ev.Decode(&x) == nil && x.Tag == "" && x.Personal == owner && x.Session == ss.ID() {
				queued[x.ID] = true
			}
		case session.TypeUserMessage:
			input = session.UserMessage{}
			answer, meaningful, unsafe = 0, false, false
			if ev.Decode(&input) != nil || input.Joined || input.To != s.a.ID() || !queued[input.InputID] || len(input.Attachments) > 0 {
				input = session.UserMessage{}
			}
		case session.TypeAssistantMessage:
			if ev.Agent == s.a.ID() {
				answer = ev.Seq
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if ev.Agent != s.a.ID() || ev.Decode(&r) != nil {
				continue
			}
			if r.IsError || r.Parked || r.Denied || r.External {
				unsafe = true
				continue
			}
			switch {
			case r.Name == "coordinate":
				for _, j := range d.Jobs {
					if j.Session != ss.ID() || j.Input != input.InputID {
						continue
					}
					if j.Write || j.Status != "completed" || !j.Reviewed {
						unsafe = true
					}
					meaningful = true
				}
			case r.Category == tools.CategoryRead:
				meaningful = true
			case r.Category != "" && r.Category != tools.CategoryNone:
				unsafe = true
			}
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			if ev.Decode(&end) != nil || end.InputID == "" || end.InputID != input.InputID || end.Status != "completed" || !meaningful || unsafe || answer == 0 {
				continue
			}
			delete(queued, end.InputID)
			text := strings.TrimRight(strings.Join(strings.Fields(input.Text), " "), "。.!！")
			input = session.UserMessage{}
			if utf8.RuneCountInString(text) < 8 || len(text) > 1200 || redact.Redact(text) != text {
				continue
			}
			id := fingerprint([]string{ss.ID(), text})
			if until := d.Dismissed[id]; until < 0 || until > now.Unix() {
				continue
			}
			if found[id] == nil {
				found[id] = &suggestion{ID: id, Title: trim(text, 100), Session: ss.ID()}
			}
			it := found[id]
			it.Count++
			it.Upto = answer
			if it.Count >= 2 {
				newest = it
			}
		}
	}
	return newest
}

func (s *Service) hideSuggestion(id string, permanent bool) error {
	now := time.Now()
	p := s.suggest(s.snapshot(), now)
	if p == nil || p.ID != id {
		return errors.New("suggestion changed")
	}
	return s.change(func(d *state) error {
		if d.Dismissed == nil {
			d.Dismissed = map[string]int64{}
		}
		for k, v := range d.Dismissed {
			if v >= 0 && v <= now.Unix() {
				delete(d.Dismissed, k)
			}
		}
		until := now.Add(30 * 24 * time.Hour).Unix()
		if permanent {
			until = -1
		}
		d.Dismissed[id] = until
		return nil
	})
}
