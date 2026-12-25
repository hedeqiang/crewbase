package main

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/hedeqiang/crewbase/capabilities/notify"
)

// maxNeedItems caps the "需要你" submenu; the rest are in the app.
const maxNeedItems = 12

// menuBar is the app's menu bar. On macOS it has the app menu, Edit, View
// and Window; Linux and Windows show it in the window (hidden under the
// custom title bar there, its shortcuts still work).
func (s *shell) menuBar() *mygo.Menu {
	view := []*mygo.MenuItem{
		{Role: mygo.RoleReload},
		{Role: mygo.RoleForceReload},
	}
	if mygo.IsDev() {
		view = append(view, &mygo.MenuItem{Role: mygo.RoleToggleDevTools})
	}
	view = append(view,
		mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleResetZoom},
		&mygo.MenuItem{Role: mygo.RoleZoomIn},
		&mygo.MenuItem{Role: mygo.RoleZoomOut},
		mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleToggleFullScreen},
	)
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: appName, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout, Label: fmt.Sprintf(tr("about"), appName)},
			s.checkUpdatesItem(),
			mygo.Separator(),
			{Label: tr("settings"), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { s.openSettings() }},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide, Label: fmt.Sprintf(tr("hide"), appName)},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit, Label: fmt.Sprintf(tr("quit"), appName)},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: tr("view"), Submenu: view},
		// RoleWindow keeps macOS's list of windows; Close (⌘W) is here
		// because the app has no File menu. Closing hides the window.
		{Role: mygo.RoleWindow, Label: tr("window"), Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleMinimize},
			{Role: mygo.RoleZoom},
			mygo.Separator(),
			{Role: mygo.RoleClose},
			mygo.Separator(),
			{Role: mygo.RoleFront},
		}},
	})
}

// Build once at startup and again as the menu opens. Stable IDs let
// Linux panels patch the visible menu in place, even if the queue moves.
func (s *shell) trayMenu(openAtLogin bool) *mygo.Menu {
	s.mu.Lock()
	needs, cu := s.needs, s.cu
	s.mu.Unlock()
	var sub []*mygo.MenuItem
	for i, n := range needs {
		if i == maxNeedItems {
			sub = append(sub, &mygo.MenuItem{ID: "needs-separator", Type: mygo.MenuItemSeparator}, &mygo.MenuItem{
				ID:    "needs-more",
				Label: fmt.Sprintf(tr("needsMore"), len(needs)-maxNeedItems),
				Click: func(*mygo.MenuItem, *mygo.Window) { s.showWindow() },
			})
			break
		}
		session := n.Session
		sub = append(sub, &mygo.MenuItem{
			ID:    n.ID,
			Label: n.Label,
			Click: func(*mygo.MenuItem, *mygo.Window) { s.openSession(session) },
		})
	}
	if len(sub) == 0 {
		sub = []*mygo.MenuItem{{ID: "needs-none", Label: tr("needsNone"), Disabled: true}}
	}
	var top []*mygo.MenuItem
	if cu != nil {
		top = cu.menuItems()
	}
	return mygo.NewMenu(append(top, []*mygo.MenuItem{
		{ID: "open", Label: fmt.Sprintf(tr("open"), appName), Click: func(*mygo.MenuItem, *mygo.Window) { s.showWindow() }},
		{ID: "needs", Label: fmt.Sprintf(tr("needs"), len(needs)), Submenu: sub, Disabled: len(needs) == 0},
		{ID: "settings-separator", Type: mygo.MenuItemSeparator},
		{ID: "login", Label: tr("atLogin"), Type: mygo.MenuItemCheckbox, Checked: openAtLogin,
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				on := it.Checked
				go func() {
					if err := mygo.App.SetOpenAtLogin(on); err != nil {
						slog.Warn("desktop: open at login", "err", err)
					}
				}()
			}},
		{ID: "keep-running", Label: tr("keepRunning"), Type: mygo.MenuItemCheckbox, Checked: s.prefs.keepRunning(),
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				on := it.Checked
				go s.prefs.setKeepRunning(on)
			}},
		{ID: "updates-separator", Type: mygo.MenuItemSeparator},
		s.checkUpdatesItem(),
		{ID: "quit", Label: fmt.Sprintf(tr("quit"), appName), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	}...))
}

