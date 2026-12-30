package main

import (
	"runtime"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MyGo's field, count and buttons have minimum widths. Fit them together
// in the 300-point panel and the 320-point reader, including Chinese labels.
func fitFindBar(parent ui.Element, bar *ui.FindBarElement) {
	size := parent.Size()
	bar.Style(s.Dynamic(func() s.Attr {
		const minWidth = 384
		w := size.Get().Width
		if w <= 0 || w >= minWidth {
			return s.Width(s.Fill)
		}
		return s.Of(s.Width(minWidth), s.Pose(s.Transform{OriginX: s.Frac(0), Scale: w / minWidth}))
	}))
}

// Search stays in the native view. The shell and the WebView never receive
// the query, scrollback or keystrokes typed into the find field.
type terminalFind struct {
	open           *ui.Signal[bool]
	query          *ui.Signal[string]
	current, total *ui.Signal[int]
	bar            *ui.FindBarElement
	term           *terminal.Terminal
}

func terminalFindMods() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Cmd
	}
	return ui.Ctrl | ui.Shift // Ctrl+F belongs to the foreground program.
}

func (f *terminalFind) show() {
	f.open.Set(true)
	f.bar.Focus()
}

// OnKey runs before Ghostty encodes input for the PTY. Window-wide
// shortcuts would also take keys from other panels in the workbench.
func (f *terminalFind) bind(opts *terminal.Options) {
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if key == ui.KeyF && mods == terminalFindMods() {
			f.show()
			return true
		}
		return false
	}
	// A grid resize (including opening the bar) can invalidate Ghostty's
	// selected cell after the current search frame. Refresh the same query,
	// then pick the newest result if the selection was lost.
	opts.OnResize = func(_, _ int) {
		if st := f.term.SearchStatus(); st.Text != "" {
			f.term.Search(st.Text)
		}
	}
	opts.OnSearch = func(st terminal.SearchStatus) {
		if f.open.Peek() && st.Text == f.query.Peek() {
			if st.Total > 0 && st.Selected == 0 {
				f.term.SearchNext()
			}
			f.total.Set(st.Total)
			f.current.Set(max(0, st.Selected-1))
		}
	}
}

func (f *terminalFind) view(term *terminal.Terminal) ui.Element {
	f.term = term
	f.open, f.query = ui.NewSignal(false), ui.NewSignal("")
	f.current, f.total = ui.NewSignal(0), ui.NewSignal(0)
	var view ui.Element
	root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
	root.Children(func() {
		f.bar = ui.FindBar(f.open, f.query, f.total.Get, f.current)
		fitFindBar(root, f.bar)
		f.bar.OnShortcut(terminalFindMods(), ui.KeyF, f.show)
		view = terminal.View(term).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	})
	ui.Watch(func() string {
		if f.open.Get() {
			return f.query.Get()
		}
		return ""
	}, func(text, _ string) {
		f.total.Set(0)
		f.current.Set(0)
		term.Search(text)
	})
	ui.Watch(f.open.Get, func(open, wasOpen bool) {
		if wasOpen && !open {
			view.Focus()
		}
	})
	// MyGo's bar is zero-based. Ghostty reports a one-based selection
	// that can itself change as more output arrives. Only move on a user
	// step, never in response to Ghostty reporting its own selection.
	ui.Watch(f.current.Get, func(index, _ int) {
		st := term.SearchStatus()
		if !f.open.Peek() || st.Text != f.query.Peek() || st.Total < 2 || st.Selected < 1 || index == st.Selected-1 {
			return
		}
		switch index {
		case st.Selected % st.Total:
			term.SearchNext()
		case (st.Selected + st.Total - 2) % st.Total:
			term.SearchPrevious()
		}
	})
	return view
}
