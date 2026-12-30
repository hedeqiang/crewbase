package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceEditor(t *testing.T) {
	for _, doc := range []workspaceDocument{
		{Path: "docs/README.MD", Mode: "save", Text: "# 标题\r\n\r\nOriginal\n"},
		{Path: "main.go", Mode: "draft", Text: "package main\n" + strings.Repeat("// comment\n", 155)},
		{Path: "hello.py", Mode: "compare", Original: "x = 1\n", Text: "x = 2\n"},
	} {
		t.Run(doc.Mode, func(t *testing.T) {
			b := doc.buffer(doc.Text)
			if b.Modified() || documentText(b) != doc.Text {
				t.Fatal("changed line endings on open")
			}
			applied, canceled := 0, 0
			tt := ui.NewTester(func() { doc.view(b, func() { applied++ }, func() { canceled++ }) }, 1000, 680)
			defer tt.Close()
			tt.Frame()
			if doc.Mode != "compare" {
				tt.Type("X")
				tt.Frame()
				if !b.Modified() || !strings.HasPrefix(documentText(b), "X") {
					t.Fatalf("could not type into %s", doc.Path)
				}
				b.Undo()
				tt.Frame()
				if documentText(b) != doc.Text {
					t.Fatal("undo dropped original line endings")
				}
			}
			if doc.markdown() {
				if _, ok := tt.Find("Original"); !ok {
					t.Fatalf("missing Markdown preview: %v", tt.Texts())
				}
				if err := tt.Click(tr("hidePreview")); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				b.Set("# Changed\n\nAfter editing")
				tt.Frame()
				if err := tt.Click(tr("showPreview")); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if _, ok := tt.Find("After editing"); !ok {
					t.Fatalf("stale preview: %v", tt.Texts())
				}
			}
			tt.Key(ui.Cmd, ui.KeyS)
			if applied != 1 {
				t.Fatal("save shortcut lost")
			}
			if err := tt.Click(tr("cancelEdit")); err != nil || canceled != 1 {
				t.Fatalf("cancel: %v", err)
			}
			if err := tt.Click(tr("doc." + doc.Mode)); err != nil || applied != 2 {
				t.Fatalf("apply: %v", err)
			}
			if bad := tt.Untracked(); len(bad) > 0 {
				t.Errorf("untracked: %v", bad)
			}
		})
	}
}

func TestDocumentTextLineEndings(t *testing.T) {
	for _, text := range []string{"", "一行", "a\nb\n", "a\r\nb\r\n", "a\rb", "a\r\nb\nc\r"} {
		buf := (workspaceDocument{}).buffer(text)
		if got := documentText(buf); got != text {
			t.Errorf("documentText = %q, want %q", got, text)
		}
	}
}

func BenchmarkDocumentText(b *testing.B) {
	for _, tc := range []struct{ name, ending string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
		b.Run(tc.name, func(b *testing.B) {
			text := strings.Repeat("A line of text."+tc.ending, 65536)
			buf := (workspaceDocument{}).buffer(text)
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				if len(documentText(buf)) != len(text) {
					b.Fatal("changed document length")
				}
			}
		})
	}
}

func TestWorkspaceLargeMarkdown(t *testing.T) {
	doc := workspaceDocument{Path: "notes.markdown", Mode: "draft", Text: "# Initial"}
	b := doc.buffer(doc.Text)
	tt := ui.NewTester(func() { doc.view(b, func() {}, func() {}) }, 1000, 680)
	defer tt.Close()
	tt.Frame()
	padding := strings.Repeat("\n", 65<<10)
	b.Set("# Intermediate" + padding)
	tt.Frame()
	b.Set("# Latest" + padding)
	tt.Frame()
	if _, ok := tt.Find("Initial"); !ok {
		t.Fatal("large preview refreshed on every edit")
	}
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("Latest"); !ok {
		t.Fatalf("missing latest preview: %v", tt.Texts())
	}
}

