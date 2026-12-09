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
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	ServiceKey    = "terminal"
	maxRingBytes  = 64 * 1024
	subBufLen     = 64
	defaultCols   = 96
	defaultRows   = 28
)

var (
	ErrNotRunning = errors.New("terminal session is not running")
)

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

// Event is pushed over the SSE stream to connected terminal viewers.
type Event struct {
	Kind string `json:"kind"` // chunk | exit
	Data string `json:"data,omitempty"`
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
			// Slow subscriber: drop chunk rather than stalling PTY reads.
		}
	}
	ts.mu.Unlock()
}

func (ts *termSession) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := ts.proc.Read(buf)
		if n > 0 {
			chunk := string(buf[:n])
			// Answer Primary Device Attributes (DA1: ESC[c / ESC[0c) queries so
			// interactive shells like fish never stall 10s waiting for terminal ID.
			if strings.Contains(chunk, "\x1b[c") || strings.Contains(chunk, "\x1b[0c") {
				_, _ = ts.proc.Write([]byte("\x1b[?1;2c"))
			}
			ts.mu.Lock()
			ts.appendRingLocked(buf[:n])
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
}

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

// Start ensures a PTY is running for agentID (or restarts it if restart=true).
func (s *Service) Start(agentID, cwdOverride string, cols, rows int, restart bool) (Status, error) {
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	s.mu.Lock()
	existing := s.sessions[agentID]
	if existing != nil && !restart {
		existing.mu.Lock()
		running := existing.running
		if running {
			st := Status{
				Running: true,
				PID:     existing.proc.PID(),
				Cwd:     existing.cwd,
				Shell:   filepath.Base(existing.shell),
				Buffer:  string(existing.ring),
			}
			existing.mu.Unlock()
			s.mu.Unlock()
			return st, nil
		}
		existing.mu.Unlock()
	}
	if existing != nil {
		if existing.proc != nil {
			_ = existing.proc.Close()
		}
		delete(s.sessions, agentID)
	}
	s.mu.Unlock()

	cwd := s.resolveCwd(agentID, cwdOverride)
	proc, sh, err := startProcess(cwd, cols, rows)
	if err != nil {
		return Status{}, fmt.Errorf("terminal start: %w", err)
	}
	ts := &termSession{
		proc:    proc,
		cwd:     cwd,
		shell:   sh,
		running: true,
		subs:    map[chan Event]struct{}{},
	}

	s.mu.Lock()
	// Preserve subscribers from both the prior session and any placeholder
	// created concurrently while startProcess was spawning.
	for _, old := range []*termSession{existing, s.sessions[agentID]} {
		if old == nil {
			continue
		}
		old.mu.Lock()
		for ch := range old.subs {
			ts.subs[ch] = struct{}{}
		}
		old.mu.Unlock()
	}
	s.sessions[agentID] = ts
	s.mu.Unlock()

	go ts.readLoop()

	return Status{
		Running: true,
		PID:     proc.PID(),
		Cwd:     cwd,
		Shell:   filepath.Base(sh),
	}, nil
}

// Write sends input bytes to agentID's running PTY.
func (s *Service) Write(agentID, data string) error {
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
	_, err := proc.Write([]byte(data))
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

// Subscribe attaches a live output listener to agentID's PTY and returns the
// current replay buffer, event channel, and unsubscribe function.
func (s *Service) Subscribe(agentID string) (string, <-chan Event, func()) {
	ch := make(chan Event, subBufLen)
	s.mu.Lock()
	ts := s.sessions[agentID]
	if ts == nil {
		// Create a placeholder session container so subscriber receives events as soon as Start runs.
		ts = &termSession{subs: map[chan Event]struct{}{}}
		s.sessions[agentID] = ts
	}
	ts.mu.Lock()
	replay := string(ts.ring)
	ts.subs[ch] = struct{}{}
	ts.mu.Unlock()
	s.mu.Unlock()

	unsub := func() {
		s.mu.Lock()
		cur := s.sessions[agentID]
		s.mu.Unlock()
		if cur != nil {
			cur.mu.Lock()
			delete(cur.subs, ch)
			cur.mu.Unlock()
		}
		ts.mu.Lock()
		delete(ts.subs, ch)
		ts.mu.Unlock()
	}
	return replay, ch, unsub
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
		c.Defer(svc.CloseAll)
		return c.Provide(ServiceKey, svc)
	},
})
