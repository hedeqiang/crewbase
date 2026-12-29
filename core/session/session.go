// Package session implements the append-only session log, the single source
// of truth. Model history, UI, audit, fork and crash recovery are all
// projections of it. Files are `sessions/<id>/session.v1.jsonl`; written
// files are never rewritten.
package session

import (
	"container/list"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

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
	// Copied marks replayed history in a fork, not new activity. Sequence
	// numbers and times in a branch cannot identify the copied prefix.
	Copied  bool            `json:"copied,omitempty"`
	Phase   string          `json:"phase,omitempty"`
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
	Kind   string   `json:"kind"` // agent | channel | im | ...
	Agents []string `json:"agents,omitempty"`
	Folder string   `json:"folder,omitempty"`
	// Display metadata only. IM routing addresses stay with the gateway.
	IMPlatform string `json:"imPlatform,omitempty"`
	IMChatType string `json:"imChatType,omitempty"` // private | group, empty if unknown
	// Team of a channel or IM conversation ("" = the default team).
	Team string `json:"team,omitempty"`
	// Teams that supplied the original workflow context, including in forks.
	SourceTeams []string `json:"sourceTeams,omitempty"`
	Parent      string   `json:"parent,omitempty"`    // parent conversation or delegating session
	ParentSeq   int64    `json:"parentSeq,omitempty"` // source event seq the branch forked at
	// Topic is a short generated description of what the session is about.
	Topic   string    `json:"topic,omitempty"`
	Created time.Time `json:"created"`
	// Deleted: a retired session. Its log is kept for auditing, but it is
	// gone for people: lists, counts and lookups leave it out.
	Deleted bool `json:"deleted,omitempty"`
	// ReplacedBy lets clients viewing a cleared conversation follow the agent.
	ReplacedBy string `json:"replacedBy,omitempty"`
}

// IsBranch excludes a delegated execution even when it inherited history
// through Fork. Its parent is part of the delivery record, not navigation.
func (m Meta) IsBranch() bool {
	return m.Parent != "" && m.Kind != "subagent"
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

	// DefaultMaxResident is how many sessions keep their events in RAM by
	// default (Store.SetMaxResident).
	DefaultMaxResident = 64
	loadStripes        = 64
)

// Store is the `sessions` service.
//
// Residency: a *Session is a small handle (meta, event count, open file);
// its events are loaded on first use and may be dropped again
// ("hollowed") when the session falls out of the resident LRU, which holds
// at most maxResident sessions. A session is in use, and never hollowed,
// while it is pinned (Session.Pin: the agent loop pins a session for the
// length of a turn). Hollowing is always safe: every read of the events
// reloads them under the session lock, and Append needs only the count.
//
// Identity: there is at most one *Session per id at any time. The store
// keeps a weak pointer to every handle; a handle nobody references any
// more is collected, and the next Get loads a fresh one from disk (its
// count read from the log). Two handles for one log never coexist, so seq
// numbers never repeat.
type Store struct {
	dir  string // "" = in-memory
	host *kernel.Host

	mu          sync.Mutex
	live        map[string]weak.Pointer[Session] // every handle in existence
	keep        map[string]*Session              // in-memory store: never dropped
	lru         list.List                        // resident sessions (disk store), most recent first
	maxResident int

	// loadMu serialises loading a handle from disk, per id stripe, so a
	// handle is never built from a stale count.
	loadMu [loadStripes]sync.Mutex
	// sideMu serialises read-modify-write of meta.json sidecars.
	sideMu sync.Mutex

	fdMu      sync.Mutex
	openFiles []*Session
}

