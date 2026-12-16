// Package sshwork operates on a remote project using the owner's OpenSSH
// configuration. Only ssh is launched locally. Paths are always POSIX paths.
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
	ID      string `json:"id"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Dir     string `json:"dir"`
}

type workspace struct {
	Target
	agent     string
	mu        sync.Mutex
	reads     map[string]string
	terminals *terminal.Service
	agentMu   sync.Mutex
}

// IDs are scoped to one agent and conversation. Switching targets revokes
// the old ID; an already queued turn can never be redirected to another host.
type Service struct {
	mu   sync.Mutex
	work map[string]*workspace
}

func (s *Service) lookup(agent, session, id string) *workspace {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.work[session]
	if w == nil || w.agent != agent || w.ID != id {
		return nil
	}
	return w
}

func (s *Service) Current(agent, session string) Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.work[session]; w != nil && w.agent == agent {
		return w.Target
	}
	return Target{}
}

func (s *Service) Active(session string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.work[session] != nil
}

func (s *Service) Target(agent, session, id string) (string, string, bool) {
	w := s.lookup(agent, session, id)
	if w == nil {
		return "", "", false
	}
	address := w.Address
	if w.Port != 0 {
		address += ":" + strconv.Itoa(w.Port)
	}
	return address, w.Dir, true
}

var destination = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func (t Target) args() ([]string, error) {
	if !destination.MatchString(t.Address) || len(t.Address) > 255 || t.Port < 0 || t.Port > 65535 {
		return nil, errors.New("invalid SSH address or port")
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

func (t Target) files(ctx context.Context, fn func(*sftp.Client) error) error {
	args, err := t.args()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(args, "-T", "-s", "--", t.Address, "sftp")...)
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

func (s *Service) Connect(ctx context.Context, agent, session string, t Target) (Target, error) {
	t.ID = rand.Text()
	if t.Dir == "" || t.Dir == "~" {
		t.Dir = "."
	}
	if strings.HasPrefix(t.Dir, "~/") {
		t.Dir = "./" + t.Dir[2:]
	}
	if strings.ContainsAny(t.Dir, "\x00\r\n") {
		return Target{}, errors.New("invalid remote directory")
	}
	err := t.files(ctx, func(c *sftp.Client) error {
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
		t.Dir = path.Clean(dir)
		return nil
	})
	if err != nil {
		return Target{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.work == nil {
		s.work = make(map[string]*workspace)
	}
	if prev := s.work[session]; prev != nil {
		prev.close()
	}
	w := &workspace{Target: t, agent: agent, reads: make(map[string]string)}
	w.terminals = terminal.NewCommandService(w.shell)
	s.work[session] = w
	return t, nil
}

func (s *Service) Disconnect(agent, session, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.work[session]; w != nil && w.agent == agent && w.ID == id {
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
	args, err := w.args()
	if err != nil {
		return resp, err
	}
	seconds := r.Timeout
	if seconds <= 0 || seconds > 120 {
		seconds = 120
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(args, "-T", "--", w.Address, "cd "+quote(dir)+" && exec sh -c "+quote(r.Command))...)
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
