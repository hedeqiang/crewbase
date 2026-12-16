package main

import (
	"context"
	"encoding/json"
	"errors"

	"io"
	"net"
	"net/http"
	"net/url"

	"time"

	"github.com/egoist/mygo"
)

// Cloud deployments open in an isolated window. SSH stays in the conversation.
type Machine struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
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

	if m.Kind != "cloud" {
		return errors.New("unknown machine type")
	}
	origin, err := machineOrigin(m.Address)
	if err != nil || !machineReady(d.s.machineCtx, origin) {
		return errors.New("Crewbase is unavailable")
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
		})
		win.Show()
	})
	if win == nil {
		return errors.New("could not open Crewbase window")
	}
	return nil
}
