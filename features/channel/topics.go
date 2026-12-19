package channel

import (
	"errors"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/session"
)

// Topics (话题) gather the work on one message into a thread, the way a
// Lark topic group does. A person's message that @mentions members opens a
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

// turnThread is the topic of the turn agentID is working on (or last
// worked on) in ss: 0 for the main feed.
func turnThread(ss *session.Session, agentID string) int64 {
	for e := range ss.Backward() {
		if e.Type == session.TypeTurnStart && e.Agent == agentID {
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
		return out
	}
	for e := range ss.Backward() {
		if e.Seq < root {
			break
		}
		switch e.Type {
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) != nil || (e.Seq != root && m.Thread != root) {
				continue
			}
			if to := keep(append([]string{m.To}, m.Also...)); len(to) > 0 {
				return to
			}
		case session.TypeAssistantMessage:
			if e.Seq == root {
				if to := keep([]string{e.Agent}); len(to) > 0 {
					return to
				}
			}
		}
	}
	return keep([]string{Owner(ss)})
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
