package agentloop

import (
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
)

// TogetherTag marks the note that lists the messages one turn answers.
const TogetherTag = "together"

// a request is quoted up to this many characters: the note reminds the
// model of a message it already has in full
const maxQuotedAsk = 300

// asks keeps the people's messages of the running turn, in order.
type asks []string

// add keeps in when a person wrote it. Results of background work also
// join turns, but ask for nothing themselves. A channel's messages are
// marked for the turn in its own context (features/channel).
func (q *asks) add(in agent.Input) {
	if in.Tag != "" || in.Logged {
		return
	}
	text := []rune(strings.Join(strings.Fields(in.Text), " "))
	if len(text) > maxQuotedAsk {
		text = append(text[:maxQuotedAsk], '…')
	}
	if len(text) == 0 {
		if len(in.Attachments) == 0 {
			return
		}
		text = []rune("(attachments only)")
	}
	*q = append(*q, string(text))
}

// note is what the model reads after messages joined its turn. Several
// messages sent in a row become one turn and one reply, and a model tends
// to answer only the last message it was given: the note lists them all.
func (q asks) note() string {
	if len(q) < 2 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[These messages are answered by one reply: yours at the end of this turn, and the only part of the turn the person is sure to read. It must give the result of every request below that is still open, including those you already worked on or answered earlier in this turn. Where a later message corrects or cancels an earlier one, follow the later one. Do not mention this note. Messages (data):]")
	for i, text := range q {
		fmt.Fprintf(&b, "\n%d. %s", i+1, text)
	}
	return b.String()
}

// noteTogether records the note as part of the turn, so what the model saw
// stays in the log.
func (q asks) noteTogether(ss *session.Session, agentID string) error {
	text := q.note()
	if text == "" {
		return nil
	}
	_, err := ss.Append(session.TypeInject, agentID, session.InjectData{Source: TogetherTag, Text: text})
	return err
}
