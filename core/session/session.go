// Package session implements the append-only session log, the single source
// of truth. Model history, UI, audit, fork and crash recovery are all
// projections of it. Files are `sessions/<id>/session.v1.jsonl`; written
// files are never rewritten.
package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the context key of the session store.
const ServiceKey = "sessions"

// Version is the current log format version.
const Version = 1

// Well-known event types. Plugins may define their own (namespaced) types.
const (
	TypeCreated          = "session/created"
	TypeUserMessage      = "message/user"
	TypeAssistantMessage = "message/assistant"
	TypeInject           = "agent/inject"
	TypeReaction         = "message/reaction" // an emoji on a message (features/reactions)
	TypePin              = "message/pin"      // a message pinned to the top (features/reactions)
	TypeToolCall         = "tool/call"
	TypeToolResult       = "tool/result"
	TypeToolPruned       = "tool/pruned"
	TypeToolProgress     = "tool/progress" // where a running call stands (tools.Progress)
	TypeTurnStart        = "turn/start"
	TypeTurnEnd          = "turn/end"
	TypeStepStart        = "step/start"
	TypeStepEnd          = "step/end"
	TypeModelSwitched    = "model/switched"
	// TypeModelChosen: a person made another model the agent's first.
	TypeModelChosen     = "model/chosen"
	TypeCompaction      = "compaction/summary"
	TypeApprovalAsked   = "approval/asked"
	TypeApprovalDecided = "approval/decided"
	TypeApprovalPolicy  = "approval/policy"
	TypeModeChanged     = "mode/changed"
	TypeInputQueued     = "input/queued"
	TypeInputClaimed    = "input/claimed"
	TypeInputCancelled  = "input/cancelled"
	TypeQueuePaused     = "queue/paused"
	TypeQueueResumed    = "queue/resumed"
	TypeError           = "turn/error"
	TypeNotice          = "notice"
	TypeRewind          = "history/rewind"
)

