package console

// Session list rows (GET /api/sessions/summary) without loading every
// session: the count and time of the last event come from the store's
// sidecar (session.Store.Info), and what the row shows (its last line,
// unread replies, whether a channel was deleted) is folded incrementally
// from the log (session.Store.Scan): each request reads only what was
// appended since the previous one.

import (
	"sync"

	"github.com/hedeqiang/crewbase/core/session"
)

type summaryEntry struct {
	seq     int64     // events folded into last / deleted
	last    *LastLine // latest visible line
	deleted bool      // a channel's latest channel/state says deleted

	read int64 // the read position unread counts from
	useq int64 // events folded into unread
	u    unreadCount
}

type summaryCache struct {
	mu sync.Mutex
	m  map[string]*summaryEntry
}

func newSummaryCache() *summaryCache { return &summaryCache{m: map[string]*summaryEntry{}} }

func (e *summaryEntry) fold(ev session.Event) {
	switch ev.Type {
	case "channel/state":
		var st map[string]string
		e.deleted = ev.Decode(&st) == nil && st["state"] == "deleted"
	default:
		if l := lineOf(ev); l != nil {
			e.last = l
		}
	}
}

// of is the list row of session m; false leaves it out (a deleted
// channel, or one that cannot be read).
func (c *summaryCache) of(st *session.Store, m session.Meta) (SessionSummary, bool) {
	in, err := st.Info(m.ID)
	if err != nil {
		return SessionSummary{}, false
	}
	read := readSeqOf(st, m.ID, in.LastSeq)

	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[m.ID]
	if e == nil || e.seq > in.LastSeq {
		e = &summaryEntry{read: -1}
		c.m[m.ID] = e
	}
	if e.read != read {
		e.read, e.useq, e.u = read, read, unreadCount{}
	}
	if from := min(e.seq, e.useq); from < in.LastSeq {
		err := st.Scan(m.ID, from, func(ev session.Event) bool {
			if ev.Seq > in.LastSeq {
				return false
			}
			if ev.Seq > e.seq {
				e.fold(ev)
				e.seq = ev.Seq
			}
			if ev.Seq > e.useq {
				e.u.step(ev)
				e.useq = ev.Seq
			}
			return true
		})
		if err != nil {
			delete(c.m, m.ID)
			return SessionSummary{}, false
		}
	}
	if m.Kind == "channel" && e.deleted {
		return SessionSummary{}, false
	}
	sum := SessionSummary{Meta: m, Updated: m.Created, Events: in.LastSeq, Read: read, Unread: e.u.n}
	if e.last != nil {
		l := *e.last
		sum.Last = &l
	}
	if in.LastSeq > 0 {
		sum.Updated = in.LastTime
	}
	return sum, true
}
