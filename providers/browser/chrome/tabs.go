package chrome

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/hedeqiang/crewbase/capabilities/browser"
)

var _ browser.TabbedBrowser = (*Chrome)(nil)

func (in *instance) activeTargetID() target.ID {
	if in == nil {
		return ""
	}
	if in.tabCtx != nil {
		if fc := chromedp.FromContext(in.tabCtx); fc != nil && fc.Target != nil {
			return fc.Target.TargetID
		}
	}
	if in.frames != nil {
		return in.frames.pageT
	}
	return ""
}

// Tabs implements browser.TabbedBrowser for Chrome CDP.
func (c *Chrome) Tabs(agentID string) []browser.TabInfo {
	in := c.peek(agentID)
	if !in.alive() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ts, err := targets(ctx, in.browserCtx, 3*time.Second)
	if err != nil {
		return nil
	}
	activeID := in.activeTargetID()
	out := make([]browser.TabInfo, 0, len(ts))
	for _, t := range ts {
		if t.Type != "page" {
			continue
		}
		title := strings.TrimSpace(t.Title)
		if title == "" {
			title = t.URL
		}
		out = append(out, browser.TabInfo{
			ID:     string(t.TargetID),
			Title:  title,
			URL:    t.URL,
			Active: t.TargetID == activeID,
			Owner:  "agent",
			Agent:  agentID,
		})
	}
	return out
}

// OpenTab implements browser.TabbedBrowser by creating and activating a new Chrome tab.
func (c *Chrome) OpenTab(ctx context.Context, agentID, rawURL string) (browser.TabInfo, error) {
	in, err := c.ensure(ctx, agentID)
	if err != nil {
		return browser.TabInfo{}, err
	}
	u := strings.TrimSpace(rawURL)
	if u == "" {
		u = "about:blank"
	} else if parsed, err := url.Parse(u); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "about") {
		return browser.TabInfo{}, fmt.Errorf("invalid tab URL %q", rawURL)
	}
	var newID target.ID
	if in.frames != nil {
		var r struct {
			TargetID target.ID `json:"targetId"`
		}
		if err := in.frames.call(ctx, "", "Target.createTarget", map[string]any{"url": u}, &r); err != nil {
			return browser.TabInfo{}, fmt.Errorf("chrome open tab: %w", err)
		}
		newID = r.TargetID
	} else {
		tabCtx, tabCancel := chromedp.NewContext(in.browserCtx)
		if err := initTab(ctx, tabCtx, c.start, in.headless); err != nil {
			tabCancel()
			return browser.TabInfo{}, fmt.Errorf("chrome open tab: %w", err)
		}
		if u != "about:blank" {
			_ = (&cdpPage{tab: tabCtx}).Navigate(ctx, u)
		}
		if fc := chromedp.FromContext(tabCtx); fc != nil && fc.Target != nil {
			newID = fc.Target.TargetID
		}
		tabCancel()
	}
	if newID == "" {
		return browser.TabInfo{}, errors.New("chrome open tab: target id missing")
	}
	if err := c.SwitchTab(ctx, agentID, string(newID)); err != nil {
		return browser.TabInfo{}, err
	}
	for _, tab := range c.Tabs(agentID) {
		if tab.ID == string(newID) {
			return tab, nil
		}
	}
	return browser.TabInfo{ID: string(newID), URL: u, Title: u, Active: true, Owner: "agent", Agent: agentID}, nil
}

// SwitchTab implements browser.TabbedBrowser by activating the target and rebinding in.page.
func (c *Chrome) SwitchTab(ctx context.Context, agentID, tabID string) error {
	s, err := c.slot(agentID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	in := s.inst.Load()
	if !in.alive() {
		s.mu.Unlock()
		return browser.ErrNotRunning
	}
	tid := target.ID(tabID)
	if in.frames != nil {
		if err := in.frames.call(ctx, "", "Target.activateTarget", map[string]any{"targetId": tid}, nil); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("chrome switch tab %s: %w", tabID, err)
		}
	}
	if in.activeTargetID() != tid {
		prevCancel := in.tabCancel
		c.forgetFilter(in)
		in.tabCtx, in.tabCancel = chromedp.NewContext(in.browserCtx, chromedp.WithTargetID(tid), chromedp.WithDetachOnCancel())
		if err := initTab(ctx, in.tabCtx, c.start, in.headless); err != nil {
			in.tabCancel()
			s.mu.Unlock()
			return fmt.Errorf("chrome attach tab %s: %w", tabID, err)
		}
		if prevCancel != nil {
			prevCancel()
		}
		in.page = &cdpPage{tab: in.tabCtx}
		if in.frames != nil {
			in.frames.close()
			in.frames = nil
		}
		ws := in.wsURL
		if ws == "" {
			ws = c.attach
		}
		if ws != "" {
			c.openFrames(ctx, in, ws)
		}
		c.applyFilter(in)
	}
	in.touch()
	s.mu.Unlock()
	c.changed(c.State(agentID))
	return nil
}

