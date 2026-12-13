// Package workitems projects personal work from the durable logs and live
// services. Only human delivery reviews need new events. A successful model
// turn is a reply, never proof of delivery.
package workitems

import (
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/internal/textutil"
)

const TypeReview = "work/review"

type Review struct {
	ID       string `json:"id"`
	Seq      int64  `json:"seq"`
	Decision string `json:"decision"`
}
type Evidence struct {
	Seq    int64  `json:"seq"`
	Name   string `json:"name"`
	Failed bool   `json:"failed,omitempty"`
}
type Item struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Session  string            `json:"session"`
	Title    string            `json:"title"`
	Status   string            `json:"status"`
	Detail   string            `json:"detail,omitempty"`
	Updated  time.Time         `json:"updated"`
	Due      time.Time         `json:"due,omitzero"`
	Seq      int64             `json:"seq,omitempty"`
	Evidence []Evidence        `json:"evidence,omitempty"`
	Owner    string            `json:"owner,omitempty"`
	Criteria []string          `json:"criteria,omitempty"`
	Child    string            `json:"child,omitempty"`
	Receipt  *subagent.Receipt `json:"receipt,omitempty"`
}

func short(s string) string { return textutil.TruncateBytes(strings.TrimSpace(s), 400) }
func project(id, sid string, events []session.Event) []Item {
	items := map[string]*Item{}
	var turn *Item
	byInput := map[string]*Item{}
	for _, ev := range session.Visible(events, id) {
		switch ev.Type {
		case session.TypeInputQueued:
			var in agent.Input
			if ev.Agent != id || ev.Decode(&in) != nil || in.ID == "" || in.Session != sid {
				continue
			}
			if in.Tag != "" && !strings.HasPrefix(in.Tag, "followup:") {
				continue
			}
			kind, title := "request", in.Text
			key := in.ID
			if strings.HasPrefix(in.Tag, "followup:") {
				kind = "followup"
				key = in.Tag
				_, title, _ = strings.Cut(title, "\n\n")
				title, _, _ = strings.Cut(title, "\n\n")
			}
			items[key] = &Item{ID: key, Kind: kind, Session: sid, Title: short(title), Status: "queued", Updated: ev.Time}
			byInput[in.ID] = items[key]
		case session.TypeRewind:
			// The queued record precedes the rewound user message. Its claim
			// remains visible even when the old answer has been withdrawn.
			if turn != nil {
				delete(items, turn.ID)
				turn = nil
			}
		case session.TypeInputCancelled, session.TypeInputClaimed:
			var x struct{ ID, Joined string }
			if ev.Agent != id || ev.Decode(&x) != nil {
				continue
			}
			if ev.Type == session.TypeInputCancelled {
				if i := byInput[x.ID]; i != nil {
					i.Status = "cancelled"
					i.Updated = ev.Time
				}
			} else if x.Joined != "" {
				if i, p := items[x.ID], items[x.Joined]; i != nil && p != nil {
					p.Title = short(p.Title + " · " + i.Title)
					delete(items, x.ID)
				}
			} else {
				turn = byInput[x.ID]
			}
		case session.TypeTurnStart:
			var start agentloop.TurnStart
			if ev.Agent != id || ev.Decode(&start) != nil {
				continue
			}
			turn = byInput[start.Input]
			if turn != nil {
				turn.Status = "running"
				turn.Updated = ev.Time
			}
		case session.TypeNotice:
			var n struct{ Text string }
			if ev.Agent == id && turn != nil && ev.Decode(&n) == nil && strings.HasPrefix(n.Text, "input rejected:") {
				turn.Status = "failed"
				turn.Seq = ev.Seq
				turn.Detail = short(n.Text)
				turn.Updated = ev.Time
				turn = nil
			}
		case session.TypeToolResult:
			var res llm.ToolResult
			if ev.Agent == id && turn != nil && ev.Decode(&res) == nil {
				turn.Evidence = append(turn.Evidence, Evidence{ev.Seq, res.Name, res.IsError})
			}
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			if turn != nil && ev.Agent == id && ev.Decode(&m) == nil {
				turn.Detail = short(m.Message.Text())
			}
		case session.TypeTurnEnd:
			var end agentloop.TurnEnd
			if ev.Agent != id || turn == nil || ev.Decode(&end) != nil {
				continue
			}
			turn.Updated = ev.Time
			turn.Seq = ev.Seq
			switch end.Status {
			case "completed":
				turn.Status = "replied"
				if len(turn.Evidence) > 0 && !(len(turn.Evidence) == 1 && turn.Evidence[0].Name == "my_work") {
					turn.Status = "review"
				}
				// An error receipt cannot be treated as a successful delivery
				// just because the model finished speaking.
				if turn.Detail == "" || end.Error != "" || len(turn.Evidence) > 0 && turn.Evidence[len(turn.Evidence)-1].Failed {
					turn.Status = "blocked"
				}
			case "cancelled":
				turn.Status = "cancelled"
			case "interrupted":
				turn.Status = "queued"
			default:
				turn.Status = "failed"
			}
			if end.Error != "" {
				turn.Detail = short(end.Error)
			}
			turn = nil
		case TypeReview:
			var r Review
			if ev.Agent != id || ev.Decode(&r) != nil {
				continue
			}
			if i := items[r.ID]; i != nil && i.Seq == r.Seq && reviewable(*i, r.Decision) {
				i.Status = r.Decision
				i.Updated = ev.Time
			}
		case taskboard.TypeTask:
			var task taskboard.Task
			if ev.Decode(&task) != nil {
				continue
			}
			key := "task:" + task.ID
			if task.Status == taskboard.StatusRemoved {
				delete(items, key)
				continue
			}
			items[key] = &Item{ID: key, Kind: "task", Session: sid, Title: short(task.Title), Owner: task.Owner, Detail: short(task.Note), Status: task.Status, Updated: ev.Time, Seq: ev.Seq}
		case subagent.TypeSpawned:
			var child subagent.SpawnedData
			if ev.Decode(&child) != nil || child.ParentSession != sid || child.Parent != id {
				continue
			}
			key := "child:" + child.ChildSession
			items[key] = &Item{ID: key, Kind: "delegation", Session: sid, Title: short(child.Task), Owner: child.Child, Child: child.ChildSession, Status: "running", Updated: ev.Time, Seq: ev.Seq}
		case subagent.TypeFinished:
			var d subagent.FinishedData
			if ev.Decode(&d) != nil {
				continue
			}
			if i := items["child:"+d.ChildSession]; i != nil && i.Owner == d.Child {
				i.Status = "failed"
				if d.StopReason == subagent.StopCompleted {
					i.Status = "review"
				}
				i.Detail = short(d.Diagnostic)
				i.Updated = ev.Time
				i.Seq = ev.Seq
				i.Receipt = d.Receipt
			}
		case subagent.TypeReviewed:
			var d subagent.ReviewData
			if ev.Decode(&d) != nil {
				continue
			}
			if i := items["child:"+d.ChildSession]; i != nil && (i.Status == "review" || i.Status == "accepted" || i.Status == "returned") {
				i.Status = d.Decision
				i.Updated = ev.Time
			}
		}
	}
	out := make([]Item, 0, len(items))
	for _, i := range items {
		out = append(out, *i)
	}
	return out
}
func reviewable(i Item, decision string) bool {
	if decision == "resolved" {
		return i.Seq > 0 && (i.Kind == "request" || i.Kind == "followup" || i.Kind == "delegation") && (i.Status == "failed" || i.Status == "blocked" || i.Status == "returned")
	}
	if decision != "accepted" && decision != "returned" {
		return false
	}
	return (i.Kind == "request" || i.Kind == "followup") && i.Seq > 0 && (i.Status == "review" || i.Status == "replied")
}
