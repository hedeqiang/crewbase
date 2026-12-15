package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------- SSE hub
//
// Publish runs on hot paths (every streamed model token), so it does the
// work of an event once, whatever the number of subscribers: the payload
// is marshalled into one SSE frame, its routing keys are read once, and
// each subscriber gets the same pre-encoded bytes on a bounded queue.
// Publish never blocks on a subscriber: one whose queue is full is
// disconnected, so its EventSource reconnects and resyncs over REST
// (dropping single frames instead would silently break the stream the UI
// assembles, e.g. the chunks of a reply). Each subscriber's queue is
// FIFO, so events published in order (one session's stream chunks) reach
// it in that order.

// Event is one published update as a filter sees it.
type Event struct {
	Type string
	// Data is the payload as published. Read-only: it is shared by every
	// subscriber's filter call.
	Data any
	// Keys are the payload's routing keys, read once per event.
	Keys EventKeys
	// Malformed is set when the routing keys could not be read; a filter
	// must then hide the event from anyone not allowed to see everything.
	Malformed bool
}

// EventKeys are the string values of the routing fields at the top level
// of an event's JSON payload ("" when absent or not a string).
type EventKeys struct {
	Team    string // "team"
	Agent   string // "agent"
	ID      string // "id"
	Session string // "session"
	Channel string // "channel"
	Root    string // "root"
}

// Filter decides whether the subscriber of deviceID receives e. It is
// called outside the hub's lock and may look up agents and sessions.
type Filter func(deviceID string, e *Event) bool

// subQueue is how many frames a subscriber may fall behind before it is
// disconnected and has to resync.
const subQueue = 256

// variables for tests
var (
	// sseWriteTimeout bounds each write to an SSE client, so a client that
	// stopped reading frees its goroutine.
	sseWriteTimeout = 30 * time.Second
	ssePing         = 20 * time.Second
)

type subscriber struct {
	desktop  bool
	deviceID string
	q        chan []byte   // pre-encoded SSE frames
	gone     chan struct{} // closed when the hub drops the subscriber
	dropped  bool          // guarded by Hub.mu
}

// Hub fans messages out to SSE subscribers.
type Hub struct {
	mu     sync.Mutex                    // serializes changes to subs
	subs   atomic.Pointer[[]*subscriber] // copy-on-write; never mutated in place
	filter atomic.Pointer[Filter]
}

// SetFilter decides per subscriber which messages it receives (e.g. only
// what the person behind the device may see). nil = everything.
func (h *Hub) SetFilter(f Filter) {
	if f == nil {
		h.filter.Store(nil)
		return
	}
	h.filter.Store(&f)
}

func NewHub() *Hub { return &Hub{} }

func (h *Hub) list() []*subscriber {
	if p := h.subs.Load(); p != nil {
		return *p
	}
	return nil
}

func (h *Hub) subscribe(deviceID string) *subscriber {
	return h.subscribeDevice(deviceID, false)
}
func (h *Hub) subscribeDevice(deviceID string, desktop bool) *subscriber {
	s := &subscriber{desktop: desktop, deviceID: deviceID, q: make(chan []byte, subQueue), gone: make(chan struct{})}
	h.mu.Lock()
	old := h.list()
	next := make([]*subscriber, len(old), len(old)+1)
	copy(next, old)
	next = append(next, s)
	h.subs.Store(&next)
	h.mu.Unlock()
	return s
}

// dropWhere removes the subscribers drop selects and closes their gone
// channels (the frame queue is never closed: Publish may still hold it).
func (h *Hub) dropWhere(drop func(*subscriber) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	old := h.list()
	var next []*subscriber
	changed := false
	for _, s := range old {
		if drop(s) {
			if !s.dropped {
				s.dropped = true
				close(s.gone)
			}
			changed = true
			continue
		}
		next = append(next, s)
	}
	if changed {
		h.subs.Store(&next)
	}
}

func (h *Hub) drop(s *subscriber) { h.dropWhere(func(x *subscriber) bool { return x == s }) }

func (h *Hub) kick(deviceID string) {
	if deviceID == "" {
		return
	}
	h.dropWhere(func(s *subscriber) bool { return s.deviceID == deviceID })
}

