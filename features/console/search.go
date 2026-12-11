package console

// Search across conversations (⌘K): the person's and agents' messages in
// every conversation the caller may see, newest first, each with a
// snippet around the match.

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/session"
)

const (
	maxSearchHits     = 30  // hits returned by default
	maxSearchLimit    = 200 // the most a caller may ask for
	maxHitsPerSession = 5
)

// mdPlain drops Markdown marks from a snippet (**bold**, `code`, # heads).
var mdPlain = strings.NewReplacer("**", "", "__", "", "`", "", "### ", "", "## ", "", "# ", "", "> ", "")

// SearchHit is one message found.
type SearchHit struct {
	Session string    `json:"session"`
	Seq     int64     `json:"seq"`
	Agent   string    `json:"agent,omitempty"` // who wrote it ("" = a person)
	From    string    `json:"from,omitempty"`  // a team member's name
	Snippet string    `json:"snippet"`
	Time    time.Time `json:"time"`
}

// snippetAround is about n runes of text around the first match of ql.
func snippetAround(text, ql string, n int) string {
	text = mdPlain.Replace(text)
	text = strings.Join(strings.Fields(text), " ")
	low := strings.ToLower(text)
	i := strings.Index(low, ql)
	if i < 0 {
		return ""
	}
	start := utf8.RuneCountInString(low[:i])
	r := []rune(text)
	from := max(0, start-n/3)
	to := min(len(r), from+n)
	out := string(r[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}

// scanner streams a session's events (session.Store).
type scanner interface {
	Scan(id string, from int64, fn func(session.Event) bool) error
}

// searchSessions finds q in the messages of the sessions ids (visible
// decides), streaming each log (never loading it into RAM): the newest
// limit hits (0 = maxSearchHits), at most maxHitsPerSession per session.
func searchSessions(ctx context.Context, st scanner, ids []string, q string, visible func(id string) bool, limit int) ([]SearchHit, error) {
	ql := strings.ToLower(strings.TrimSpace(q))
	hits := []SearchHit{}
	if utf8.RuneCountInString(ql) < 2 {
		return hits, nil
	}
	if limit <= 0 {
		limit = maxSearchHits
	}
	limit = min(limit, maxSearchLimit)
	// newest first; stable, so equal times keep session then log order
	trim := func() {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].Time.After(hits[j].Time) })
		if len(hits) > limit {
			hits = hits[:limit]
		}
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !visible(id) {
			continue
		}
		// a session's newest few: later matches push out earlier ones
		type found struct {
			hit  SearchHit
			text string
		}
		var mine []found
		n := 0
		_ = st.Scan(id, 0, func(e session.Event) bool {
			if n++; n%256 == 0 && ctx.Err() != nil {
				return false
			}
			var text, from string
			switch e.Type {
			case session.TypeUserMessage:
				var m session.UserMessage
				if e.Decode(&m) != nil {
					return true
				}
				text, from = m.Text, m.From
			case session.TypeAssistantMessage:
				var m session.AssistantMessage
				if e.Decode(&m) != nil {
					return true
				}
				text = m.Message.Text()
			default:
				return true
			}
			if text == "" || !strings.Contains(strings.ToLower(mdPlain.Replace(text)), ql) {
				return true
			}
			if len(mine) == maxHitsPerSession {
				mine = append(mine[:0], mine[1:]...)
			}
			mine = append(mine, found{SearchHit{Session: id, Seq: e.Seq, Agent: e.Agent, From: from, Time: e.Time}, text})
			return true
		})
		for _, f := range mine {
			f.hit.Snippet = snippetAround(f.text, ql, 90)
			hits = append(hits, f.hit)
		}
		if len(hits) >= 4*limit {
			trim()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	trim()
	return hits, nil
}
