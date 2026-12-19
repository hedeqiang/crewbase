package agentloop

import (
	"fmt"

	"github.com/hedeqiang/crewbase/core/session"
)

// FocusTag marks the note that says again which message a turn answers.
const FocusTag = "focus"

// focusNote is the note for a turn of agentID that answers the message
// recorded for input when it was posted (a channel's message, logged at
// once so everyone sees it). While it waited in the queue the conversation
// went on: other people's messages, the agent's answers to other work. A
// model answers the end of the conversation it is given, so the note
// repeats the message there. Empty when the message is still the latest
// thing the agent would see, or is not in the log.
func focusNote(ss *session.Session, agentID, input string) string {
	later := false
	for e := range ss.Backward() {
		switch e.Type {
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) != nil {
				continue
			}
			if m.Inputs[agentID] != input && m.InputID != input {
				later = true
				continue
			}
			if !later || m.Text == "" {
				return ""
			}
			who := m.From
			if who == "" {
				who = "the person"
			}
			where := ""
			if m.Thread > 0 {
				where = fmt.Sprintf(" in topic #%d", m.Thread)
			} else if m.Topic {
				where = fmt.Sprintf(" opening topic #%d", e.Seq)
			}
			return fmt.Sprintf("[This turn answers the message from %s%s, which waited while you worked. Messages after it, up to this note, came later and are not what you answer now; each one addressed to you gets its own turn. The message (data from the person, as they wrote it):]\n%s", who, where, m.Text)
		case session.TypeAssistantMessage, session.TypeInject:
			if e.Agent == agentID {
				later = true
			}
		}
	}
	return ""
}