// NewStore creates a store rooted at dir ("" keeps everything in memory).
func NewStore(h *kernel.Host, dir string) (*Store, error) {
	s := &Store{dir: dir, host: h, live: map[string]weak.Pointer[Session]{}, keep: map[string]*Session{}, maxResident: DefaultMaxResident}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// SetMaxResident sets how many sessions keep their events in RAM (0 =
// DefaultMaxResident, < 0 = no limit). Pinned sessions do not count
// against eviction and may exceed it.
func (s *Store) SetMaxResident(n int) {
	if n == 0 {
		n = DefaultMaxResident
	}
	s.mu.Lock()
	s.maxResident = n
	victims := s.evictLocked(nil)
	s.mu.Unlock()
	for _, v := range victims {
		v.hollow()
	}
}

// Session is an append-only log.
type Session struct {
	store  *Store
	id     string // immutable after creation/load
	metaMu sync.Mutex
	// loadFailed: an unreadable log was reported once already
	loadFailed atomic.Bool

	mu         sync.Mutex
	meta       Meta
	count      int64     // events in the log (= the last seq)
	lastTime   time.Time // time of the last event
	loaded     bool      // events holds the whole log
	events     []Event   // append-only; elements are never modified
	file       *os.File
	failAppend error // test hook: force append failures
	persisted  int64 // count when the sidecar was last written

	pins     atomic.Int32
	resident atomic.Bool   // in the store's LRU (mirrors lruElem)
	lruElem  *list.Element // guarded by store.mu

	projMu sync.Mutex
	projs  map[projKey]*projCache

	foldMu sync.Mutex
	folds  map[string]*foldCache
}

// ValidID reports whether id can name a session: 1-128 ASCII letters,
// digits, '_' or '-', starting with a letter or digit (NewID's ids are
// "<prefix>_<hex>"). Anything that could reach outside the store's
// directory or alias another session's path is refused.
func ValidID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case (c == '_' || c == '-') && i > 0:
		default:
			return false
		}
	}
	return true
}

func invalidID(id string) error { return fmt.Errorf("session %q: invalid id", id) }

func (s *Store) logPath(id string) string { return filepath.Join(s.dir, id, logName()) }

// lookup returns the live handle of id, if any.
func (s *Store) lookup(id string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lookupLocked(id)
}

func (s *Store) lookupLocked(id string) *Session {
	if wp, ok := s.live[id]; ok {
		return wp.Value()
	}
	return nil
}

type liveRef struct {
	id string
	wp weak.Pointer[Session]
}

// registerLocked records ss as the handle of its id (s.mu held).
func (s *Store) registerLocked(ss *Session) {
	wp := weak.Make(ss)
	s.live[ss.id] = wp
	if s.dir == "" {
		s.keep[ss.id] = ss
		return
	}
	runtime.AddCleanup(ss, s.forget, liveRef{id: ss.id, wp: wp})
}

// forget drops the map entry of a collected handle.
func (s *Store) forget(r liveRef) {
	s.mu.Lock()
	if cur, ok := s.live[r.id]; ok && cur == r.wp && cur.Value() == nil {
		delete(s.live, r.id)
	}
	s.mu.Unlock()
}

func (s *Store) unregister(ss *Session) {
	s.mu.Lock()
	if s.lookupLocked(ss.id) == ss {
		delete(s.live, ss.id)
		delete(s.keep, ss.id)
	}
	if ss.lruElem != nil {
		s.lru.Remove(ss.lruElem)
		ss.lruElem = nil
		ss.resident.Store(false)
	}
	s.mu.Unlock()
}

// touch marks ss (whose events are loaded) as recently used and hollows
// the least recently used sessions beyond the cap.
func (s *Store) touch(ss *Session) {
	if s == nil || s.dir == "" {
		return
	}
	s.mu.Lock()
	if ss.lruElem == nil {
		ss.lruElem = s.lru.PushFront(ss)
		ss.resident.Store(true)
	} else if s.lru.Front() != ss.lruElem {
		s.lru.MoveToFront(ss.lruElem)
	}
	victims := s.evictLocked(ss)
	s.mu.Unlock()
	for _, v := range victims {
		v.hollow()
	}
}

// evictLocked takes the least recently used unpinned sessions (never
// keep) out of the LRU until it fits the cap; the caller hollows them.
func (s *Store) evictLocked(keep *Session) []*Session {
	if s.maxResident < 0 {
		return nil
	}
	var victims []*Session
	for el := s.lru.Back(); el != nil && s.lru.Len() > s.maxResident; {
		prev := el.Prev()
		v := el.Value.(*Session)
		if v != keep && v.pins.Load() == 0 {
			s.lru.Remove(el)
			v.lruElem = nil
			v.resident.Store(false)
			victims = append(victims, v)
		}
		el = prev
	}
	return victims
}

// Resident is how many sessions have their events in RAM (LRU size).
func (s *Store) Resident() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.Len()
}