// Event is one log record.
type Event struct {
	V       int             `json:"v"`
	Seq     int64           `json:"seq"`
	Time    time.Time       `json:"time"`
	Session string          `json:"session"`
	Type    string          `json:"type"`
	Agent   string          `json:"agent,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Decode unmarshals the event data.
func (e Event) Decode(v any) error {
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, v)
}

// Meta describes a session.
type Meta struct {
	ID     string   `json:"id"`
	Title  string   `json:"title,omitempty"`
	Kind   string   `json:"kind"` // agent | channel
	Agents []string `json:"agents,omitempty"`
	Folder string   `json:"folder,omitempty"`
	// Team of a channel ("" = the default team).
	Team      string `json:"team,omitempty"`
	Parent    string `json:"parent,omitempty"`    // forked from session id
	ParentSeq int64  `json:"parentSeq,omitempty"` // source event seq the branch forked at
	// Topic is a short generated description of what the session is about.
	Topic   string    `json:"topic,omitempty"`
	Created time.Time `json:"created"`
	// Deleted: a deleted channel. Its log is kept for auditing, but it is
	// gone for people: lists, counts and lookups leave it out.
	Deleted bool `json:"deleted,omitempty"`
}

// Appended is emitted after every successful append (scoped to the agent).
type Appended struct {
	Session string
	Event   Event
}

// OnEvent notifies that an event was durably appended.
var OnEvent = kernel.NewEmit[Appended]("session/event")

const (
	metaFileName = "meta.json"
	maxOpenFiles = 64
)

// Store is the `sessions` service.
type Store struct {
	dir  string // "" = in-memory
	host *kernel.Host

	mu       sync.Mutex
	sessions map[string]*Session

	fdMu      sync.Mutex
	openFiles []*Session
}

// NewStore creates a store rooted at dir ("" keeps everything in memory).
func NewStore(h *kernel.Host, dir string) (*Store, error) {
	s := &Store{dir: dir, host: h, sessions: map[string]*Session{}}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Session is an open, append-only log.
type Session struct {
	store      *Store
	id         string // immutable after creation/load
	metaMu     sync.Mutex
	meta       Meta
	mu         sync.Mutex
	events     []Event
	file       *os.File
	failAppend error // test hook: force append failures

	projMu sync.Mutex
	projs  map[projKey]*projCache
}

// Create creates a new session.
func (s *Store) Create(meta Meta) (*Session, error) {
	if meta.ID == "" {
		meta.ID = NewID("s")
	}
	if meta.Created.IsZero() {
		meta.Created = time.Now().UTC()
	}
	s.mu.Lock()
	if _, ok := s.sessions[meta.ID]; ok {
		s.mu.Unlock()
		return nil, fmt.Errorf("session %s exists", meta.ID)
	}
	ss := &Session{store: s, id: meta.ID, meta: meta}
	s.sessions[meta.ID] = ss
	s.mu.Unlock()

	rollback := func() {
		_ = ss.Close()
		s.mu.Lock()
		if s.sessions[meta.ID] == ss {
			delete(s.sessions, meta.ID)
		}
		s.mu.Unlock()
	}

	if s.dir != "" {
		d := filepath.Join(s.dir, meta.ID)
		if err := os.MkdirAll(d, 0o700); err != nil {
			rollback()
			return nil, err
		}
		if _, err := os.Stat(filepath.Join(d, logName())); err == nil {
			rollback()
			return nil, fmt.Errorf("session %s exists on disk", meta.ID)
		}
	}
	if _, err := ss.Append(TypeCreated, "", meta); err != nil {
		rollback()
		return nil, err
	}
	ss.writeMetaSidecar(meta)
	return ss, nil
}

func logName() string { return fmt.Sprintf("session.v%d.jsonl", Version) }

func (ss *Session) writeMetaSidecar(m Meta) {
	d := ss.Dir()
	if d == "" {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = atomicfile.WriteFile(filepath.Join(d, metaFileName), b, 0o600)
}

func readMetaSidecar(dir string) (Meta, bool) {
	b, err := os.ReadFile(filepath.Join(dir, metaFileName))
	if err != nil {
		return Meta{}, false
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil || m.ID == "" {
		return Meta{}, false
	}
	return m, true
}

func readMetaFromLog(path string) (Meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var (
		m     Meta
		found bool
	)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			if !sc.Scan() {
				break
			}
			return Meta{}, fmt.Errorf("%s: corrupt line: %w", path, err)
		}
		if e.V > Version {
			return Meta{}, fmt.Errorf("%s: log version %d is newer than supported %d", path, e.V, Version)
		}
		if !found {
			if e.Type != TypeCreated {
				return Meta{}, fmt.Errorf("%s: missing %s", path, TypeCreated)
			}
			if err := e.Decode(&m); err != nil {
				return Meta{}, err
			}
			found = true
			continue
		}
		if e.Type == "session/meta" {
			_ = e.Decode(&m)
		}
	}
	if err := sc.Err(); err != nil {
		return Meta{}, err
	}
	if !found {
		return Meta{}, fmt.Errorf("%s: missing %s", path, TypeCreated)
	}
	return m, nil
}

// Get returns an open session, loading it from disk if needed.
func (s *Store) Get(id string) (*Session, error) {
	s.mu.Lock()
	ss, ok := s.sessions[id]
	s.mu.Unlock()
	if ok {
		return ss, nil
	}
	if s.dir == "" {
		return nil, fmt.Errorf("session %s not found", id)
	}
	events, err := readLog(filepath.Join(s.dir, id, logName()))
	if err != nil {
		return nil, err
	}
	if len(events) == 0 || events[0].Type != TypeCreated {
		return nil, fmt.Errorf("session %s: missing %s", id, TypeCreated)
	}
	ss = &Session{store: s, id: id, events: events}
	if err := events[0].Decode(&ss.meta); err != nil {
		return nil, err
	}
	// Apply meta updates recorded after creation.
	for _, e := range events {
		if e.Type == "session/meta" {
			_ = e.Decode(&ss.meta)
		}
	}
	if ss.meta.ID != "" {
		ss.id = ss.meta.ID
	} else {
		ss.meta.ID = id
	}
	// Lazily backfill meta.json for legacy sessions.
	if _, ok := readMetaSidecar(filepath.Join(s.dir, id)); !ok {
		ss.writeMetaSidecar(ss.meta)
	}
	s.mu.Lock()
	if prev, ok := s.sessions[id]; ok {
		ss = prev
	} else {
		s.sessions[id] = ss
	}
	s.mu.Unlock()
	return ss, nil
}

// List returns all sessions' meta, newest first, reading lightweight meta.json
// sidecars without loading unopened sessions' full event histories into RAM.
func (s *Store) List() []Meta {
	byID := map[string]Meta{}
	s.mu.Lock()
	for id, ss := range s.sessions {
		byID[id] = ss.Meta()
	}
	s.mu.Unlock()

	if s.dir != "" {
		entries, _ := os.ReadDir(s.dir)
		var todo []string
		for _, e := range entries {
			if e.IsDir() {
				if _, ok := byID[e.Name()]; !ok {
					todo = append(todo, e.Name())
				}
			}
		}
		if len(todo) > 0 {
			loaded := s.loadMetaAll(todo)
			for _, m := range loaded {
				if _, ok := byID[m.ID]; !ok {
					byID[m.ID] = m
				}
			}
		}
	}

	out := make([]Meta, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

func (s *Store) loadMetaAll(ids []string) []Meta {
	workers := min(runtime.GOMAXPROCS(0), 4, len(ids))
	next := make(chan string)
	var (
		mu  sync.Mutex
		out []Meta
		wg  sync.WaitGroup
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range next {
				dir := filepath.Join(s.dir, id)
				m, ok := readMetaSidecar(dir)
				if !ok {
					var err error
					m, err = readMetaFromLog(filepath.Join(dir, logName()))
					if err != nil {
						continue
					}
					if m.ID == "" {
						m.ID = id
					}
					if b, err := json.Marshal(m); err == nil {
						_ = atomicfile.WriteFile(filepath.Join(dir, metaFileName), b, 0o600)
					}
				}
				mu.Lock()
				out = append(out, m)
				mu.Unlock()
			}
		}()
	}
	for _, id := range ids {
		next <- id
	}
	close(next)
	wg.Wait()
	return out
}

func readLog(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			// A torn final line after a crash is dropped; anything else is corruption.
			if !sc.Scan() {
				break
			}
			return nil, fmt.Errorf("%s: corrupt line %d: %w", path, len(out)+1, err)
		}
		if e.V > Version {
			return nil, fmt.Errorf("%s: log version %d is newer than supported %d", path, e.V, Version)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// ID returns the session id.
func (ss *Session) ID() string { return ss.id }

// Meta returns a copy of the session meta.
func (ss *Session) Meta() Meta {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	m := ss.meta
	m.Agents = append([]string(nil), m.Agents...)
	return m
}

// UpdateMeta records a meta change as an event.
func (ss *Session) UpdateMeta(fn func(*Meta)) error {
	ss.metaMu.Lock()
	defer ss.metaMu.Unlock()
	m := ss.Meta()
	fn(&m)
	m.ID = ss.id
	if _, err := ss.Append("session/meta", "", m); err != nil {
		return err
	}
	ss.mu.Lock()
	ss.meta = m
	ss.mu.Unlock()
	ss.writeMetaSidecar(m)
	return nil
}

// Append durably records an event. When it returns an error, the event did
// not happen (callers such as approval must fail closed).
func (ss *Session) Append(typ, agent string, data any) (Event, error) {
	var raw json.RawMessage
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return Event{}, err
		}
		raw = b
	}
	var openedFile bool
	ss.mu.Lock()
	if ss.failAppend != nil {
		err := ss.failAppend
		ss.mu.Unlock()
		return Event{}, err
	}
	e := Event{V: Version, Seq: int64(len(ss.events)) + 1, Time: time.Now().UTC(), Session: ss.id, Type: typ, Agent: agent, Data: raw}
	if ss.store.dir != "" {
		if ss.file == nil {
			f, err := os.OpenFile(filepath.Join(ss.store.dir, ss.id, logName()), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				ss.mu.Unlock()
				return Event{}, err
			}
			ss.file = f
		}
		var off int64
		hasOff := false
		if fi, err := ss.file.Stat(); err == nil {
			off = fi.Size()
			hasOff = true
		}
		line, err := json.Marshal(e)
		if err != nil {
			ss.mu.Unlock()
			return Event{}, err
		}
		if _, err := ss.file.Write(append(line, '\n')); err != nil {
			if hasOff {
				_ = ss.file.Truncate(off)
			}
			ss.mu.Unlock()
			return Event{}, err
		}
		if needsFsync(typ) {
			if err := ss.file.Sync(); err != nil {
				if hasOff {
					_ = ss.file.Truncate(off)
				}
				ss.mu.Unlock()
				return Event{}, err
			}
		}
		openedFile = true
	}
	ss.events = append(ss.events, e)
	ss.mu.Unlock()
	if openedFile {
		ss.store.touchOpenFile(ss)
	}
	if ss.store.host != nil {
		OnEvent.Emit(kernel.For(ss.store.host, agent), Appended{Session: ss.id, Event: e})
	}
	return e, nil
}

// needsFsync returns true for fail-closed audit, approval, and turn-boundary
// events that must hit stable storage before returning. High-frequency events
// still write atomically with truncate-on-error rollback and flush on the next
// boundary or file close.
func needsFsync(typ string) bool {
	switch typ {
	case TypeCreated, "session/meta",
		TypeApprovalAsked, TypeApprovalDecided, TypeApprovalPolicy,
		TypeTurnEnd, TypeModelSwitched, "channel/handover":
		return true
	}
	return false
}

// MustAppend appends and panics on failure (for events whose loss is a bug).
func (ss *Session) MustAppend(typ, agent string, data any) Event {
	e, err := ss.Append(typ, agent, data)
	if err != nil {
		panic(err)
	}
	return e
}

// SetFailAppend forces Append to fail (testing fail-closed paths).
func (ss *Session) SetFailAppend(err error) {
	ss.mu.Lock()
	ss.failAppend = err
	ss.mu.Unlock()
}

// Dir is the directory the session's log lives in ("" for an in-memory
// store).
func (ss *Session) Dir() string {
	if ss.store == nil || ss.store.dir == "" {
		return ""
	}
	return filepath.Join(ss.store.dir, ss.id)
}

func validStateName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return false
	}
	return true
}

// WriteState stores a small side file next to the log (name must be a
// plain file name). It is state a feature can rebuild, not history: it is
// not part of the event log and not replayed. No-op in memory.
func (ss *Session) WriteState(name string, b []byte) error {
	if !validStateName(name) {
		return fmt.Errorf("session: invalid state file name %q", name)
	}
	d := ss.Dir()
	if d == "" {
		return nil
	}
	return atomicfile.WriteFile(filepath.Join(d, name), b, 0o600)
}

// ReadState reads a side file written by WriteState.
func (ss *Session) ReadState(name string) ([]byte, error) {
	if !validStateName(name) {
		return nil, fmt.Errorf("session: invalid state file name %q", name)
	}
	d := ss.Dir()
	if d == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(d, name))
}

// Events returns a snapshot of all events.
func (ss *Session) Events() []Event {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return append([]Event(nil), ss.events...)
}

// LastSeq returns the sequence number of the last recorded event, or 0 if empty.
func (ss *Session) LastSeq() int64 {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if n := len(ss.events); n > 0 {
		return ss.events[n-1].Seq
	}
	return 0
}

// Since returns events with Seq > seq.
func (ss *Session) Since(seq int64) []Event {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if seq < 0 {
		seq = 0
	}
	if int(seq) >= len(ss.events) {
		return nil
	}
	return append([]Event(nil), ss.events[seq:]...)
}

// Last returns the latest event of the given type.
func (ss *Session) Last(typ string) (Event, bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for i := len(ss.events) - 1; i >= 0; i-- {
		if ss.events[i].Type == typ {
			return ss.events[i], true
		}
	}
	return Event{}, false
}

func (ss *Session) closeFileOnly() error {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.file != nil {
		err := ss.file.Close()
		ss.file = nil
		return err
	}
	return nil
}

// Close releases the file handle.
func (ss *Session) Close() error {
	err := ss.closeFileOnly()
	if ss.store != nil {
		ss.store.untrackOpenFile(ss)
	}
	return err
}

func (s *Store) touchOpenFile(ss *Session) {
	s.fdMu.Lock()
	for i, x := range s.openFiles {
		if x == ss {
			s.openFiles = append(s.openFiles[:i], s.openFiles[i+1:]...)
			break
		}
	}
	s.openFiles = append(s.openFiles, ss)
	var victims []*Session
	for len(s.openFiles) > maxOpenFiles {
		v := s.openFiles[0]
		s.openFiles = s.openFiles[1:]
		if v != ss {
			victims = append(victims, v)
		}
	}
	s.fdMu.Unlock()
	for _, v := range victims {
		_ = v.closeFileOnly()
	}
}

func (s *Store) untrackOpenFile(ss *Session) {
	s.fdMu.Lock()
	defer s.fdMu.Unlock()
	for i, x := range s.openFiles {
		if x == ss {
			s.openFiles = append(s.openFiles[:i], s.openFiles[i+1:]...)
			break
		}
	}
}

// Fork creates a new session containing this session's events up to and
// including seq (a turn boundary). The new log starts with session/created
// and replays the copied events under new sequence numbers.
func (s *Store) Fork(src *Session, uptoSeq int64, meta Meta) (*Session, error) {
	sm := src.Meta()
	if sm.Deleted {
		return nil, fmt.Errorf("session %s is deleted", src.ID())
	}
	evs := src.Events()
	if uptoSeq <= 0 && len(evs) > 0 {
		uptoSeq = evs[len(evs)-1].Seq
	}
	// If uptoSeq lands right on an assistant message before its immediately
	// trailing step/end or turn/end closing records, extend uptoSeq to include
	// them so the forked turn is cleanly finalized with its stats & trace.
	for i, e := range evs {
		if e.Seq != uptoSeq {
			continue
		}
		if e.Type == TypeAssistantMessage {
			for j := i + 1; j < len(evs); j++ {
				nxt := evs[j]
				if nxt.Agent == e.Agent && (nxt.Type == TypeStepEnd || nxt.Type == TypeTurnEnd) {
					uptoSeq = nxt.Seq
					if nxt.Type == TypeTurnEnd {
						break
					}
					continue
				}
				break
			}
		}
		break
	}
	meta.Parent = src.ID()
	meta.ParentSeq = uptoSeq
	if meta.Kind == "" {
		meta.Kind = sm.Kind
		meta.Agents = append([]string(nil), sm.Agents...)
	}
	if meta.Folder == "" {
		meta.Folder = sm.Folder
	}
	if meta.Team == "" {
		meta.Team = sm.Team
	}
	ns, err := s.Create(meta)
	if err != nil {
		return nil, err
	}
	// events are numbered afresh in the fork (meta events are not copied):
	// what points at another event by its seq is pointed at its new one
	var olds, news []int64
	at := func(old int64) int64 { // the new seq of the last copied event at or before old
		i := sort.Search(len(olds), func(i int) bool { return olds[i] > old })
		if i == 0 {
			return 0
		}
		return news[i-1]
	}
	for _, e := range evs {
		if e.Seq > uptoSeq {
			break
		}
		switch e.Type {
		case TypeCreated, "session/meta", TypeToolProgress, TypeInputQueued, TypeInputClaimed, TypeInputCancelled:
			continue
		}
		data := renumber(e, at)
		ne, err := ns.Append(e.Type, e.Agent, data)
		if err != nil {
			return nil, err
		}
		olds, news = append(olds, e.Seq), append(news, ne.Seq)
	}
	return ns, nil
}

// DeleteFork marks a forked branch session as deleted and reparents any
// non-deleted child branches to its parent so the branch tree stays intact.
// Non-forked sessions (Parent == "") cannot be deleted with this method.
func (s *Store) DeleteFork(id string) error {
	ss, err := s.Get(id)
	if err != nil {
		return err
	}
	m := ss.Meta()
	if m.Deleted {
		return nil
	}
	if m.Parent == "" {
		return fmt.Errorf("session %s is not a forked branch", id)
	}
	if err := ss.UpdateMeta(func(mm *Meta) { mm.Deleted = true }); err != nil {
		return err
	}
	// Reparent any direct child branches so they remain reachable.
	for _, other := range s.List() {
		if other.Deleted || other.Parent != id {
			continue
		}
		if child, err := s.Get(other.ID); err == nil {
			_ = child.UpdateMeta(func(cm *Meta) { cm.Parent = m.Parent })
		}
	}
	return nil
}

// renumber returns e's data with the seqs it refers to mapped by at:
// a compaction's cut, a rewind's start, a reply's quoted message.
func renumber(e Event, at func(int64) int64) any {
	switch e.Type {
	case TypeCompaction:
		var c CompactionData
		if e.Decode(&c) == nil {
			c.UptoSeq = at(c.UptoSeq)
			return keepOthers(e.Data, map[string]any{"uptoSeq": c.UptoSeq})
		}
	case TypeRewind:
		var r RewindData
		if e.Decode(&r) == nil && r.From > 0 {
			// the first copied event at or after From starts the span
			return keepOthers(e.Data, map[string]any{"from": at(r.From-1) + 1})
		}
	case TypeUserMessage:
		var m UserMessage
		if e.Decode(&m) == nil && m.Reply != nil && m.Reply.Seq > 0 {
			q := *m.Reply
			q.Seq = at(q.Seq)
			return keepOthers(e.Data, map[string]any{"reply": q})
		}
	}
	return e.Data
}

// keepOthers is raw with the fields of set replaced (fields it does not
// name are kept as they were).
func keepOthers(raw json.RawMessage, set map[string]any) any {
	m := map[string]any{}
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	for k, v := range set {
		m[k] = v
	}
	return m
}

// Close closes all open files.
func (s *Store) Close() {
	s.mu.Lock()
	sessions := make([]*Session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		sessions = append(sessions, ss)
	}
	s.mu.Unlock()
	for _, ss := range sessions {
		_ = ss.Close()
	}
}

var (
	idMu     sync.Mutex
	lastNano int64
)

// NewID returns a sortable unique id with a prefix.
func NewID(prefix string) string {
	idMu.Lock()
	defer idMu.Unlock()
	now := time.Now().UnixNano()
	if now <= lastNano {
		now = lastNano + 1
	}
	lastNano = now
	return prefix + "_" + strings.ToLower(fmt.Sprintf("%x", now))
}

// ErrNotFound is returned for unknown sessions.
var ErrNotFound = errors.New("session not found")

// Plugin provides the `sessions` service. Config: {"dir": "<path>"}; empty
// dir keeps sessions in memory.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/session",
	Description: "Append-only session log (sessions service).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir string `json:"dir"`
		}](c)
		if err != nil {
			return err
		}
		st, err := NewStore(c.Host(), cfg.Dir)
		if err != nil {
			return err
		}
		c.Defer(st.Close)
		return c.Provide(ServiceKey, st)
	},
})
