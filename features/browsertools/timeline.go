package browsertools

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	TimelineServiceKey = "browser-timeline"
	maxTimelineSteps   = 60
)

// StepRecord captures one browser action for the interactive Step Timeline &
// Keyframe Replay Inspector (far lighter and more inspectable than raw video).
type StepRecord struct {
	ID         string    `json:"id"`
	Seq        uint64    `json:"seq"`
	Agent      string    `json:"agent"`
	Action     string    `json:"action"` // open | click | type | hover | select | scroll | batch | screenshot | back | tab
	Summary    string    `json:"summary"`
	URL        string    `json:"url,omitempty"`
	Title      string    `json:"title,omitempty"`
	X          float64   `json:"x,omitempty"`
	Y          float64   `json:"y,omitempty"`
	Errors     []string  `json:"errors,omitempty"`
	DurationMs int64     `json:"durationMs"`
	At         time.Time `json:"at"`
	HasFrame   bool      `json:"hasFrame"`
}

type stepEntry struct {
	meta  StepRecord
	frame []byte
	mime  string
}

// timelineStore keeps a bounded ring buffer of browser steps and keyframe
// thumbnails per agent in memory.
type timelineStore struct {
	mu     sync.Mutex
	seq    atomic.Uint64
	agents map[string][]*stepEntry
}

func newTimelineStore() *timelineStore {
	return &timelineStore{agents: map[string][]*stepEntry{}}
}

func (ts *timelineStore) Record(rec StepRecord, frame []byte, mime string) StepRecord {
	seq := ts.seq.Add(1)
	rec.Seq = seq
	rec.ID = fmt.Sprintf("step-%d", seq)
	if rec.At.IsZero() {
		rec.At = time.Now().UTC()
	}
	if len(frame) > 0 {
		rec.HasFrame = true
		if mime == "" {
			mime = "image/png"
		}
	}
	e := &stepEntry{meta: rec, frame: frame, mime: mime}
	ts.mu.Lock()
	list := append(ts.agents[rec.Agent], e)
	if len(list) > maxTimelineSteps {
		list = list[len(list)-maxTimelineSteps:]
	}
	ts.agents[rec.Agent] = list
	ts.mu.Unlock()
	return rec
}

func (ts *timelineStore) List(agentID string) []StepRecord {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	src := ts.agents[agentID]
	out := make([]StepRecord, len(src))
	for i, e := range src {
		out[i] = e.meta
	}
	return out
}

func (ts *timelineStore) Frame(agentID, stepID string) ([]byte, string, bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, e := range ts.agents[agentID] {
		if e.meta.ID == stepID && len(e.frame) > 0 {
			cp := make([]byte, len(e.frame))
			copy(cp, e.frame)
			return cp, e.mime, true
		}
	}
	return nil, "", false
}

func (ts *timelineStore) Clear(agentID string) {
	ts.mu.Lock()
	delete(ts.agents, agentID)
	ts.mu.Unlock()
}
