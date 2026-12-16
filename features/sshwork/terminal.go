package sshwork

import (
	"context"
	"crypto/rand"
	"errors"
	"os/exec"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/terminal"
)

// Separate slots for human input and the agent. Neither input nor replay
// from a private human terminal is exposed to the model.
func ValidTerminal(name string) bool {
	switch name {
	case "1", "2", "3", "4", "agent":
		return true
	}
	return false
}

func (w *workspace) shell(cwd string) (*exec.Cmd, string, error) {
	remote, marker, err := w.shellCommand("", cwd, false)
	if err != nil {
		return nil, "", err
	}
	args, err := w.args()
	if err != nil {
		return nil, "", err
	}
	args = append(args, "-tt", "-e", "none", "--", w.Address, remote)
	return exec.Command("ssh", args...), marker, nil
}

func (w *workspace) shellCommand(slot, cwd string, restart bool) (string, string, error) {
	dir, err := w.resolve(cwd)
	if err != nil {
		return "", "", err
	}
	// Disable ssh's local escape interpreter. Require an actual server PTY,
	// and wait for the remote cd to succeed before accepting any keystrokes.
	marker := rand.Text()
	if w.Persistent {
		return w.muxBootstrap(slot, dir, marker, restart), marker, nil
	}
	remote := "test -t 0 && cd " + quote(dir) + " && printf %s " + quote(marker) + ` && exec "${SHELL:-/bin/sh}" -i`
	return remote, marker, nil
}

func (w *workspace) close() {
	if w.cancel != nil {
		w.cancel()
	}
	if w.client != nil {
		_ = w.client.Close()
	}
	if w.terminals != nil {
		w.terminals.CloseAll()
	}
}

func (s *Service) CloseMatching(agent, session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if agent == "" && session == "" {
		s.closed = true
	}
	for sid, w := range s.work {
		if (agent == "" || w.agent == agent) && (session == "" || sid == session) {
			if !s.closed {
				_ = s.Logins.recordBinding(w.agent, sid, Target{})
			}
			delete(s.work, sid)
			w.close()
		}
	}
}

func (s *Service) Terminals(agent, session, id, dir string) (*terminal.Service, string, error) {
	w := s.lookup(agent, session, id)
	if w == nil || w.terminals == nil {
		return nil, "", errors.New("SSH workspace disconnected")
	}
	cwd, err := w.resolve(dir)
	if err != nil {
		return nil, "", err
	}
	return w.terminals, cwd, nil
}

func (s *Service) interact(ctx context.Context, call tools.Call, action string, ms int) (tools.Result, error) {
	w := s.lookup(call.Agent, call.Session.ID(), call.Remote)
	if w == nil {
		return tools.Errorf("SSH workspace disconnected"), nil
	}
	w.agentMu.Lock()
	defer w.agentMu.Unlock()
	dir, err := w.resolve(call.String("cwd"))
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	command := call.String("command")
	if len(command) > 32768 {
		return tools.Errorf("terminal input too long"), nil
	}
	switch action {
	case "line":
		if call.String("cwd") != "" && w.terminals.Running("agent") {
			return tools.Errorf("PTY already running; send cd in that shell instead of cwd"), nil
		}
		command += "\r"
	case "input":
	case "read":
		command = ""
	case "interrupt":
		command = "\x03"
	case "close":
		if err := w.stopTerminal(ctx, "agent"); err != nil {
			return tools.Errorf("%v", err), nil
		}
		return tools.Text("SSH agent terminal closed"), nil
	default:
		return tools.Errorf("invalid terminal action"), nil
	}
	if ms <= 0 {
		ms = 800
	}
	output, err := w.terminals.Interact(ctx, "agent", dir, action == "line", []byte(command), time.Duration(min(ms, 10000))*time.Millisecond)
	if w.Persistent && w.Login != "" && (w.disconnected() || s.lookup(call.Agent, call.Session.ID(), call.Remote) != w) {
		return tools.Text("[SSH transport interrupted. The tmux job may still be running. Use terminal=read to inspect the same terminal after reconnect. Do not resend commands or input.]"), nil
	}
	if err != nil {
		return tools.Errorf("SSH terminal: %v", err), nil
	}
	return tools.Text(output), nil
}
