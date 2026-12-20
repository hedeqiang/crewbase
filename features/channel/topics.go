package channel

import (
	"errors"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/session"
)

// Topics (话题) gather the work on one message into a thread, the way a
// Lark topic group does. A person can explicitly open a
// topic (UserMessage.Topic; its seq is the root); the turns it starts, and
// the handovers made in them, carry the root (agent.Input.Thread, the
// turn/start event's thread), so their replies stay in the topic instead of
// the channel's main feed. Any message can be replied to in a topic: a post
// with a thread lands in that message's topic.

var errNoTopic = errors.New("that message is not in this channel")

// turnStart is the part of an agentloop turn/start event read here.
type turnStart struct {
	Input  string `json:"input"`
	Thread int64  `json:"thread"`
}

// topicRoot returns the root of the topic the message at seq is in: the
// root of the topic it was posted in, or the message itself (a user
// message, or an agent's reply outside any topic).
func topicRoot(ss *session.Session, seq int64) (int64, error) {
	if seq <= 0 {
		return 0, errNoTopic
	}
	found := false
	agentID := ""
	for e := range ss.Backward() {
		if !found {
			if e.Seq > seq {
				continue
			}
			if e.Seq < seq {
				return 0, errNoTopic
			}
			found = true
			switch e.Type {
			case session.TypeUserMessage:
				var m session.UserMessage
				if e.Decode(&m) != nil {
					return 0, errNoTopic
				}
				if m.Thread > 0 {
					return m.Thread, nil
				}
				return seq, nil
			case session.TypeAssistantMessage:
				if e.Agent == "" {
					return seq, nil
				}
				agentID = e.Agent
				continue
			default:
				return 0, errNoTopic
			}
		}
		// an agent's reply is in the topic its turn works in
		if e.Type == session.TypeTurnStart && e.Agent == agentID {
			var t turnStart
			if e.Decode(&t) == nil && t.Thread > 0 {
				return t.Thread, nil
			}
			return seq, nil
		}
	}
	if found {
		return seq, nil
	}
	return 0, errNoTopic
}

// turnThread is the topic of agentID's open turn, or zero when idle
// or working in the main feed.
func turnThread(ss *session.Session, agentID string) int64 {
	for e := range ss.Backward() {
		if e.Agent != agentID {
			continue
		}
		if e.Type == session.TypeTurnEnd {
			return 0
		}
		if e.Type == session.TypeTurnStart {
			var t turnStart
			if e.Decode(&t) == nil {
				return t.Thread
			}
			return 0
		}
	}
	return 0
}

// topicRecipients are who a message in the topic goes to when it names
// nobody: the members the latest message in the topic went to (after a
// handover, its receiver), else the agent whose reply is the root.
func (s *Service) topicRecipients(ss *session.Session, root int64) []string {
	members := ss.Meta().Agents
	keep := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			if id != "" && slices.Contains(members, id) && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		// If the last recipient left, use the same fallback as the
		// composer instead of reviving an earlier assignment.
		if len(out) == 0 {
			return []string{Owner(ss)}
		}
		return out
	}
	for e := range ss.Backward() {
		if e.Seq < root {
			break
		}
		switch e.Type {
		case TypeHandover:
			var h Handover
			if e.Decode(&h) == nil && h.Thread == root {
				return keep([]string{h.To})
			}
		case session.TypeUserMessage:
			var m session.UserMessage
			// Internal inputs are recorded by the loop on claim. A delayed
			// job or handover must not undo a later explicit mention.
			if e.Decode(&m) != nil || m.InputID != "" || (e.Seq != root && m.Thread != root) {
				continue
			}
			return keep(append([]string{m.To}, m.Also...))
		case session.TypeAssistantMessage:
			if e.Seq == root {
				return keep([]string{e.Agent})
			}
		}
	}
	return []string{Owner(ss)}
}

// topicExcerpt is the root message's text, short, for the model's note.
func topicExcerpt(ss *session.Session, root int64) string {
	for e := range ss.Backward() {
		if e.Seq > root {
			continue
		}
		if e.Seq < root {
			break
		}
		var text string
		switch e.Type {
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) == nil {
				text = m.Text
			}
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			if e.Decode(&m) == nil {
				text = m.Message.Text()
			}
		}
		r := []rune(strings.Join(strings.Fields(text), " "))
		if len(r) > 160 {
			return string(r[:160]) + "…"
		}
		return string(r)
	}
	return ""
}

// focus tracks event sequences, not text: repeated messages and several
// adjacent user parts in a single model message must remain distinct.
type focus struct {
	Seq     int64
	Message session.UserMessage
	Later   bool
	Current []int64
	Queued  []int64
}

// answering includes claims absorbed both before turn/start and between
// model steps. Check both sides of the current message: moving an input
// to the front can leave earlier posts queued or joined to this turn,
// and a handover may be recorded only after a person's follow-up.
func answering(ss *session.Session, agentID string) (f focus, ok bool) {
	var input string
	claims := map[string]string{}
	for e := range ss.Backward() {
		if e.Agent != agentID {
			continue
		}
		switch e.Type {
		case session.TypeTurnStart:
			var t turnStart
			if e.Decode(&t) == nil {
				if input == "" {
					input = t.Input
				}
				claims[t.Input] = ""
			}
		case session.TypeInputClaimed, session.TypeInputCancelled:
			var c struct{ ID, Joined string }
			if e.Decode(&c) == nil {
				if _, seen := claims[c.ID]; !seen {
					claims[c.ID] = c.Joined
				}
			}
		case session.TypeNotice:
			var n struct{ RejectedInput string }
			if e.Decode(&n) == nil && n.RejectedInput != "" {
				claims[n.RejectedInput] = ""
			}
		}
	}
	if input == "" {
		return f, false
	}
	for e := range ss.Backward() {
		if e.Type != session.TypeUserMessage {
			continue
		}
		var m session.UserMessage
		if e.Decode(&m) != nil {
			continue
		}
		id := m.Inputs[agentID]
		if m.InputID != "" && (m.To == agentID || m.To == "") {
			id = m.InputID
		}
		joined, seen := claims[id]
		if id == input || joined == input {
			f.Current = append(f.Current, e.Seq)
			if f.Seq == 0 || (f.Message.InputID != "" && m.InputID == "") {
				f.Seq, f.Message = e.Seq, m
			}
			continue
		}
		if f.Seq == 0 {
			f.Later = true
		}
		if id != "" && !seen {
			f.Queued = append(f.Queued, e.Seq)
		}
	}
	return f, f.Seq != 0
}