// Close ends every open SSE stream so http.Server.Shutdown returns immediately.
func (h *Hub) Close() { h.dropWhere(func(*subscriber) bool { return true }) }

// Publish sends to every subscriber; slow subscribers whose buffer is full are
// closed so EventSource reconnects and resyncs via the REST API.
func (h *Hub) Publish(typ string, data any) { h.publish(typ, data, false) }

// PublishDesktop excludes mobile and viewer streams even if they share
// an empty device ID with a local desktop token.
func (h *Hub) PublishDesktop(typ string, data any) { h.publish(typ, data, true) }

// frameWriter sizes the frame when the encoder hands us the JSON, so
// even a large tool result needs just one buffer for all subscribers.
type frameWriter struct {
	typ   string
	frame []byte
	start int // byte offset of the JSON payload
}

func (w *frameWriter) Write(p []byte) (int, error) {
	if w.frame == nil {
		w.frame = make([]byte, 0, len(w.typ)+len(p)+16)
		w.frame = append(w.frame, "event: "...)
		w.frame = append(w.frame, w.typ...)
		w.frame = append(w.frame, "\ndata: "...)
		w.start = len(w.frame)
	}
	w.frame = append(w.frame, p...)
	return len(p), nil
}

func (h *Hub) publish(typ string, data any, desktopOnly bool) {
	subs := h.list()
	if len(subs) == 0 || strings.ContainsAny(typ, "\r\n") {
		return
	}
	// Encode directly into the frame. Encoder supplies the first newline
	// after the JSON value, and SSE needs one more to dispatch the event.
	writer := frameWriter{typ: typ}
	if err := json.NewEncoder(&writer).Encode(data); err != nil {
		return
	}
	frame := append(writer.frame, '\n')
	var ev *Event
	fp := h.filter.Load()
	if fp != nil {
		keys, err := routingKeys(data, frame[writer.start:len(frame)-2])
		ev = &Event{Type: typ, Data: data, Keys: keys, Malformed: err != nil}
	}
	// several streams of one device (tabs) share one verdict
	type verdict struct {
		dev string
		ok  bool
	}
	seen := make([]verdict, 0, 32)
	for _, s := range subs {
		if desktopOnly && !s.desktop {
			continue
		}
		if fp != nil {
			ok, known := false, false
			for _, v := range seen {
				if v.dev == s.deviceID {
					ok, known = v.ok, true
					break
				}
			}
			if !known {
				ok = (*fp)(s.deviceID, ev)
				seen = append(seen, verdict{s.deviceID, ok})
			}
			if !ok {
				continue
			}
		}
		select {
		case s.q <- frame:
		default:
			h.drop(s)
		}
	}
}

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, deviceID string, desktop bool) {
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	rc := http.NewResponseController(w)
	// The stream lives as long as the client: no read deadline (the
	// request has no body), and a deadline per write instead of one for
	// the whole response.
	_ = rc.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	s := h.subscribeDevice(deviceID, desktop)
	defer h.drop(s)
	write := func(b []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		_, err := w.Write(b)
		return err == nil
	}
	flush := func() bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		err := rc.Flush()
		return err == nil || errors.Is(err, http.ErrNotSupported)
	}
	if !write([]byte("event: hello\ndata: {}\n\n")) || !flush() {
		return
	}
	tick := time.NewTicker(ssePing)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.gone:
			return // the device was revoked or fell behind and needs to resync
		case <-tick.C:
			if !write([]byte(": ping\n\n")) || !flush() {
				return
			}
		case b := <-s.q:
			if !write(b) {
				return
			}
			// send what else is queued in the same flush (token bursts)
		drain:
			for i := 0; i < subQueue; i++ {
				select {
				case b := <-s.q:
					if !write(b) {
						return
					}
				default:
					break drain
				}
			}
			if !flush() {
				return
			}
		}
	}
}

// ---------------------------------------------------------------- routing keys

var errMalformed = errors.New("gateway: malformed event payload")

