package main

import (
	"io"
	"net/url"
	"os"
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
	term, err := terminal.New(terminalOptions(struct {
		io.ReadCloser
		io.Writer
	}{r, io.Discard}))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	p := &panelTerminal{term: term, box: ui.NewSignal(terminalBox{})}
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
	current.Set(nil)
	tt.Frame()
	check(800, 520, true)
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
	if bad := tt.Untracked(); len(bad) > 0 {
		t.Fatal(bad)
	}
}
