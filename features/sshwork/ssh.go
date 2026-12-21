// Package sshwork operates on remote POSIX projects via local OpenSSH
// profiles or a dedicated, authenticated SSH connection per conversation.
package sshwork

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"github.com/hedeqiang/crewbase/features/terminal"
)

type Target struct {
	Persistent  bool   `json:"persistent,omitempty"`
	Login       string `json:"login,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	State       string `json:"state,omitempty"`
	ID          string `json:"id"`
	Auth        string `json:"auth,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	Dir         string `json:"dir"`
	// Only requested when migrating older, home-relative saved workspaces.
	ResolveHome bool   `json:"resolveHome,omitempty"`
	Home        string `json:"home,omitempty"`
}

type workspace struct {
	drafts           map[string]*Draft // protected by Service.mu
	scope, restoring string
	boot             string // opaque per-scope Linux boot marker, immutable after prepare
	Target
	client            *transport
	cancel            context.CancelFunc
	reconnectDone     <-chan struct{}
	failed, forgotten bool // protected by Service.mu
	agent             string
	mu                sync.Mutex
	reads             map[string]string
	terminals         *terminal.Service
	agentMu           sync.Mutex
}

// IDs are scoped to one agent and conversation. Switching targets revokes
// the old ID; an already queued turn can never be redirected to another host.
type Service struct {
	Logins *Logins
	mu     sync.Mutex
	work   map[string]*workspace
	closed bool
}

func (s *Service) lookup(agent, session, id string) *workspace {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.work[session]
	if w == nil || w.agent != agent || w.ID != id || w.disconnected() {
		return nil
	}
	return w
}

func (s *Service) Current(agent, session string) Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.work[session]; w != nil && w.agent == agent {
		t := w.Target
		if w.forgotten {
			t.Login = ""
		}
		if w.disconnected() {
			if t.Login == "" {
				return Target{}
			}
			t.State = "reconnecting"
			if w.failed {
				t.State = "failed"
			}
		}
		return t
	}
	return Target{}
}

func (s *Service) Active(session string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.work[session] != nil
}

func (s *Service) Target(agent, session, id string) (string, string, bool) {
	// A reconnecting binding is still remote. A new tool call can wait for
	// that exact connection, while a stale ID can never be retargeted.
	t := s.Current(agent, session)
	if t.ID == "" || t.ID != id || t.State == "failed" {
		return "", "", false
	}
	address := t.Address
	if t.Port != 0 {
		address += ":" + strconv.Itoa(t.Port)
	}
	return address, t.Dir, true
}

var destination = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func (t Target) validate() error {
	if !destination.MatchString(t.Address) || len(t.Address) > 255 || t.Port < 0 || t.Port > 65535 {
		return errors.New("invalid SSH address or port")
	}
	return nil
}

func (t Target) args() ([]string, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	if t.Auth != "" && t.Auth != "local" {
		return nil, errors.New("direct SSH connection required")
	}
	args := []string{
		"-S", "none", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "PermitLocalCommand=no",
		"-o", "ClearAllForwardings=yes", "-o", "ForkAfterAuthentication=no",
		"-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
	}
	if t.Port != 0 {
		args = append(args, "-p", strconv.Itoa(t.Port))
	}
	return args, nil
}

type output struct {
	strings.Builder
	truncated bool
}

func (o *output) Write(p []byte) (int, error) {
	n := len(p)
	if left := 65536 - o.Len(); n > left {
		o.truncated = true
		p = p[:left]
	}
	o.Builder.Write(p)
	return n, nil
}

func (w *workspace) files(ctx context.Context, fn func(*sftp.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if w.client != nil {
		return w.nativeFiles(ctx, fn)
	}
	args, err := w.args()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, "-T", "-s", "--", w.Address, "sftp")...)
	var stderr output
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	c, err := sftp.NewClientPipe(out, in)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return fmt.Errorf("SSH/SFTP: %w %s", err, strings.TrimSpace(stderr.String()))
	}
	defer func() { cancel(); _ = c.Close(); _ = cmd.Wait() }()
	return fn(c)
}

func (s *Service) Connect(ctx context.Context, agent, session string, t Target, credentials Credentials) (Target, error) {
	if err := t.validate(); err != nil {
		return Target{}, err
	}
	t.ID, t.Revision, t.State = rand.Text(), 0, ""
	w := &workspace{agent: agent}
	if t.Auth != "" && t.Auth != "local" {
		if t.Login != "" {
			expected := credentials.ExpectedDir
			credentials.ExpectedDir = ""
			if credentials != (Credentials{}) {
				return Target{}, errors.New("ambiguous SSH login")
			}
			saved, err := s.Logins.load(t)
			if err != nil {
				return Target{}, err
			}
			credentials = saved
			credentials.ExpectedDir = expected
		}
		client, err := dial(ctx, t, credentials)
		if err != nil {
			return Target{}, err
		}
		w.client = client
		t.Fingerprint = client.fingerprint
	} else {
		t.Fingerprint, t.Login = "", ""
	}
	w.Target = t
	if err := w.prepare(ctx, session, credentials.ExpectedDir); err != nil {
		w.close()
		return Target{}, err
	}
	if w.client != nil && credentials.Remember {
		login, err := s.Logins.save(w.Target, credentials)
		if err != nil {
			w.close()
			return Target{}, err
		}
		w.Login = login
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		w.close()
		if credentials.Remember && w.Login != "" {
			_ = s.Logins.remove(w.Target)
		}
		return Target{}, errors.New("SSH service closed")
	}
	if err := s.Logins.recordBinding(agent, session, w.Target); err != nil {
		w.close()
		if credentials.Remember && w.Login != "" {
			_ = s.Logins.remove(w.Target)
		}
		return Target{}, err
	}
	if s.work == nil {
		s.work = make(map[string]*workspace)
	}
	if prev := s.work[session]; prev != nil {
		prev.close()
	}
	s.work[session] = w
	s.watch(session, w)
	return w.Target, nil
}

