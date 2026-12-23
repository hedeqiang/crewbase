// Package terminal manages interactive per-agent workspace PTY shells for the
// desktop right-hand panel. Desktop-only: remote mobile clients cannot access
// host terminal sessions.
package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	ServiceKey   = "terminal"
	maxRingBytes = 128 * 1024
	subBufLen    = 128
	defaultCols  = 80
	defaultRows  = 24
)

var ErrNotRunning = errors.New("terminal session is not running")

// Process is a local PTY or a remote terminal channel.
type Process interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	PID() int
	Wait() error
}

// Status describes a workspace terminal session.
type Status struct {
	Running bool   `json:"running"`
	PID     int    `json:"pid,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Shell   string `json:"shell,omitempty"`
	Buffer  string `json:"buffer,omitempty"`
}

// Event is delivered to live terminal subscribers (WebSocket clients).
type Event struct {
	Kind string // "chunk" | "exit"
	Data []byte
}

type termSession struct {
	mu            sync.Mutex
	proc          Process
	cwd           string
	shell         string
	running       bool
	ring          []byte
	total, cursor int64
	marker        []byte
	ready         chan struct{}
	done          chan struct{}
	exitErr       error
	subs          map[chan Event]struct{}
}

// Replay and subscription share the same lock. A byte belongs to exactly
// one of the snapshot and the live stream, even when attaching under load.
func (ts *termSession) publishLocked(ev Event) {
	for ch := range ts.subs {
		select {
		case ch <- ev:
		default:
			// A slow socket must reattach and recover from replay, never silently
			// drop part of a terminal escape sequence or lose the exit event.
			delete(ts.subs, ch)
			close(ch)
		}
	}
}

// recordLocked grows the history on demand. Once full it overwrites the
// oldest bytes in place, even when a read straddles the end of the ring.
func (ts *termSession) recordLocked(p []byte) {
	if room := maxRingBytes - len(ts.ring); room > 0 {
		n := min(room, len(p))
		ts.ring = append(ts.ring, p[:n]...)
		ts.total += int64(n)
		p = p[n:]
	}
	for len(p) > 0 {
		n := copy(ts.ring[ts.total%maxRingBytes:], p)
		ts.total += int64(n)
		p = p[n:]
	}
}

// tailLocked copies the requested suffix in display order. The snapshot
// remains valid after the reader resumes writing to the ring.
func (ts *termSession) tailLocked(n int) []byte {
	n = min(n, len(ts.ring))
	start := (ts.total - int64(n)) % maxRingBytes
	out := make([]byte, n)
	copied := copy(out, ts.ring[start:])
	copy(out[copied:], ts.ring)
	return out
}

func (ts *termSession) readLoop() {
	buf := make([]byte, 8192)
	var banner []byte
	for {
		n, err := ts.proc.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			ts.mu.Lock()
			if len(ts.marker) > 0 {
				banner = append(banner, chunk...)
				chunk = nil
				if i := bytes.Index(banner, ts.marker); i >= 0 {
					chunk = append(banner[:i], banner[i+len(ts.marker):]...)
					banner = nil
					ts.marker = nil
					close(ts.ready)
				} else if len(banner) > maxRingBytes {
					banner = append([]byte(nil), banner[len(banner)-4096:]...)
				}
			}
			if len(chunk) > 0 {
				ts.recordLocked(chunk)
				if len(ts.subs) > 0 {
					ts.publishLocked(Event{Kind: "chunk", Data: bytes.Clone(chunk)})
				}
			}
			ts.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	err := ts.proc.Wait()
	_ = ts.proc.Close()
	ts.mu.Lock()
	ts.running = false
	ts.exitErr = err
	if len(ts.marker) > 0 {
		ts.exitErr = fmt.Errorf("SSH terminal did not start: %s", bytes.TrimSpace(banner))
		close(ts.ready)
	}
	close(ts.done)
	ts.publishLocked(Event{Kind: "exit"})
	ts.mu.Unlock()
}

func (ts *termSession) waitReady(ctx context.Context) error {
	select {
	case <-ts.ready:
		ts.mu.Lock()
		defer ts.mu.Unlock()
		if len(ts.marker) > 0 {
			return ts.exitErr
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (ts *termSession) stop() {
	ts.mu.Lock()
	running := ts.running
	ts.running = false
	ts.mu.Unlock()
	if running {
		_ = ts.proc.Close()
	}
}

// Service owns all active agent PTY sessions.
type Service struct {
	mu       sync.Mutex
	closed   bool
	command  func(string, string, int, int, bool) (Process, string, string, error)
	sessions map[string]*termSession
	agents   func() *agent.Registry
	// onStart, when set, is told about every freshly spawned shell.
	onStart func(agentID string)
}

// Started is emitted with the agent id whenever a new PTY shell starts.
var Started = kernel.NewEmit[string]("terminal/started")

// NewService constructs a terminal Service.
func NewService(agents func() *agent.Registry) *Service {
	return &Service{
		sessions: map[string]*termSession{},
		agents:   agents,
	}
}

func (s *Service) resolveCwd(agentID, override string) string {
	if override != "" {
		if st, err := os.Stat(override); err == nil && st.IsDir() {
			return override
		}
	}
	if s.agents != nil {
		if reg := s.agents(); reg != nil {
			if a, ok := reg.Get(agentID); ok {
				if ws := a.Workspace(); ws != "" {
					_ = os.MkdirAll(ws, 0o755)
					return ws
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return os.TempDir()
}

// NewCommandService confines this pool to the supplied command factory.
// The second return value is a marker printed by the remote side once its
// PTY is ready. No local shell or local directory is used by this pool.
func NewCommandService(factory func(string) (*exec.Cmd, string, error)) *Service {
	if factory == nil {
		panic("missing terminal command factory")
	}
	return NewRemoteService(func(_, cwd string, cols, rows int, _ bool) (Process, string, string, error) {
		cmd, marker, err := factory(cwd)
		if err != nil {
			return nil, "", "", err
		}
		proc, shell, err := startCommand(cmd, cols, rows)
		return proc, shell, marker, err
	})
}

// NewRemoteService keeps remote channels under the same attach, replay,
// origin checks and lifecycle rules as SSH subprocesses.
func NewRemoteService(factory func(string, string, int, int, bool) (Process, string, string, error)) *Service {
	if factory == nil {
		panic("missing remote terminal factory")
	}
	s := NewService(nil)
	s.command = factory
	return s
}

func (s *Service) attach(key, cwd string, cols, rows int, restart, existingOnly bool) (*termSession, []byte, chan Event, error) {
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	s.mu.Lock()
	started := false
	defer func() {
		s.mu.Unlock()
		if started && s.onStart != nil {
			s.onStart(key)
		}
	}()
	if s.closed {
		return nil, nil, nil, ErrNotRunning
	}
	ch := make(chan Event, subBufLen)
	old := s.sessions[key]
	if old != nil && !restart {
		old.mu.Lock()
		if old.running {
			replay := old.tailLocked(maxRingBytes)
			old.subs[ch] = struct{}{}
			_ = old.proc.Resize(cols, rows)
			old.mu.Unlock()
			return old, replay, ch, nil
		}
		old.mu.Unlock()
	}
	if existingOnly {
		return nil, nil, nil, ErrNotRunning
	}
	if old != nil {
		old.stop()
		delete(s.sessions, key)
	}
	var proc Process
	var sh, marker string
	var err error
	if s.command != nil {
		proc, sh, marker, err = s.command(key, cwd, cols, rows, restart)
	} else {
		cwd = s.resolveCwd(key, cwd)
		proc, sh, err = startProcess(cwd, cols, rows)
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("terminal start: %w", err)
	}
	ts := &termSession{proc: proc, cwd: cwd, shell: filepath.Base(sh), running: true,
		ready: make(chan struct{}), done: make(chan struct{}), marker: []byte(marker),
		subs: map[chan Event]struct{}{ch: {}}}
	if marker == "" {
		close(ts.ready)
	} else {
		// Bound even an abandoned handshake (e.g. browser closed during dial).
		go func() {
			select {
			case <-ts.ready:
			case <-time.After(20 * time.Second):
				ts.stop()
			}
		}()
	}
	started = true
	s.sessions[key] = ts
	go ts.readLoop()
	return ts, nil, ch, nil
}

func (ts *termSession) unsubscribe(ch chan Event) {
	ts.mu.Lock()
	delete(ts.subs, ch)
	ts.mu.Unlock()
}
func (ts *termSession) status() Status {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return Status{Running: ts.running, PID: ts.proc.PID(), Cwd: ts.cwd, Shell: ts.shell}
}

func (s *Service) AttachOrStart(key, cwd string, cols, rows int, restart bool) (Status, []byte, <-chan Event, func(), error) {
	ts, replay, ch, err := s.attach(key, cwd, cols, rows, restart, false)
	if err != nil {
		return Status{}, nil, nil, nil, err
	}
	return ts.status(), replay, ch, func() { ts.unsubscribe(ch) }, nil
}

// Start ensures a PTY is running for agentID (REST helper).
func (s *Service) Start(agentID, cwdOverride string, cols, rows int, restart bool) (Status, error) {
	st, replay, _, unsub, err := s.AttachOrStart(agentID, cwdOverride, cols, rows, restart)
	if err != nil {
		return Status{}, err
	}
	unsub()
	st.Buffer = string(replay)
	return st, nil
}

// Write sends raw bytes to agentID's running PTY.
func (s *Service) Write(agentID string, data []byte) error {
	s.mu.Lock()
	ts := s.sessions[agentID]
	s.mu.Unlock()
	if ts == nil {
		return ErrNotRunning
	}
	ts.mu.Lock()
	running := ts.running
	proc := ts.proc
	ts.mu.Unlock()
	if !running || proc == nil {
		return ErrNotRunning
	}
	_, err := proc.Write(data)
	return err
}

// Resize updates the PTY dimensions for agentID.
func (s *Service) Resize(agentID string, cols, rows int) error {
	s.mu.Lock()
	ts := s.sessions[agentID]
	s.mu.Unlock()
	if ts == nil {
		return nil
	}
	ts.mu.Lock()
	running := ts.running
	proc := ts.proc
	ts.mu.Unlock()
	if !running || proc == nil {
		return nil
	}
	return proc.Resize(cols, rows)
}

// Stop terminates agentID's PTY session.
func (s *Service) Stop(agentID string) {
	s.mu.Lock()
	ts := s.sessions[agentID]
	delete(s.sessions, agentID)
	s.mu.Unlock()
	if ts != nil {
		ts.stop()
	}
}

// CloseAll revokes this pool, including references held by a racing attach.
func (s *Service) CloseAll() {
	s.mu.Lock()
	s.closed = true
	all := s.sessions
	s.sessions = nil
	s.mu.Unlock()
	for _, ts := range all {
		ts.stop()
	}
}

func (s *Service) Running(key string) bool {
	s.mu.Lock()
	ts := s.sessions[key]
	s.mu.Unlock()
	return ts != nil && ts.status().Running
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Plugin registers @crewbase/terminal.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/terminal",
	Optional:    []string{agent.ServiceKey},
	Description: "Interactive workspace PTY terminal sessions for the desktop UI.",
	Apply: func(c *kernel.Context) error {
		agents := func() *agent.Registry {
			reg, _ := kernel.Lookup[*agent.Registry](c, agent.ServiceKey)
			return reg
		}
		svc := NewService(agents)
		svc.onStart = func(agentID string) { Started.Emit(c, agentID) }
		c.Defer(svc.CloseAll)
		return c.Provide(ServiceKey, svc)
	},
})

// Live reports running slots only, never scrollback or user input.
func (s *Service) Live() map[string]Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Status)
	for k, ts := range s.sessions {
		if st := ts.status(); st.Running {
			out[k] = st
		}
	}
	return out
}