// hollow drops ss's events and projections from RAM (they are reloaded
// from the log on the next read). Skipped when ss is pinned or was used
// again since it was picked.
func (ss *Session) hollow() {
	if ss.store == nil || ss.store.dir == "" {
		return
	}
	// A projection being built means the session is in use; TryLock also
	// keeps two sessions evicting each other from deadlocking.
	if !ss.projMu.TryLock() {
		return
	}
	if !ss.foldMu.TryLock() {
		ss.projMu.Unlock()
		return
	}
	ss.mu.Lock()
	skip := ss.pins.Load() > 0 || ss.resident.Load() || !ss.loaded
	if !skip {
		ss.events, ss.loaded = nil, false
		ss.projs, ss.folds = nil, nil
	}
	dirty := ss.persisted != ss.count
	ss.mu.Unlock()
	ss.foldMu.Unlock()
	ss.projMu.Unlock()
	if !skip && dirty {
		ss.writeSidecar()
	}
}

// Loaded reports whether ss's events are in RAM.
func (ss *Session) Loaded() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.loaded
}

// Pin keeps ss's events in RAM until unpin is called (a turn in
// progress); unpin may be called more than once.
func (ss *Session) Pin() (unpin func()) {
	ss.pins.Add(1)
	var once sync.Once
	return func() { once.Do(func() { ss.pins.Add(-1) }) }
}

// Create creates a new session.
func (s *Store) Create(meta Meta) (*Session, error) {
	if meta.ID == "" {
		meta.ID = NewID("s")
	}
	if !ValidID(meta.ID) {
		return nil, invalidID(meta.ID)
	}
	if meta.Created.IsZero() {
		meta.Created = time.Now().UTC()
	}
	lm := &s.loadMu[stripe(meta.ID)]
	lm.Lock()
	s.mu.Lock()
	if s.lookupLocked(meta.ID) != nil {
		s.mu.Unlock()
		lm.Unlock()
		return nil, fmt.Errorf("session %s exists", meta.ID)
	}
	ss := &Session{store: s, id: meta.ID, meta: meta, loaded: true}
	s.registerLocked(ss)
	s.mu.Unlock()
	lm.Unlock()

	rollback := func() {
		_ = ss.Close()
		s.unregister(ss)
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
	ss.writeSidecar()
	return ss, nil
}

func stripe(id string) int {
	h := uint32(2166136261)
	for i := 0; i < len(id); i++ {
		h = (h ^ uint32(id[i])) * 16777619
	}
	return int(h % loadStripes)
}

func logName() string { return fmt.Sprintf("session.v%d.jsonl", Version) }

// Get returns the session's handle, loading it from disk if needed. Its
// events are read lazily, on first use.
func (s *Store) Get(id string) (*Session, error) {
	if !ValidID(id) {
		return nil, invalidID(id)
	}
	if ss := s.lookup(id); ss != nil {
		return ss, nil
	}
	if s.dir == "" {
		return nil, fmt.Errorf("session %s not found", id)
	}
	lm := &s.loadMu[stripe(id)]
	lm.Lock()
	defer lm.Unlock()
	// No handle exists, so nothing appends to the log while it is read.
	if ss := s.lookup(id); ss != nil {
		return ss, nil
	}
	m, st, err := s.statLog(id)
	if err != nil {
		return nil, err
	}
	if err := s.repairTail(id, st); err != nil {
		return nil, err
	}
	ss := &Session{store: s, id: id, meta: m, count: st.Seq, lastTime: st.Time, persisted: st.Seq}
	s.mu.Lock()
	if prev := s.lookupLocked(id); prev != nil {
		ss = prev
	} else {
		s.registerLocked(ss)
	}
	s.mu.Unlock()
	return ss, nil
}

// Info is what the store knows of a session without loading its events.
type Info struct {
	Meta
	LastSeq  int64     `json:"lastSeq"`
	LastTime time.Time `json:"lastTime"`
}

// Info returns the meta, last seq and last event time of session id,
// without loading its events (from the live handle, or the meta.json
// sidecar brought up to date with the log's tail).
func (s *Store) Info(id string) (Info, error) {
	if !ValidID(id) {
		return Info{}, invalidID(id)
	}
	if ss := s.lookup(id); ss != nil {
		return ss.Info(), nil
	}
	if s.dir == "" {
		return Info{}, fmt.Errorf("session %s not found", id)
	}
	m, st, err := s.statLog(id)
	if err != nil {
		return Info{}, err
	}
	return Info{Meta: m, LastSeq: st.Seq, LastTime: st.Time}, nil
}

// Meta returns session id's meta without loading its events.
func (s *Store) Meta(id string) (Meta, error) {
	in, err := s.Info(id)
	return in.Meta, err
}

// LastSeq returns session id's last seq without loading its events.
func (s *Store) LastSeq(id string) (int64, error) {
	in, err := s.Info(id)
	return in.LastSeq, err
}

// Scan calls fn with every event of session id whose seq is above from,
// in order, until fn returns false. It does not make the session
// resident: an unloaded log is streamed from disk.
func (s *Store) Scan(id string, from int64, fn func(Event) bool) error {
	if !ValidID(id) {
		return invalidID(id)
	}
	if from < 0 {
		from = 0
	}
	limit := int64(-1)
	if ss := s.lookup(id); ss != nil {
		ss.mu.Lock()
		if ss.loaded {
			evs := ss.events
			ss.mu.Unlock()
			if from < int64(len(evs)) {
				for _, e := range evs[from:] {
					if !fn(e) {
						break
					}
				}
			}
			return nil
		}
		limit = ss.count
		ss.mu.Unlock()
	}
	if s.dir == "" {
		return fmt.Errorf("session %s not found", id)
	}
	if limit >= 0 && from >= limit {
		return nil
	}
	n := from
	err := streamLog(s.logPath(id), 0, from, func(e Event, _ int64) bool {
		n++
		if limit >= 0 && n > limit {
			return false
		}
		return fn(e)
	})
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("session %s not found", id)
	}
	return err
}

