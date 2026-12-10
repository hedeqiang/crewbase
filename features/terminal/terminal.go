// Package terminal manages interactive per-agent workspace PTY shells for the
// desktop right-hand panel. Desktop-only: remote mobile clients cannot access
// host terminal sessions.
package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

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

type ptyProc interface {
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
	mu      sync.Mutex
	proc    ptyProc
	cwd     string
	shell   string
	running bool
	ring    []byte
	subs    map[chan Event]struct{}
}

func (ts *termSession) appendRingLocked(p []byte) {
	ts.ring = append(ts.ring, p...)
	if len(ts.ring) > maxRingBytes {
		ts.ring = append([]byte(nil), ts.ring[len(ts.ring)-maxRingBytes:]...)
	}
}

func (ts *termSession) broadcast(ev Event) {
	ts.mu.Lock()
	for ch := range ts.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	ts.mu.Unlock()
}

func (ts *termSession) readLoop() {
	buf := make([]byte, 8192)
	for {
		n, err := ts.proc.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			ts.mu.Lock()
			ts.appendRingLocked(chunk)
			ts.mu.Unlock()
			ts.broadcast(Event{Kind: "chunk", Data: chunk})
		}
		if err != nil {
			break
		}
	}
	_ = ts.proc.Wait()
	ts.mu.Lock()
	ts.running = false
	ts.mu.Unlock()
	ts.broadcast(Event{Kind: "exit"})
}

// Service owns all active agent PTY sessions.
type Service struct {
	mu       sync.Mutex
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

// AttachOrStart atomically ensures a PTY is running for agentID (or restarts it
// when restart=true), attaches a live subscriber BEFORE starting the read loop
// so zero initial prompt bytes are ever missed, and returns the current replay
// bytes alongside status.
func (s *Service) AttachOrStart(agentID, cwdOverride string, cols, rows int, restart bool) (Status, []byte, <-chan Event, func(), error) {
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	ch := make(chan Event, subBufLen)

	s.mu.Lock()
	existing := s.sessions[agentID]
	if existing != nil && !restart {
		existing.mu.Lock()
		if existing.running && existing.proc != nil {
			replay := append([]byte(nil), existing.ring...)
			existing.subs[ch] = struct{}{}
			st := Status{
				Running: true,
				PID:     existing.proc.PID(),
				Cwd:     existing.cwd,
				Shell:   filepath.Base(existing.shell),
			}
			_ = existing.proc.Resize(cols, rows)
			existing.mu.Unlock()
			s.mu.Unlock()
			return st, replay, ch, s.makeUnsub(agentID, existing, ch), nil
		}
		existing.mu.Unlock()
	}

	// Tear down old process if restarting or dead.
	var carrySubs []chan Event
	if existing != nil {
		existing.mu.Lock()
		if existing.proc != nil {
			_ = existing.proc.Close()
		}
		existing.running = false
		for sub := range existing.subs {
			carrySubs = append(carrySubs, sub)
		}
		existing.mu.Unlock()
		delete(s.sessions, agentID)
	}
	s.mu.Unlock()

	cwd := s.resolveCwd(agentID, cwdOverride)
	proc, sh, err := startProcess(cwd, cols, rows)
	if err != nil {
		return Status{}, nil, nil, nil, fmt.Errorf("terminal start: %w", err)
	}

	ts := &termSession{
		proc:    proc,
		cwd:     cwd,
		shell:   sh,
		running: true,
		subs:    map[chan Event]struct{}{ch: {}},
	}
	for _, sub := range carrySubs {
		ts.subs[sub] = struct{}{}
	}

	s.mu.Lock()
	// Also carry over any concurrent subscriber added while spawning.
	if cur := s.sessions[agentID]; cur != nil {
		cur.mu.Lock()
		for sub := range cur.subs {
			ts.subs[sub] = struct{}{}
		}
		cur.mu.Unlock()
	}
	s.sessions[agentID] = ts
	s.mu.Unlock()

	go ts.readLoop()
	if s.onStart != nil {
		s.onStart(agentID)
	}

	st := Status{
		Running: true,
		PID:     proc.PID(),
		Cwd:     cwd,
		Shell:   filepath.Base(sh),
	}
	return st, nil, ch, s.makeUnsub(agentID, ts, ch), nil
}

func (s *Service) makeUnsub(agentID string, orig *termSession, ch chan Event) func() {
	return func() {
		s.mu.Lock()
		cur := s.sessions[agentID]
		s.mu.Unlock()
		if cur != nil {
			cur.mu.Lock()
			delete(cur.subs, ch)
			cur.mu.Unlock()
		}
		if orig != nil && orig != cur {
			orig.mu.Lock()
			delete(orig.subs, ch)
			orig.mu.Unlock()
		}
	}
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
		ts.mu.Lock()
		ts.running = false
		proc := ts.proc
		ts.mu.Unlock()
		if proc != nil {
			_ = proc.Close()
		}
	}
}

// CloseAll terminates every active PTY (called on host shutdown).
func (s *Service) CloseAll() {
	s.mu.Lock()
	all := make([]*termSession, 0, len(s.sessions))
	for id, ts := range s.sessions {
		all = append(all, ts)
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	for _, ts := range all {
		if ts.proc != nil {
			_ = ts.proc.Close()
		}
	}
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
