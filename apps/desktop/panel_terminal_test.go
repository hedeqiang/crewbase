package main

import (
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPanelTerminalModes(t *testing.T) {
	target := workspaceTerminal{Agent: "alice", Remote: "work", Session: "abc", Terminal: "1"}
	for _, mode := range []string{"start", "resume", "restart"} {
		endpoint, err := target.socketURL("127.0.0.1:7788", mode)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(endpoint)
		if err != nil || u.Path != "/ws/ssh-terminal" {
			t.Fatal(endpoint)
		}
		q := u.Query()
		if (q.Get("restart") == "1") != (mode == "restart") || (q.Get("resume") == "1") != (mode == "resume") {
			t.Fatal(endpoint)
		}
	}
	if _, err := target.socketURL("localhost", "bogus"); err == nil {
		t.Fatal("accepted invalid mode")
	}
	target.Terminal = "agent"
	if _, err := target.socketURL("localhost", "restart"); err == nil {
		t.Fatal("agent cannot be restarted from panel")
	}
}

func TestPanelTerminalLayout(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_GHOSTTY") != "1" {
		t.Skip("requires libghostty-vt")
	}
	r, w := io.Pipe()
	defer w.Close()
	opts := terminalOptions(struct {
		io.ReadCloser
		io.Writer
	}{r, io.Discard})
	p := &panelTerminal{box: ui.NewSignal(terminalBox{})}
	p.find.bind(&opts)
	term, err := terminal.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	p.term = term
	current := ui.NewSignal[*panelTerminal](nil)
	page := &ui.TestWebView{}
	tt := ui.NewTester(func() {
		ui.WebView(page).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { panelTerminalView(current) })
	}, 1000, 700)
	defer tt.Close()
	tt.Frame()
	current.Set(p)
	tt.Frame()
	check := func(x, y float32, web bool) {
		t.Helper()
		if got := tt.WebViewAt(ui.Point{X: x, Y: y}); (got == page) != web {
			t.Fatalf("expected web=%v at %v,%v, terminal: %v", web, x, y, p.box.Peek())
		}
	}
	check(800, 400, true)
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 60, Y: 10, W: 40, H: 90}, Focus: true})
	tt.Frame()
	check(800, 400, false)
	if b := p.view.Bounds(); !p.view.Focused() || b.X != 600 || b.W != 400 {
		t.Fatalf("expected focused panel, got %v focused=%v", b, p.view.Focused())
	}
	check(500, 400, true)
	check(800, 32, true)
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 70, Y: 55, W: 30, H: 45, Dark: true}})
	tt.Frame()
	check(650, 400, true)
	check(800, 230, true)
	check(800, 520, false)
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 90, W: 80, H: 100}})
	tt.Frame()
	check(800, 520, true)
	if p.view.Focused() {
		t.Fatal("hidden terminal retained keyboard focus")
	}
	// A toolbar command may run while the menu still covers the panel.
	p.command(terminalCommand{Op: "clear", Focus: true})
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 60, Y: 10, W: 40, H: 90}})
	tt.Frame()
	check(800, 520, false)
	if !p.view.Focused() {
		t.Fatal("toolbar did not return focus to the terminal")
	}
	p.command(terminalCommand{Op: "layout"})
	tt.Frame()
	p.command(terminalCommand{Op: "find"})
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 60, Y: 10, W: 40, H: 90}})
	tt.Frame()
	tt.Frame()
	if !p.find.bar.FocusWithin() {
		t.Fatal("toolbar find did not wait for the panel to reappear")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !p.view.Focused() {
		t.Fatal("closing find did not restore panel focus")
	}
	// At the panel's minimum width the localized count and Done button
	// must both fit inside the WebView exclusion region.
	tt.SetLocale("zh-Hans")
	p.command(terminalCommand{Op: "layout", Box: terminalBox{X: 70, Y: 55, W: 30, H: 45}})
	tt.Frame()
	p.command(terminalCommand{Op: "find"})
	tt.Frame()
	tt.Type("needle")
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("完成") {
		t.Fatal("missing localized find controls")
	}
	tt.ClickAt(ui.Point{X: 970, Y: 405})
	if p.find.open.Peek() || !p.view.Focused() {
		t.Fatal("Done button not reachable in a narrow terminal")
	}
	current.Set(nil)
	tt.Frame()
	check(800, 520, true)
}

