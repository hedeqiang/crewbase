package sshwork

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// BootMarker is optional. Hosts without Linux procfs retain tmux-only recovery.
func (s *Service) BootMarker(agent, session, id string) string {
	if w := s.lookup(agent, session, id); w != nil {
		return w.boot
	}
	return ""
}

var linuxBoot = regexp.MustCompile(`^boot:([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// Each slot has its own tmux server. Switching tmux sessions in the agent
// terminal must never expose a human's interactive terminal (or vice versa).
// Only fixed names and a hex digest enter the command, never credentials.
func (w *workspace) mux(slot string) string {
	return "tmux -L crewbase-" + w.scope + "-" + slot + " -f /dev/null"
}

func (w *workspace) resumeTerminals(ctx context.Context, session string) error {
	if !w.Persistent {
		return nil
	}
	if w.client == nil {
		return errors.New("persistent terminals require direct SSH")
	}
	b, _ := json.Marshal([]string{session, w.agent, w.Address, fmt.Sprint(w.Port), w.Fingerprint, w.Dir})
	w.scope = fmt.Sprintf("%x", sha256.Sum256(b))[:24]
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var probe strings.Builder
	probe.WriteString("tmux -V >/dev/null 2>&1 || exit 127; printf 'ready\\n'; ")
	probe.WriteString(`if read -r boot 2>/dev/null < /proc/sys/kernel/random/boot_id; then printf 'boot:%s\n' "$boot"; fi; `)
	for _, slot := range []string{"1", "2", "3", "4", "agent"} {
		fmt.Fprintf(&probe, "%s has-session -t work 2>/dev/null && echo %s; ", w.mux(slot), slot)
	}
	probe.WriteString("exit 0")
	res, err := w.nativeRun(ctx, probe.String())
	if err != nil {
		return err
	}
	_, sessions, ready := strings.Cut(res.Content, "ready\n")
	if res.Code != 0 || !ready {
		return errors.New("tmux unavailable on SSH host")
	}
	// During discovery only attach to existing sessions. A job finishing
	// between the probe and attach must not launch a replacement shell.
	for _, slot := range strings.Fields(sessions) {
		if linuxBoot.MatchString(slot) {
			// Avoid storing or exposing a host-wide identifier across conversations.
			w.boot = fmt.Sprintf("%x", sha256.Sum256([]byte(w.scope+slot)))[:24]
			continue
		}
		if !ValidTerminal(slot) {
			continue
		}
		w.restoring = slot
		_, err = w.terminals.Start(slot, w.Dir, 100, 32, false)
		w.restoring = ""
		if err != nil {
			w.terminals.CloseAll()
			return err
		}
	}
	return nil
}

func (w *workspace) muxBootstrap(slot, dir, marker string, restart bool) string {
	mux := w.mux(slot)
	cmd := "test -t 0 && cd " + quote(dir) + " || exit 1; "
	if restart {
		cmd += mux + " kill-session -t work 2>/dev/null || true; "
	}
	if w.restoring != slot {
		cmd += mux + " has-session -t work 2>/dev/null || " + mux + " new-session -d -s work -c \"$PWD\" \\; set-option -g status off || exit 1; "
	}
	return cmd + mux + " has-session -t work && printf %s " + quote(marker) + " && exec " + mux + " attach-session -t work"
}

func (w *workspace) stopTerminal(ctx context.Context, slot string) error {
	if !ValidTerminal(slot) {
		return errors.New("invalid SSH terminal")
	}
	if w.Persistent {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		mux := w.mux(slot)
		res, err := w.nativeRun(ctx, "if "+mux+" has-session -t work 2>/dev/null; then "+mux+" kill-session -t work; fi")
		if err != nil {
			return err
		}
		if res.Code != 0 {
			return errors.New("could not stop remote tmux session")
		}
	}
	w.terminals.Stop(slot)
	return nil
}

func (s *Service) StopTerminal(ctx context.Context, agent, session, id, slot string) error {
	w := s.lookup(agent, session, id)
	if w == nil {
		return errors.New("SSH workspace disconnected")
	}
	return w.stopTerminal(ctx, slot)
}