// checkUpdatesItem is "检查更新…" of the app menu and the tray: it shows the
// window, where the check runs in place (the sidebar shows how it goes),
// and once an update is in place it reads "重启以完成更新".
func (s *shell) checkUpdatesItem() *mygo.MenuItem {
	if s.upd != nil && s.upd.state().State == updReady {
		return &mygo.MenuItem{ID: "updates", Label: tr("updRestart"), Click: func(*mygo.MenuItem, *mygo.Window) {
			go func() { _ = s.upd.restart() }()
		}}
	}
	return &mygo.MenuItem{ID: "updates", Label: tr("updCheck"), Click: func(*mygo.MenuItem, *mygo.Window) {
		s.showWindow()
		if s.upd != nil {
			go s.upd.check(true)
		}
	}}
}

// The title stays live even while the menu is closed.
func (s *shell) updateTrayTitle() {
	if runtime.GOOS != "darwin" {
		return
	}
	s.mu.Lock()
	tray, count, cu := s.tray, len(s.needs), s.cu
	s.mu.Unlock()
	if tray == nil {
		return
	}
	title := ""
	if count > 0 {
		title = fmt.Sprint(count)
	}
	if cu != nil {
		if t := cu.title(); t != "" {
			title = strings.TrimSpace(t + " " + title)
		}
	}
	tray.SetTitle(title)
}

func (s *shell) updateTrayTip() {
	s.mu.Lock()
	tray, count := s.tray, len(s.needs)
	s.mu.Unlock()
	if tray == nil {
		return
	}
	tip := appName
	if count > 0 {
		tip = fmt.Sprintf(tr("needsTip"), appName, count)
	}
	tray.SetToolTip(tip)
	tray.SetAccessibilityLabel(tip)
}

func (s *shell) refreshBadge() {
	s.mu.Lock()
	n := max(len(s.needs), int(s.webBadge.Load()))
	s.mu.Unlock()
	mygo.App.SetBadgeCount(n)
}

// watchNeeds recomputes what needs you whenever the daemon signals a
// change, coalescing bursts, and every 30 s in case a signal was missed.
func (s *shell) watchNeeds(d *daemon) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	lastCount := -1
	for {
		if s.quitting.Load() {
			return
		}
		ns, err := d.needs(context.Background())
		if err != nil {
			slog.Debug("desktop: needs", "err", err)
		} else {
			s.mu.Lock()
			s.needs = ns
			s.mu.Unlock()
			if len(ns) != lastCount {
				lastCount = len(ns)
				s.updateTrayTitle()
				s.updateTrayTip()
				s.refreshBadge()
			}
		}
		select {
		case <-d.changed:
			time.Sleep(150 * time.Millisecond) // coalesce
		case <-tick.C:
		}
	}
}

// showNotifications turns notify events into system notifications. While
// the window is in front the web UI's in-page toast shows the same event,
// so the native one is skipped then.
func (s *shell) showNotifications(d *daemon) {
	for n := range d.notes {
		if s.quitting.Load() {
			return
		}
		if win := s.window(); win != nil && mygo.App.IsActive() && win.IsVisible() && !win.IsMinimized() {
			continue
		}
		s.notify(n)
	}
}

func (s *shell) notify(n notify.Notification) {
	note := mygo.NewNotification(mygo.NotificationOptions{
		ID:    "crewbase/" + n.ID,
		Title: n.Title,
		Body:  n.Body,
		Group: n.Session,
	})
	session := n.Session
	note.OnClick(func() {
		s.openSession(session)
		note.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := note.ShowContext(ctx)
	noteResult(err)
	if err != nil {
		slog.Warn("desktop: notification", "err", err)
	}
}