// routingKeys reads the routing fields of an event: straight from common
// map payloads, else by scanning the top level of its JSON encoding
// (nested values are skipped, not decoded).
func routingKeys(data any, payload []byte) (EventKeys, error) {
	var k EventKeys
	switch d := data.(type) {
	case nil:
		return k, nil
	case map[string]any:
		str := func(key string) string { v, _ := d[key].(string); return v }
		k = EventKeys{Team: str("team"), Agent: str("agent"), ID: str("id"), Session: str("session"), Channel: str("channel"), Root: str("root")}
		return k, nil
	case map[string]string:
		k = EventKeys{Team: d["team"], Agent: d["agent"], ID: d["id"], Session: d["session"], Channel: d["channel"], Root: d["root"]}
		return k, nil
	}
	return scanKeys(payload)
}

func (k *EventKeys) field(name []byte) *string {
	switch string(name) { // no allocation: compiler-optimized comparison
	case "team":
		return &k.Team
	case "agent":
		return &k.Agent
	case "id":
		return &k.ID
	case "session":
		return &k.Session
	case "channel":
		return &k.Channel
	case "root":
		return &k.Root
	}
	return nil
}

// scanKeys reads the routing keys from the top-level object of a JSON
// document. Like decoding into map[string]any: keys match exactly, the
// last duplicate wins, a non-string value counts as "", and a document
// that is not an object has no keys.
func scanKeys(b []byte) (EventKeys, error) {
	var k EventKeys
	i := skipWS(b, 0)
	if i >= len(b) {
		return k, errMalformed
	}
	if b[i] != '{' {
		_, err := skipValue(b, i)
		return k, err
	}
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return k, nil
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return k, errMalformed
		}
		end, esc, err := scanString(b, i)
		if err != nil {
			return k, err
		}
		var dst *string
		if esc {
			var name string
			if json.Unmarshal(b[i:end], &name) != nil {
				return k, errMalformed
			}
			dst = k.field([]byte(name))
		} else {
			dst = k.field(b[i+1 : end-1])
		}
		i = skipWS(b, end)
		if i >= len(b) || b[i] != ':' {
			return k, errMalformed
		}
		i = skipWS(b, i+1)
		if i >= len(b) {
			return k, errMalformed
		}
		if dst != nil && b[i] == '"' {
			end, esc, err = scanString(b, i)
			if err != nil {
				return k, err
			}
			if esc {
				if json.Unmarshal(b[i:end], dst) != nil {
					return k, errMalformed
				}
			} else {
				*dst = string(b[i+1 : end-1])
			}
		} else {
			if dst != nil {
				*dst = ""
			}
			if end, err = skipValue(b, i); err != nil {
				return k, err
			}
		}
		i = skipWS(b, end)
		if i >= len(b) {
			return k, errMalformed
		}
		switch b[i] {
		case ',':
			i = skipWS(b, i+1)
		case '}':
			return k, nil
		default:
			return k, errMalformed
		}
	}
}

func skipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// scanString returns the index after the string starting at b[i] (a '"')
// and whether it contains escapes.
func scanString(b []byte, i int) (end int, esc bool, err error) {
	j := i + 1
	for {
		q := bytes.IndexByte(b[j:], '"')
		if q < 0 {
			return 0, false, errMalformed
		}
		q += j
		n := 0
		for p := q - 1; p > i && b[p] == '\\'; p-- {
			n++
		}
		if n%2 == 0 {
			return q + 1, bytes.IndexByte(b[i+1:q], '\\') >= 0, nil
		}
		j = q + 1
	}
}

// skipValue returns the index after the JSON value starting at b[i].
func skipValue(b []byte, i int) (int, error) {
	switch b[i] {
	case '"':
		end, _, err := scanString(b, i)
		return end, err
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				end, _, err := scanString(b, i)
				if err != nil {
					return 0, err
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, nil
				}
			}
			i++
		}
		return 0, errMalformed
	}
	j := i
	for j < len(b) {
		switch b[j] {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			if j == i {
				return 0, errMalformed
			}
			return j, nil
		}
		j++
	}
	if j == i {
		return 0, errMalformed
	}
	return j, nil
}