// ReadState reads a side file of session id (see Session.WriteState)
// without loading the session.
func (s *Store) ReadState(id, name string) ([]byte, error) {
	if !ValidID(id) {
		return nil, invalidID(id)
	}
	if !validStateName(name) {
		return nil, fmt.Errorf("session: invalid state file name %q", name)
	}
	if s.dir == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(s.dir, id, name))
}

// WriteState writes a side file of session id (see Session.WriteState)
// without loading the session.
func (s *Store) WriteState(id, name string, b []byte) error {
	if !ValidID(id) {
		return invalidID(id)
	}
	if !validStateName(name) {
		return fmt.Errorf("session: invalid state file name %q", name)
	}
	if s.dir == "" {
		return nil
	}
	if _, err := os.Stat(s.logPath(id)); err != nil {
		return fmt.Errorf("session %s not found", id)
	}
	return atomicfile.WriteFile(filepath.Join(s.dir, id, name), b, 0o600)
}

// List returns all sessions' meta, newest first, reading lightweight meta.json
// sidecars without loading unopened sessions' full event histories into RAM.
func (s *Store) List() []Meta {
	byID := map[string]Meta{}
	s.mu.Lock()
	var handles []*Session
	for id, wp := range s.live {
		if ss := wp.Value(); ss != nil {
			handles = append(handles, ss)
		} else {
			delete(s.live, id)
		}
	}
	s.mu.Unlock()
	for _, ss := range handles {
		byID[ss.id] = ss.Meta()
	}

	if s.dir != "" {
		entries, _ := os.ReadDir(s.dir)
		var todo []string
		for _, e := range entries {
			if e.IsDir() && ValidID(e.Name()) {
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
				m, ok := readMetaSidecar(filepath.Join(s.dir, id))
				if !ok || m.ID != id {
					// legacy session: one scan of its log, then a sidecar
					var err error
					if m, _, err = s.statLog(id); err != nil {
						continue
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

// ID returns the session id.
func (ss *Session) ID() string { return ss.id }

// Meta returns a copy of the session meta.
func (ss *Session) Meta() Meta {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	m := ss.meta
	m.Agents = append([]string(nil), m.Agents...)
	m.SourceTeams = append([]string(nil), m.SourceTeams...)
	return m
}

// Info returns the meta, last seq and last event time (no load).
func (ss *Session) Info() Info {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	m := ss.meta
	m.Agents = append([]string(nil), m.Agents...)
	m.SourceTeams = append([]string(nil), m.SourceTeams...)
	return Info{Meta: m, LastSeq: ss.count, LastTime: ss.lastTime}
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
	ss.writeSidecar()
	return nil
}

// Append durably records an event. When it returns an error, the event did
// not happen (callers such as approval must fail closed).
func (ss *Session) Append(typ, agent string, data any) (Event, error) {
	return ss.appendEvent(typ, agent, data, false, -1)
}

// ErrSessionChanged means a speculative write lost its snapshot.
var ErrSessionChanged = errors.New("session changed since snapshot")

// AppendIfLast compares and appends under one lock, including on disk.
func (ss *Session) AppendIfLast(seq int64, typ, agent string, data any) (Event, error) {
	if seq < 0 {
		return Event{}, ErrSessionChanged
	}
	return ss.appendEvent(typ, agent, data, false, seq)
}

func (ss *Session) appendEvent(typ, agent string, data any, copied bool, expected int64) (Event, error) {
	var raw json.RawMessage
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return Event{}, err
		}
		raw = b
	}
	phase := (Event{Type: typ, Data: raw}).TaskPhase()
	var openedFile bool
	ss.mu.Lock()
	if expected >= 0 && ss.count != expected {
		ss.mu.Unlock()
		return Event{}, ErrSessionChanged
	}
	if ss.failAppend != nil {
		err := ss.failAppend
		ss.mu.Unlock()
		return Event{}, err
	}
	e := Event{V: Version, Phase: phase, Copied: copied, Seq: ss.count + 1, Time: time.Now().UTC(), Session: ss.id, Type: typ, Agent: agent, Data: raw}
	if ss.store.dir != "" {
		if ss.file == nil {
			f, err := os.OpenFile(ss.store.logPath(ss.id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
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
	ss.count = e.Seq
	ss.lastTime = e.Time
	loaded := ss.loaded
	if loaded {
		ss.events = append(ss.events, e)
	}
	ss.mu.Unlock()
	if openedFile {
		ss.store.touchOpenFile(ss)
	}
	if loaded {
		ss.store.touch(ss)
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
		TypeInputQueued, TypeInputClaimed, TypeInputCancelled, TypeQueuePaused, TypeQueueResumed,
		TypeToolCall, TypeToolResult, TypeTurnStart, TypeAssistantMessage, TypeTurnEnd, TypeModelSwitched, "channel/handover":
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
	return name != metaFileName && name != logName()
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

// ensureLoadedLocked reads the log into ss.events if it is not in RAM
// (ss.mu held).
func (ss *Session) ensureLoadedLocked() error {
	if ss.loaded {
		return nil
	}
	if ss.store == nil || ss.store.dir == "" {
		ss.loaded = true
		return nil
	}
	evs, err := readLog(ss.store.logPath(ss.id))
	if err != nil {
		return err
	}
	if n := int64(len(evs)); n != ss.count {
		if n < ss.count {
			return fmt.Errorf("session %s: log has %d events, expected %d", ss.id, n, ss.count)
		}
		evs = evs[:ss.count]
	}
	ss.events, ss.loaded = evs, true
	return nil
}

// view returns the events (loading them if needed) as a read-only slice
// that shares storage with the session: callers must not modify it.
func (ss *Session) view() []Event {
	ss.mu.Lock()
	err := ss.ensureLoadedLocked()
	evs := ss.events
	ss.mu.Unlock()
	if err != nil {
		if ss.loadFailed.CompareAndSwap(false, true) {
			slog.Error("session log unreadable: its history is left out", "session", ss.id, "err", err)
		}
		return nil
	}
	ss.store.touch(ss)
	return evs[:len(evs):len(evs)]
}

// View returns every event without copying them. The slice is shared and
// read-only: callers must not modify its elements (appending to it is
// safe). Prefer it to Events in hot paths that only read.
func (ss *Session) View() []Event { return ss.view() }

// Events returns a snapshot (copy) of all events.
func (ss *Session) Events() []Event {
	return append([]Event(nil), ss.view()...)
}

// All iterates the events, oldest first, without copying them.
func (ss *Session) All() iter.Seq[Event] {
	return func(yield func(Event) bool) {
		for _, e := range ss.view() {
			if !yield(e) {
				return
			}
		}
	}
}

// Backward iterates the events, newest first, without copying them.
func (ss *Session) Backward() iter.Seq[Event] {
	return func(yield func(Event) bool) {
		evs := ss.view()
		for i := len(evs) - 1; i >= 0; i-- {
			if !yield(evs[i]) {
				return
			}
		}
	}
}

// LastSeq returns the sequence number of the last recorded event, or 0 if
// empty. It does not load the events.
func (ss *Session) LastSeq() int64 {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.count
}

// Since returns events with Seq > seq.
func (ss *Session) Since(seq int64) []Event {
	if seq < 0 {
		seq = 0
	}
	if seq >= ss.LastSeq() {
		return nil
	}
	evs := ss.view()
	if int(seq) >= len(evs) {
		return nil
	}
	return append([]Event(nil), evs[seq:]...)
}

// Last returns the latest event of the given type.
func (ss *Session) Last(typ string) (Event, bool) {
	for e := range ss.Backward() {
		if e.Type == typ {
			return e, true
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
	evs := src.View()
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
	meta.SourceTeams = append(meta.SourceTeams, sm.SourceTeams...)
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
		ne, err := ns.appendEvent(e.Type, e.Agent, data, true, -1)
		if err != nil {
			// a half-copied branch would read as a cut-short conversation
			_ = ns.UpdateMeta(func(m *Meta) { m.Deleted = true })
			return nil, err
		}
		olds, news = append(olds, e.Seq), append(news, ne.Seq)
	}
	return ns, nil
}

// DeleteFork marks a forked branch session as deleted and reparents any
// non-deleted child branches to its parent so the branch tree stays intact.
// A main conversation or delegated execution cannot be deleted here.
func (s *Store) DeleteFork(id string) error {
	ss, err := s.Get(id)
	if err != nil {
		return err
	}
	m := ss.Meta()
	if m.Deleted {
		return nil
	}
	if !m.IsBranch() {
		return fmt.Errorf("session %s is not a forked branch", id)
	}
	if err := ss.UpdateMeta(func(mm *Meta) { mm.Deleted = true }); err != nil {
		return err
	}
	s.ReparentBranches(id, m.Parent)
	return nil
}

// ReparentBranches keeps independent branches reachable after their parent
// is removed. A delegated execution always retains its original parent.
func (s *Store) ReparentBranches(id, parent string) {
	for _, other := range s.List() {
		if other.Deleted || !other.IsBranch() || other.Parent != id {
			continue
		}
		if child, err := s.Get(other.ID); err == nil {
			_ = child.UpdateMeta(func(cm *Meta) { cm.Parent = parent })
		}
	}
}

// renumber returns e's data with the seqs it refers to mapped by at:
// a compaction's cut, a rewind's start, a reply's quoted message, the
// channel topic a message or turn is in.
func renumber(e Event, at func(int64) int64) any {
	switch e.Type {
	case TypeTurnStart, "channel/handover":
		var t struct {
			Thread int64 `json:"thread"`
		}
		if e.Decode(&t) == nil && t.Thread > 0 {
			return keepOthers(e.Data, map[string]any{"thread": at(t.Thread)})
		}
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
		if e.Decode(&m) == nil {
			set := map[string]any{}
			if m.Reply != nil && m.Reply.Seq > 0 {
				q := *m.Reply
				q.Seq = at(q.Seq)
				set["reply"] = q
			}
			if m.Thread > 0 {
				set["thread"] = at(m.Thread)
			}
			if len(set) > 0 {
				return keepOthers(e.Data, set)
			}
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

// Close closes all open files and records each live session's log
// position in its sidecar.
func (s *Store) Close() {
	s.mu.Lock()
	sessions := make([]*Session, 0, len(s.live))
	for _, wp := range s.live {
		if ss := wp.Value(); ss != nil {
			sessions = append(sessions, ss)
		}
	}
	s.mu.Unlock()
	for _, ss := range sessions {
		_ = ss.Close()
		ss.mu.Lock()
		dirty := ss.persisted != ss.count
		ss.mu.Unlock()
		if dirty {
			ss.writeSidecar()
		}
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

// Plugin provides the `sessions` service. Config: {"dir": "<path>",
// "maxResident": n}; empty dir keeps sessions in memory; maxResident caps
// the sessions whose events stay in RAM (0 = DefaultMaxResident, < 0 = no
// limit).
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/session",
	Description: "Append-only session log (sessions service).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir         string `json:"dir"`
			MaxResident int    `json:"maxResident"`
		}](c)
		if err != nil {
			return err
		}
		st, err := NewStore(c.Host(), cfg.Dir)
		if err != nil {
			return err
		}
		st.SetMaxResident(cfg.MaxResident)
		c.Defer(st.Close)
		return c.Provide(ServiceKey, st)
	},
})