// ChangeRoot only transfers the already authenticated transport from the
// exact binding. A caller cannot provide a new host or change the login.
func (s *Service) ChangeRoot(ctx context.Context, agent, session, id, dir string) (Target, error) {
	prev := s.lookup(agent, session, id)
	if prev == nil {
		return Target{}, errors.New("SSH workspace disconnected")
	}
	resolved, err := prev.resolve(dir)
	if err != nil {
		return Target{}, err
	}
	w := &workspace{agent: agent, Target: prev.Target, client: prev.client}
	w.Dir = resolved
	w.ID = rand.Text()
	if err := w.prepare(ctx, session, ""); err != nil {
		return Target{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.work[session] != prev {
		w.terminals.CloseAll()
		return Target{}, errors.New("SSH workspace changed")
	}
	if prev.forgotten {
		w.Login = ""
	}
	if err := s.Logins.recordBinding(agent, session, w.Target); err != nil {
		w.terminals.CloseAll()
		return Target{}, err
	}
	if prev.cancel != nil {
		prev.cancel()
	}
	prev.terminals.CloseAll()
	s.work[session] = w
	s.watch(session, w)
	return w.Target, nil
}

func (w *workspace) prepare(ctx context.Context, session, expectedDir string) error {
	t := w.Target
	t.Home = ""
	if t.Dir == "" || t.Dir == "~" {
		t.Dir = "."
	}
	if strings.HasPrefix(t.Dir, "~/") {
		t.Dir = "./" + t.Dir[2:]
	}
	if strings.ContainsAny(t.Dir, "\x00\r\n") {
		return errors.New("invalid remote directory")
	}
	err := w.files(ctx, func(c *sftp.Client) error {
		dir, err := c.RealPath(t.Dir)
		if err != nil {
			return err
		}
		if !path.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n") {
			return errors.New("invalid remote path")
		}
		fi, err := c.Stat(dir)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return errors.New("expected a remote directory")
		}
		// Match old aliases against the SFTP server's actual starting
		// directory. A failed lookup must not block an otherwise valid login.
		if t.ResolveHome {
			t.ResolveHome = false
			home := dir
			if t.Dir != "." {
				home, _ = c.RealPath(".")
			}
			if path.IsAbs(home) && !strings.ContainsAny(home, "\x00\r\n") {
				t.Home = path.Clean(home)
			}
		}
		t.Dir = path.Clean(dir)
		return nil
	})
	if err != nil {
		return err
	}
	if expectedDir != "" && t.Dir != expectedDir {
		return errors.New("SSH workspace directory changed")
	}
	w.Target = t
	w.reads = make(map[string]string)
	if w.client != nil {
		w.terminals = terminal.NewRemoteService(w.nativeShell)
	} else {
		w.terminals = terminal.NewCommandService(w.shell)
	}
	return w.resumeTerminals(ctx, session)
}

func (s *Service) Disconnect(agent, session, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.work[session]; w != nil && w.agent == agent && w.ID == id {
		_ = s.Logins.recordBinding(agent, session, Target{})
		w.close()
		delete(s.work, session)
	}
}

func quote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }

func (w *workspace) run(ctx context.Context, r Request) (Response, error) {
	var resp Response
	dir, err := w.resolve(r.Path)
	if err != nil {
		return resp, err
	}
	if strings.TrimSpace(r.Command) == "" || strings.ContainsRune(r.Command, 0) {
		return resp, errors.New("invalid command")
	}
	seconds := r.Timeout
	if seconds <= 0 || seconds > 120 {
		seconds = 120
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	command := "cd " + quote(dir) + " && exec sh -c " + quote(r.Command)
	if w.client != nil {
		return w.nativeRun(ctx, command)
	}
	args, err := w.args()
	if err != nil {
		return resp, err
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, "-T", "--", w.Address, command)...)
	var out output
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if ctx.Err() != nil {
		return resp, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return resp, err
		}
		if exit.ExitCode() == 255 {
			return resp, fmt.Errorf("SSH: %s", out.String())
		}
		resp.Code = exit.ExitCode()
	}
	resp.Content = out.String()
	if out.truncated {
		resp.Content += "\n[output truncated]"
	}
	return resp, nil
}