// CloseTab implements browser.TabbedBrowser by closing the specified Chrome tab.
func (c *Chrome) CloseTab(ctx context.Context, agentID, tabID string) error {
	s, err := c.slot(agentID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	in := s.inst.Load()
	if !in.alive() {
		s.mu.Unlock()
		return browser.ErrNotRunning
	}
	tid := target.ID(tabID)
	wasActive := in.activeTargetID() == tid
	if in.frames != nil {
		if err := in.frames.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": tid}, nil); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("chrome close tab %s: %w", tabID, err)
		}
		// Chrome removes closed targets asynchronously; wait briefly so callers
		// calling Tabs() immediately after CloseTab see the updated tab list.
		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			ts, err := targets(ctx, in.browserCtx, 500*time.Millisecond)
			if err != nil {
				break
			}
			still := false
			for _, t := range ts {
				if t.TargetID == tid {
					still = true
					break
				}
			}
			if !still {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	var fallback target.ID
	if wasActive {
		if ts, err := targets(ctx, in.browserCtx, 3*time.Second); err == nil {
			for _, t := range ts {
				if t.Type == "page" && t.TargetID != tid {
					fallback = t.TargetID
					break
				}
			}
		}
	}
	s.mu.Unlock()
	if wasActive && fallback != "" {
		_ = c.SwitchTab(ctx, agentID, string(fallback))
	} else {
		c.changed(c.State(agentID))
	}
	return nil
}

// OpenWindowAt opens a real headed desktop Chrome window directly for agentID
// at rawURL and begins a takeover held by `by`. When Chrome is not yet running
// it launches headed on the very first start (avoiding a headless->headed
// restart) so Google/Apple/SSO OAuth sign-in opens cleanly in ~1s.
func (c *Chrome) OpenWindowAt(ctx context.Context, agentID, by, rawURL string) error {
	if by == "" {
		by = "user"
	}
	if !c.canWindow() && c.headless {
		return browser.ErrNoWindow
	}
	s, err := c.slot(agentID)
	if err != nil {
		return err
	}
	if _, err := c.ctl.Begin(agentID, by); err != nil {
		return err
	}
	// Lift agent allowlist while human is signing in (OAuth redirects across domains).
	c.SetHostFilter(agentID, nil)

	s.mu.Lock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		s.mu.Unlock()
		return browser.ErrClosed
	}

	in := s.inst.Load()
	needWatch := false
	switch {
	case !in.alive():
		// Direct headed launch: no wasted headless startup!
		if in != nil {
			c.stopLocked(s, in)
		}
		launched, lerr := c.launch(ctx, agentID, false)
		if lerr != nil {
			s.mu.Unlock()
			_ = c.ctl.End(agentID)
			return lerr
		}
		s.window.Store(true)
		in = launched
		in.touch()
		s.inst.Store(in)
		needWatch = true
	case !s.window.Load() && c.headless:
		// Running headless: switch cleanly to headed desktop window carrying cookies & tabs.
		if serr := c.switchLocked(ctx, s, agentID, true); serr != nil {
			s.mu.Unlock()
			return serr
		}
		in = s.inst.Load()
		needWatch = true
	}

	if restorable(rawURL) && in.alive() {
		nctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_ = in.page.Navigate(nctx, rawURL)
		cancel()
		if in.frames != nil {
			_ = in.frames.call(ctx, "", "Target.activateTarget", map[string]any{"targetId": in.frames.pageT}, nil)
		}
	}
	if in.alive() {
		s.carry = &carry{tabs: []tabState{{URL: rawURL, Agent: true, Front: true}}}
	}
	s.mu.Unlock()

	if needWatch && in != nil {
		go c.watch(agentID, s, in)
	}
	c.changed(c.State(agentID))
	return nil
}