func TestWorkspaceBoundary(t *testing.T) {
	d := Desktop{&shell{}}
	if err := d.WorkbenchReady(context.Background()); err == nil {
		t.Fatal("untrusted page could confirm an update")
	}
	if _, err := d.EditDocument(context.Background(), workspaceDocument{}); err == nil {
		t.Fatal("untrusted editor request")
	}
	if err := d.OpenTerminal(context.Background(), workspaceTerminal{Agent: "kai"}); err == nil {
		t.Fatal("untrusted terminal request")
	}
	if err := d.PanelTerminal(context.Background(), workspaceTerminal{Agent: "kai"}, "start", nil, nil); err == nil {
		t.Fatal("untrusted inline terminal request")
	}
	if err := d.ReadReply(context.Background(), "text", false, nil); err == nil {
		t.Fatal("untrusted reader request")
	}
	for _, v := range []workspaceTerminal{{}, {Agent: "kai", Remote: "x"}, {Agent: "kai", Remote: "x", Session: "y", Terminal: "agent"}, {Agent: "kai", Session: "y", Terminal: "1"}} {
		if _, err := v.socketURL("127.0.0.1", "resume"); err == nil {
			t.Fatal("accepted incomplete or read-only target")
		}
	}
	v := workspaceTerminal{Agent: "kai", Remote: "x", Session: "s", Terminal: "1", Path: "/space dir/?a&restart=1"}
	raw, err := v.socketURL("127.0.0.1:12345", "resume")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path != "/ws/ssh-terminal" || u.Query().Get("path") != v.Path || u.Query().Has("restart") || u.Query().Get("resume") != "1" {
		t.Fatal(raw)
	}
}

func TestTerminalStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := newTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer tok" || q.Has("token") || q.Get("resume") != "1" || q.Get("agent") != "a" || r.URL.Path != "/ws/terminal" {
			t.Error("wrong gateway request")
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ws.Write(ctx, websocket.MessageText, []byte(`{"type":"status","running":true}`))
		ws.Write(ctx, websocket.MessageBinary, []byte("first"))
		ws.Write(ctx, websocket.MessageBinary, []byte("second"))
		kind, b, err := ws.Read(ctx)
		var resize struct {
			Type       string
			Cols, Rows int
		}
		if err != nil || kind != websocket.MessageText || json.Unmarshal(b, &resize) != nil || resize.Type != "resize" || resize.Cols != 100 || resize.Rows != 35 {
			t.Errorf("resize: %s %v", b, err)
		}
		kind, b, err = ws.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || string(b) != "中文\x03" {
			t.Errorf("input: %q %v", b, err)
		}
		ws.Write(ctx, websocket.MessageText, []byte(`{"type":"exit"}`))
	}))
	c, err := attachTerminal(ctx, d, workspaceTerminal{Agent: "a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Resize(100, 35); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Write([]byte("中文\x03")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 11)
	for i := range got {
		if _, err = io.ReadFull(c, got[i:i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if string(got) != "firstsecond" {
		t.Fatalf("output %q", got)
	}
	if _, err = c.Read(got); !errors.Is(err, io.EOF) || c.exit.Type != "exit" {
		t.Fatalf("exit: %+v, %v", c.exit, err)
	}
}

func TestTerminalClipboardPolicy(t *testing.T) {
	opts := terminalOptions(nil)
	if !opts.CopyVisibleOnly || !opts.NoClipboardWrite || opts.ClipboardRead != terminal.ClipboardDeny {
		t.Fatal("only user-selected, visible terminal text should reach the clipboard")
	}
}

// Opt in to the official binary download on a clean development machine.
func TestGhosttyReplay(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_GHOSTTY") != "1" {
		t.Skip("set CREWBASE_TEST_GHOSTTY=1 for libghostty-vt integration")
	}
	// A first run may need to download the library before the PTY starts.
	if err := terminal.Load(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	const replay = "history\r\n\x1b[6n"
	recv := make(chan []byte, 1)
	d := newTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"type":"status","running":true,"replayBytes":%d}`, len(replay)))
		ws.Write(ctx, websocket.MessageBinary, []byte(replay))
		ws.Write(ctx, websocket.MessageBinary, []byte("live"))
		for {
			k, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if k == websocket.MessageBinary {
				recv <- b
				return
			}
		}
	}))
	stream, err := attachTerminal(ctx, d, workspaceTerminal{Agent: "a"})
	if err != nil {
		t.Fatal(err)
	}
	term, err := terminal.New(terminalOptions(stream))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for !strings.Contains(term.Text(), "live") && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(term.Text(), "history") || ctx.Err() != nil {
		t.Fatalf("restored text: %q", term.Text())
	}
	term.Send([]byte("hello"))
	select {
	case b := <-recv:
		if !bytes.Equal(b, []byte("hello")) {
			t.Fatalf("device reply leaked into live PTY: %q", b)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
