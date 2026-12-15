package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

// maxLine bounds one log line (an event) when reading.
const maxLine = 64 << 20

// sidecar is meta.json: the session's meta plus where its log stood when
// it was written, so the last seq and time are known without reading the
// log (older sidecars have no Log: it is filled in on first use).
type sidecar struct {
	Meta
	Log *logStat `json:"log,omitempty"`
}

// logStat is a position in a log: Seq events (the last at Time) end at
// byte Size.
type logStat struct {
	Seq  int64     `json:"seq"`
	Time time.Time `json:"time"`
	Size int64     `json:"size"`
}

func readSidecar(dir string) (sidecar, bool) {
	b, err := os.ReadFile(filepath.Join(dir, metaFileName))
	if err != nil {
		return sidecar{}, false
	}
	var sc sidecar
	if err := json.Unmarshal(b, &sc); err != nil || sc.ID == "" {
		return sidecar{}, false
	}
	return sc, true
}

func readMetaSidecar(dir string) (Meta, bool) {
	sc, ok := readSidecar(dir)
	return sc.Meta, ok
}

func writeSidecarFile(dir string, sc sidecar) error {
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(dir, metaFileName), b, 0o600)
}

// writeSidecar records ss's current meta and log position in meta.json.
func (ss *Session) writeSidecar() {
	d := ss.Dir()
	if d == "" {
		return
	}
	s := ss.store
	s.sideMu.Lock()
	defer s.sideMu.Unlock()
	ss.mu.Lock()
	sc := sidecar{Meta: ss.meta}
	sc.Agents = append([]string(nil), sc.Agents...)
	count := ss.count
	if fi, err := os.Stat(s.logPath(ss.id)); err == nil {
		// appends hold ss.mu: the size matches count
		sc.Log = &logStat{Seq: ss.count, Time: ss.lastTime, Size: fi.Size()}
	}
	ss.mu.Unlock()
	if writeSidecarFile(d, sc) == nil {
		ss.mu.Lock()
		ss.persisted = count
		ss.mu.Unlock()
	}
}

// statLog returns session id's meta and log position from its sidecar,
// bringing the sidecar up to date first when the log has grown since it
// was written (only the new tail is read) or it has no position yet (the
// whole log is read once). It refuses a log whose meta names another id.
func (s *Store) statLog(id string) (Meta, logStat, error) {
	dir := filepath.Join(s.dir, id)
	path := filepath.Join(dir, logName())
	s.sideMu.Lock()
	defer s.sideMu.Unlock()
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Meta{}, logStat{}, fmt.Errorf("session %s not found", id)
		}
		return Meta{}, logStat{}, err
	}
	sc, ok := readSidecar(dir)
	if ok && sc.ID != id {
		// another session's files (or this one's under another spelling,
		// on a case-insensitive file system)
		return Meta{}, logStat{}, fmt.Errorf("session %q: log belongs to %q", id, sc.ID)
	}
	if ok && sc.Log != nil && sc.Log.Size == fi.Size() {
		return sc.Meta, *sc.Log, nil
	}
	var (
		m     Meta
		st    logStat
		from  int64
		found bool
		bad   error
	)
	if ok && sc.Log != nil && sc.Log.Size < fi.Size() {
		m, st, from, found = sc.Meta, *sc.Log, sc.Log.Size, true
	}
	before := st
	err = streamLog(path, from, 0, func(e Event, end int64) bool {
		if !found {
			if e.Type != TypeCreated {
				bad = fmt.Errorf("session %s: missing %s", id, TypeCreated)
				return false
			}
			if err := e.Decode(&m); err != nil {
				bad = err
				return false
			}
			found = true
		} else if e.Type == "session/meta" {
			_ = e.Decode(&m)
		}
		st.Seq++
		st.Time = e.Time
		st.Size = end
		return true
	})
	if err == nil {
		err = bad
	}
	if err == nil && !found {
		err = fmt.Errorf("session %s: missing %s", id, TypeCreated)
	}
	if err != nil {
		return Meta{}, logStat{}, err
	}
	if m.ID == "" {
		m.ID = id
	}
	if m.ID != id {
		return Meta{}, logStat{}, fmt.Errorf("session %q: log belongs to %q", id, m.ID)
	}
	if !ok || sc.Log == nil || st != before {
		_ = writeSidecarFile(dir, sidecar{Meta: m, Log: &st})
	}
	return m, st, nil
}

