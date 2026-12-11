package console

// Read position: per conversation, the last event the person has seen
// (any of their devices: it is kept with the session, in the side file
// "read"). The list shows how many replies came after it; opening the
// conversation shows 新消息 above the first of them.

import (
	"strconv"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/core/session"
)

const readFile = "read"

var readMu sync.Mutex

// readSeq is the session's read position. A conversation from before
// read positions counts as read up to now (it is written then).
func readSeq(ss *session.Session) int64 {
	readMu.Lock()
	defer readMu.Unlock()
	if b, err := ss.ReadState(readFile); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			return n
		}
	}
	n := ss.LastSeq()
	_ = ss.WriteState(readFile, []byte(strconv.FormatInt(n, 10)))
	return n
}

// readSeqOf is readSeq for session id of st, last its last seq, without
// loading the session.
func readSeqOf(st *session.Store, id string, last int64) int64 {
	readMu.Lock()
	defer readMu.Unlock()
	if b, err := st.ReadState(id, readFile); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			return n
		}
	}
	_ = st.WriteState(id, readFile, []byte(strconv.FormatInt(last, 10)))
	return last
}

// markRead moves the read position forward to seq (never back).
func markRead(ss *session.Session, seq int64) int64 {
	cur := readSeq(ss)
	readMu.Lock()
	defer readMu.Unlock()
	if total := ss.LastSeq(); seq > total {
		seq = total
	}
	if seq <= cur {
		return cur
	}
	_ = ss.WriteState(readFile, []byte(strconv.FormatInt(seq, 10)))
	return seq
}

// unreadCount counts the replies in the events it is given: each agent's
// turn that said something, and each approval asked.
type unreadCount struct {
	n    int
	said map[string]bool
}

func (u *unreadCount) step(e session.Event) {
	switch e.Type {
	case session.TypeAssistantMessage:
		var m session.AssistantMessage
		if u.said == nil {
			u.said = map[string]bool{}
		}
		if e.Decode(&m) == nil && strings.TrimSpace(m.Message.Text()) != "" && !isQuietHeartbeatText(m.Message.Text()) && !u.said[e.Agent] {
			u.said[e.Agent] = true
			u.n++
		}
	case session.TypeTurnStart:
		if u.said != nil {
			u.said[e.Agent] = false
		}
	case session.TypeApprovalAsked:
		u.n++
	}
}

// unread counts the replies after the read position: each agent's turn
// that said something, and each approval asked.
func unread(ss *session.Session, from int64) int {
	var u unreadCount
	evs := ss.View()
	for _, e := range evs[min(max(from, 0), int64(len(evs))):] {
		u.step(e)
	}
	return u.n
}

func isQuietHeartbeatText(s string) bool {
	t := strings.TrimRight(strings.TrimSpace(s), ".。!！")
	return strings.EqualFold(t, "NO_NUDGE")
}