func TestNativeTerminalFind(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_GHOSTTY") != "1" {
		t.Skip("requires libghostty-vt")
	}
	r, w := io.Pipe()
	defer w.Close()
	var find terminalFind
	opts := terminalOptions(struct {
		io.ReadCloser
		io.Writer
	}{r, io.Discard})
	find.bind(&opts)
	if opts.OnKey(ui.Ctrl, ui.KeyF) {
		t.Fatal("Ctrl+F must remain available to the shell")
	}
	term, err := terminal.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	var view ui.Element
	tt := ui.NewTester(func() {
		view = find.view(term)
		view.Focus()
	}, 560, 300)
	defer tt.Close()
	tt.Frame()
	term.Feed([]byte("first needle\r\n" + strings.Repeat("scrollback\r\n", 100) + "needle 2\r\nneedle 3"))
	tt.Frame()
	tt.Key(terminalFindMods(), ui.KeyF)
	tt.Type("needle")
	check := func(want, total int) {
		t.Helper()
		tt.Advance(100 * time.Millisecond)
		st := term.SearchStatus()
		if st.Selected != want || st.Total != total || find.current.Peek()+1 != want || find.total.Peek() != total {
			t.Fatalf("want %d/%d, native %+v, bar %d/%d", want, total, st, find.current.Peek()+1, find.total.Peek())
		}
	}
	check(1, 3)
	tt.Key(0, ui.KeyEnter)
	check(2, 3)
	tt.Key(ui.Shift, ui.KeyEnter)
	check(1, 3)
	tt.Key(ui.Shift, ui.KeyEnter)
	check(3, 3)
	tt.Resize(420, 240)
	tt.Advance(100 * time.Millisecond)
	if st := term.SearchStatus(); st.Selected < 1 || st.Total != 3 || find.current.Peek()+1 != st.Selected {
		t.Fatalf("lost selection during resize: %+v", st)
	}
	tt.Key(terminalFindMods(), ui.KeyF)
	tt.Type("first")
	check(1, 1)
	tt.Key(terminalFindMods(), ui.KeyF)
	tt.Type("later")
	tt.Advance(100 * time.Millisecond)
	if term.SearchStatus().Total != 0 || !tt.HasText("No matches") {
		t.Fatal("stale matches for a new query")
	}
	term.Feed([]byte("\r\nlater output"))
	check(1, 1)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !view.Focused() || term.SearchStatus().Text != "" || find.open.Peek() {
		t.Fatal("closing find must return to the terminal and clear the search")
	}
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Fatal(bad)
	}
}

func TestReplyReaderFind(t *testing.T) {
	r := newReplyReader("**首项**\n\n"+strings.Repeat("正文\n\n", 42)+"末项", false)
	tt := ui.NewTester(r.view, 520, 300)
	defer tt.Close()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("项")
	check := func(status, text string) {
		t.Helper()
		tt.Advance(100 * time.Millisecond)
		box, ok := tt.Find(text)
		if !ok || !tt.HasText(status) || box.Y < 0 || box.Y+box.H > 300 {
			t.Fatalf("wanted %s showing %q, rect=%+v, got %v", status, text, box, tt.Texts())
		}
	}
	check("1 of 2", "首项")
	tt.Key(0, ui.KeyEnter)
	check("2 of 2", "末项")
	tt.Key(ui.Shift, ui.KeyEnter)
	check("1 of 2", "首项")
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("末项")
	check("1 of 1", "末项")
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("1 of 1") {
		t.Fatal("find bar remained visible")
	}
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Fatal(bad)
	}
}

func TestReplyReader(t *testing.T) {
	r := newReplyReader("# Heading\n\n", true)
	tt := ui.NewTester(r.view, 660, 520)
	defer tt.Close()
	tt.Frame()
	r.update(replyDelta{Text: "Partial"})
	tt.Advance(time.Second)
	if r.text.Peek() != "# Heading\n\nPartial" {
		t.Fatal("missing incremental text")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("Final")
	r.update(replyDelta{Text: "**Final**", Replace: true})
	r.done.Set(true)
	r.update(replyDelta{Text: "stale"})
	tt.Advance(time.Second)
	tt.Frame()
	if r.text.Peek() != "**Final**" {
		t.Fatal("stale edit applied to closed reply")
	}
	if _, ok := tt.Find("Final"); !ok {
		t.Fatalf("unrendered Markdown %v", tt.Texts())
	}
	if !tt.HasText("1 of 1") {
		t.Fatalf("search did not follow the final replacement: %v", tt.Texts())
	}
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Fatal(bad)
	}
}
