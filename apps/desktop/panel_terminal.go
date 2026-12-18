package main

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// All geometry is relative to the main web view's viewport. Percentages
// follow its split pane independently of OS scale and page zoom.
type terminalBox struct {
	X    float32 `json:"x"`
	Y    float32 `json:"y"`
	W    float32 `json:"w"`
	H    float32 `json:"h"`
	Dark bool    `json:"dark"`
}

func (b terminalBox) visible() bool {
	return b.X >= 0 && b.Y >= 0 && b.W > 0 && b.H > 0 && b.X+b.W <= 100.01 && b.Y+b.H <= 100.01
}

type terminalCommand struct {
	Op    string      `json:"op"`
	Box   terminalBox `json:"box"`
	Focus bool        `json:"focus"`
}

type terminalNotice struct {
	Type    string `json:"type"`
	Running bool   `json:"running"`
	Replay  int    `json:"replayBytes,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Shell   string `json:"shell,omitempty"`
	Error   string `json:"error,omitempty"`
}

type panelTerminal struct {
	term        *terminal.Terminal
	box         *ui.Signal[terminalBox]
	view        ui.Element
	focusOnShow bool
}

func panelTerminalView(current *ui.Signal[*panelTerminal]) {
	// Keep the positioning element mounted. Hiding it invalidates the
	// WebView's pointer exclusion region even when the terminal is removed
	// and nothing else in the workbench changes size.
	box := func() terminalBox {
		if p := current.Get(); p != nil {
			return p.box.Get()
		}
		return terminalBox{}
	}
	ui.Box().Style(s.Position(s.Absolute), s.Dynamic(func() s.Attr {
		b := box()
		return s.Of(s.Left(s.Percent(b.X)), s.Top(s.Percent(b.Y)), s.Width(s.Percent(b.W)), s.Height(s.Percent(b.H)))
	})).Hidden(func() bool { return !box().visible() }).Children(func() {
		ui.DynamicOn(current.Get, func(p *panelTerminal) {
			if p == nil {
				return
			}
			p.view = terminal.View(p.term).Style(s.Width(s.Fill), s.Height(s.Fill))
			// Window.Update batches the visibility change. Focus can only
			// move from the WebView once the new box has been laid out.
			ui.AfterFrame(func() {
				if p.focusOnShow && p.box.Peek().visible() {
					p.focusOnShow = false
					p.view.Focus()
				}
			})
		})
	})
}

func (p *panelTerminal) command(cmd terminalCommand) {
	switch cmd.Op {
	case "layout":
		b := cmd.Box
		if !b.visible() {
			b = terminalBox{Dark: b.Dark}
		}
		if old := p.box.Peek(); !old.visible() || old.Dark != b.Dark {
			theme := terminal.LightTheme()
			if b.Dark {
				theme = terminal.DarkTheme()
			}
			p.term.SetTheme(theme, theme)
		}
		if !b.visible() {
			p.focusOnShow = false
		}
		p.box.Set(b)
	case "clear":
		p.term.ClearScreen()
	case "interrupt":
		p.term.Send([]byte{3})
	}
	if cmd.Focus {
		if cmd.Op == "layout" || !p.box.Peek().visible() {
			p.focusOnShow = true
		} else {
			p.view.Focus()
		}
	}
}

// PanelTerminal keeps PTY output entirely on the native side. The source
// carries only layout and toolbar actions. Aborting a call detaches its
// socket without terminating the gateway's session.
func (d Desktop) PanelTerminal(ctx context.Context, t workspaceTerminal, mode string, commands *mygo.Source[terminalCommand], status *mygo.Channel[terminalNotice]) error {
	win, err := d.workspaceParent(ctx)
	if err != nil {
		return err
	}
	host := d.s.daemon()
	slot := d.s.panelTerm
	if slot == nil || host == nil {
		return errors.New("workspace unavailable")
	}
	if err := terminal.Load(); err != nil {
		return status.Send(terminalNotice{Type: "unavailable"})
	}
	conn, err := connectTerminal(ctx, host, t, mode)
	if err != nil {
		return err
	}
	opts := terminalOptions(conn)
	opts.NoExitMessage = true // The panel shows a localized restart action.
	term, err := terminal.New(opts)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer term.Close()
	p := &panelTerminal{term: term, box: ui.NewSignal(terminalBox{})}
	win.Update(func() {
		if ctx.Err() == nil {
			slot.Set(p)
		}
	})
	defer win.Update(func() {
		if slot.Peek() == p {
			slot.Set(nil)
		}
	})
	if err := status.Send(conn.status); err != nil {
		return err
	}
	// A normal exit leaves the final screen available to scroll and copy.
	// The tab still owns its layout until the user restarts or leaves.
	// A dropped socket instead wakes the caller for its SSH retry policy.
	go func() {
		<-term.Done()
		if conn.exit.Type == "" || status.Send(conn.exit) != nil {
			commands.Close()
		}
	}()
	for cmd, err := range commands.Values() {
		if err != nil {
			if errors.Is(err, mygo.ErrSourceClosed) {
				return errors.New("terminal disconnected")
			}
			return err
		}
		win.Update(func() {
			if slot.Peek() == p && ctx.Err() == nil {
				p.command(cmd)
			}
		})
	}
	return nil
}
