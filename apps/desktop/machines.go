package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/egoist/mygo"
)

// Only the trusted desktop page can ask the local OpenSSH client to connect.
// Never expose this through the daemon API or carry the local admin token.
type Machine struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Service int    `json:"service"`
}

var sshDestination = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func (m Machine) sshArgs(localPort int) ([]string, error) {
	if !sshDestination.MatchString(m.Address) || len(m.Address) > 255 || m.Service < 1 || m.Service > 65535 || m.Port < 0 || m.Port > 65535 {
		return nil, errors.New("invalid SSH address or port")
	}
	// Leave user, key and port defaults to ~/.ssh/config. No command, tty,
	// password prompt, background child, or shared control socket.
	args := []string{
		"-NT", "-S", "none",
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no",
		"-o", "ForwardAgent=no", "-o", "PermitLocalCommand=no", "-o", "ForkAfterAuthentication=no",
		"-o", "ExitOnForwardFailure=yes", "-o", "ConnectTimeout=8",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
	}
	if m.Port != 0 {
		args = append(args, "-p", strconv.Itoa(m.Port))
	}
	return append(args, "-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, m.Service), "--", m.Address), nil
}

func machineOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid Crewbase origin")
	}
	loopback := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return "", errors.New("HTTPS required outside loopback")
	}
	return u.Scheme + "://" + u.Host, nil
}

// Probe the unauthenticated gateway response, never following redirects.
func machineReady(ctx context.Context, origin string) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/health", nil)
	if err != nil {
		return false
	}
	client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return resp.StatusCode == http.StatusUnauthorized && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) == nil && body.Error.Code == "unauthorized"
}

type machineTunnel struct {
	origin string
	done   chan struct{}
	stop   context.CancelFunc
}

func startMachineTunnel(ctx context.Context, m Machine, ssh string) (*machineTunnel, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := listener.Addr().(*net.TCPAddr)
	listener.Close()
	args, err := m.sshArgs(addr.Port)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &machineTunnel{origin: "http://" + addr.String(), done: make(chan struct{}), stop: cancel}
	cmd := exec.CommandContext(ctx, ssh, args...)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	go func() { _ = cmd.Wait(); close(t.done); cancel() }()
	probe, finish := context.WithTimeout(ctx, 12*time.Second)
	defer finish()
	for {
		select {
		case <-probe.Done():
			cancel()
			return nil, errors.New("SSH connection failed")
		case <-time.After(160 * time.Millisecond):
			if machineReady(probe, t.origin) && ctx.Err() == nil {
				return t, nil
			}
		}
	}
}

// OpenMachine gives a remote deployment its own isolated web session. Closing
// this window only disconnects the tunnel, never stops work on the host.
func (d Desktop) OpenMachine(m Machine) error {
	// A second click should return to the existing conversation, including
	// its authenticated session and any unsent draft.
	var existing *mygo.Window
	mygo.RunOnMain(func() {
		existing = d.s.machineWindows[m]
		if existing != nil {
			if existing.IsMinimized() {
				existing.Restore()
			}
			existing.Show()
			existing.Focus()
		}
	})
	if existing != nil {
		return nil
	}

	var tunnel *machineTunnel
	var origin string
	switch m.Kind {
	case "ssh":
		var err error
		tunnel, err = startMachineTunnel(d.s.machineCtx, m, "ssh")
		if err != nil {
			return err
		}
		origin = tunnel.origin
	case "cloud":
		var err error
		origin, err = machineOrigin(m.Address)
		if err != nil || !machineReady(d.s.machineCtx, origin) {
			return errors.New("Crewbase is unavailable")
		}
	default:
		return errors.New("unknown machine type")
	}
	var win *mygo.Window
	mygo.RunOnMain(func() {
		if d.s.quitting.Load() {
			return
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			Title: "Crewbase · " + m.Address, Width: 1190, Height: 810, MinWidth: 420, MinHeight: 480,
			URL:  origin + "/?runOn=" + m.Kind,
			Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession()},
		})
		if win == nil {
			return
		}
		if d.s.machineWindows == nil {
			d.s.machineWindows = make(map[Machine]*mygo.Window)
		}
		d.s.machineWindows[m] = win
		win.OnClosed(func() {
			delete(d.s.machineWindows, m)
			if tunnel != nil {
				tunnel.stop()
			}
		})
		if tunnel != nil {
			// Do not leave a tab sending requests to a released loopback port.
			go func() {
				<-tunnel.done
				mygo.RunOnMain(func() {
					if d.s.machineWindows[m] == win {
						win.Close()
					}
				})
			}()
		}
		win.Show()
	})
	if win == nil {
		if tunnel != nil {
			tunnel.stop()
		}
		return errors.New("could not open Crewbase window")
	}
	return nil
}
