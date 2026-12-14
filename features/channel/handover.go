package channel

import (
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/session"
)

const handoverPrefix = "[handover] "

// repeatedHandover detects A → B → A → B → A followed by the same A → B
// request. Only count identical instructions and file references in each
// direction. Ordinary review iterations, reassignment, and a new human
// message break the sequence. Replay the channel log, including after restart.
func repeatedHandover(ss *session.Session, next Handover) bool {
	var back Handover
	count := 0
	for e := range ss.Backward() {
		switch e.Type {
		case TypeState:
			return false
		case TypeOwner:
			var owner OwnerData
			if e.Decode(&owner) != nil || owner.Reason != "handover" {
				return false
			}
		case session.TypeUserMessage:
			var msg session.UserMessage
			if e.Decode(&msg) != nil || !strings.HasPrefix(msg.Text, handoverPrefix) {
				return false
			}
		case TypeHandover:
			var prev Handover
			if e.Decode(&prev) != nil {
				return false
			}
			if count == 0 {
				if prev.From != next.To || prev.To != next.From {
					return false
				}
				back = prev
			}
			want := next
			if count%2 == 0 {
				want = back
			}
			if prev.From != want.From || prev.To != want.To || strings.TrimSpace(prev.Note) != strings.TrimSpace(want.Note) || !slices.Equal(prev.Files, want.Files) {
				return false
			}
			count++
			if count == 4 {
				return true
			}
		}
	}
	return false
}
