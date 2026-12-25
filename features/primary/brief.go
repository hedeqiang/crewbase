package primary

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
)

// A plan identifies the exact snapshot supplied to the model. Only a visible
// non-empty answer and a completed turn for this input acknowledge the plan.
const briefPrepared = "primary/brief-prepared"

type briefPlan struct {
	Input string            `json:"input"`
	Key   string            `json:"key"`
	Steps map[string]string `json:"steps"`
}

func stepKey(j Job) string {
	attempt := 0
	if j.Report == "failed" {
		attempt = j.ReportAttempt
	}
	return fingerprint([]any{j.Session, j.Matter, j.Version, j.ID, j.Status, attempt, j.Report == "failed", j.Issue})
}

func briefHistory(ss *session.Session, id string) briefPlan {
	seen := briefPlan{Steps: map[string]string{}}
	var start agentloop.TurnStart
	var plan briefPlan
	var answered bool
	for _, ev := range session.Visible(ss.View(), id) {
		if ev.Agent != id || ev.Copied {
			continue
		}
		switch ev.Type {
		case session.TypeTurnStart:
			start, plan, answered = agentloop.TurnStart{}, briefPlan{}, false
			if ev.Decode(&start) != nil || start.Tag != briefTag {
				start.Input = ""
			}
		case briefPrepared:
			plan, answered = briefPlan{}, false
			if ev.Decode(&plan) != nil {
				plan = briefPlan{}
			}
		case session.TypeAssistantMessage:
			if start.Input != "" && plan.Input == start.Input {
				var msg session.AssistantMessage
				answered = ev.Decode(&msg) == nil && strings.TrimSpace(msg.Message.Text()) != ""
			}
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			if answered && start.Input != "" && plan.Input == start.Input && ev.Decode(&end) == nil && end.Status == "completed" && end.InputID == plan.Input {
				seen.Key = plan.Key
				for k, v := range plan.Steps {
					seen.Steps[k] = v
				}
			}
			start.Input = ""
		}
	}
	return seen
}

func changes(v Overview, seen briefPlan) []Job {
	// Prefer unreported work within each priority group. Repeated updates
	// to the first ten rows must not starve an older, unseen blocker.
	var fresh, revised []Job
	for _, j := range currentJobs(v.Jobs) {
		if j.Status == "cancelled" {
			continue
		}
		if previous, ok := seen.Steps[j.ID]; !ok {
			fresh = append(fresh, j)
		} else if previous != stepKey(j) {
			revised = append(revised, j)
		}
	}
	return append(fresh, revised...)
}

func (s *Service) prepareBrief(ss *session.Session, input string) (string, error) {
	v := s.Overview(false)
	plan := briefPlan{Input: input, Key: briefKey(v), Steps: map[string]string{}}
	changed := changes(v, briefHistory(ss, s.a.ID()))
	if len(changed) > 0 {
		v.Jobs = changed
	}
	page := overviewPage(v, 1)
	for _, j := range page.Jobs {
		plan.Steps[j.ID] = stepKey(j)
	}
	_, err := ss.Append(briefPrepared, s.a.ID(), plan)
	return page.briefText(), err
}

// Group before inference so the model needn't infer execution or delivery
// from attempts, timestamps, review flags or the rest of the owner's roster.
func (page digestPage) briefText() string {
	type item struct {
		Title string `json:"title"`
		Issue string `json:"issue,omitempty"`
	}
	type group struct {
		Execution string `json:"execution"`
		Delivery  string `json:"delivery,omitempty"`
		Count     int    `json:"count"`
		Tasks     []item `json:"tasks"`
	}
	type signal struct{ Kind, Title, Status string }
	out := struct {
		Reminders int            `json:"reminders,omitempty"`
		Signals   []signal       `json:"signals,omitempty"`
		Groups    []group        `json:"groups,omitempty"`
		Omitted   map[string]int `json:"omittedSteps,omitempty"`
	}{Reminders: page.Reminders, Omitted: page.OmittedSteps}
	for _, s := range page.Signals {
		out.Signals = append(out.Signals, signal{s.Kind, s.Title, s.Status})
	}
	for _, j := range page.Jobs {
		i := slices.IndexFunc(out.Groups, func(g group) bool { return g.Execution == j.Status && g.Delivery == j.Report })
		if i < 0 {
			i = len(out.Groups)
			out.Groups = append(out.Groups, group{Execution: j.Status, Delivery: j.Report})
		}
		g := &out.Groups[i]
		g.Tasks = append(g.Tasks, item{j.Title, trim(j.Issue, 240)})
		g.Count++
	}
	b, _ := json.Marshal(out)
	return string(b)
}