// repairTail makes the log at id end right after its last event, which
// statLog found ending at st.Size: bytes past it are a line torn by a crash
// and are cut, and a last line missing its '\n' gets one. Otherwise the
// next append would join the fragment, or the last event, into one line
// that no longer decodes, losing that event and then the whole log. Only
// for a log no handle appends to (Store.Get, under its load stripe).
func (s *Store) repairTail(id string, st logStat) error {
	path := s.logPath(id)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() > st.Size {
		slog.Warn("session log: dropping a line torn by a crash", "session", id, "bytes", fi.Size()-st.Size)
		if err := f.Truncate(st.Size); err != nil {
			return err
		}
	}
	if st.Size == 0 {
		return nil
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, st.Size-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		if _, err := f.WriteAt([]byte{'\n'}, st.Size); err != nil {
			return err
		}
	}
	return f.Sync()
}

// readLine reads one line (without its '\n' or a trailing '\r') and the
// number of bytes it took. err is io.EOF for a last line with no '\n'
// (possibly empty).
func readLine(r *bufio.Reader, scratch *[]byte) ([]byte, int, error) {
	*scratch = (*scratch)[:0]
	size := 0
	for {
		chunk, err := r.ReadSlice('\n')
		size += len(chunk)
		if err == bufio.ErrBufferFull {
			if size > maxLine {
				return nil, size, errors.New("log line too long")
			}
			*scratch = append(*scratch, chunk...)
			continue
		}
		if len(*scratch) > 0 {
			*scratch = append(*scratch, chunk...)
			chunk = *scratch
		}
		chunk = bytes.TrimSuffix(chunk, []byte("\n"))
		chunk = bytes.TrimSuffix(chunk, []byte("\r"))
		return chunk, size, err
	}
}

// streamLog reads the log at path from byte offset off and calls fn with
// each event and the offset just past its line, until fn returns false.
// The first skip events are passed over without being decoded. A line
// that does not decode is dropped when nothing follows it (a write torn
// by a crash) and is an error otherwise.
func streamLog(path string, off, skip int64, fn func(e Event, end int64) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return err
		}
	}
	r := bufio.NewReaderSize(f, 64<<10)
	var (
		scratch []byte
		pending error // a line that did not decode, fatal unless it was the last
		pos     = off
		n       int64
	)
	for {
		line, size, rerr := readLine(r, &scratch)
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		end := pos + int64(size)
		pos = end
		if len(line) > 0 {
			if pending != nil {
				return pending
			}
			n++
			if n > skip {
				var e Event
				if err := json.Unmarshal(line, &e); err != nil {
					pending = fmt.Errorf("%s: corrupt line %d: %w", path, n, err)
				} else {
					if e.V > Version {
						return fmt.Errorf("%s: log version %d is newer than supported %d", path, e.V, Version)
					}
					if !fn(e, end) {
						return nil
					}
				}
			}
		}
		if rerr == io.EOF {
			return nil
		}
	}
}

func readLog(path string) ([]Event, error) {
	var out []Event
	err := streamLog(path, 0, 0, func(e Event, _ int64) bool {
		out = append(out, e)
		return true
	})
	return out, err
}

// foldCache is one Fold projection: its state after the first n events.
type foldCache struct {
	n     int
	state any
}

// Fold maintains an incremental projection of ss's log under key: the
// state (a zero S at first) is folded over each event once, and every
// call folds only the events appended since the previous one, then
// returns view(state). step and view run under the projection's lock and
// must not call back into ss; view must copy out what it returns. The
// projection is dropped (and rebuilt on demand) when ss is evicted from
// RAM. Different keys must not share a state type by accident: a key
// whose cached state has another type is rebuilt.
func Fold[S, R any](ss *Session, key string, step func(*S, Event), view func(*S) R) R {
	ss.foldMu.Lock()
	defer ss.foldMu.Unlock()
	evs := ss.view()
	c := ss.folds[key]
	st, ok := (*S)(nil), false
	if c != nil {
		st, ok = c.state.(*S)
	}
	if !ok || c.n > len(evs) {
		st = new(S)
		c = &foldCache{state: st}
		if ss.folds == nil {
			ss.folds = map[string]*foldCache{}
		}
		ss.folds[key] = c
	}
	for _, e := range evs[c.n:] {
		step(st, e)
	}
	c.n = len(evs)
	return view(st)
}
