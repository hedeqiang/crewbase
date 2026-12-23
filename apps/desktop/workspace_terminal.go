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
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/features/sshwork"
)

type workspaceTerminal struct {
	Agent    string `json:"agent"`
	Remote   string `json:"remote,omitempty"`
	Session  string `json:"session,omitempty"`
	Terminal string `json:"terminal,omitempty"`
	Path     string `json:"path,omitempty"`
}

// The gateway owns the PTY, its lifetime and its authorization. Pop-outs only
// reattach to a running process. Never launch a local shell on a failed SSH connection.
func (t workspaceTerminal) socketURL(addr, mode string) (string, error) {
	q := url.Values{"agent": {t.Agent}, "cols": {"80"}, "rows": {"24"}}
	if t.Agent == "" {
		return "", errors.New("missing agent")
	}
	switch mode {
	case "resume", "restart":
		q.Set(mode, "1")
	case "start":
	default:
		return "", errors.New("unknown terminal mode")
	}
	path := "/ws/terminal"
	if t.Remote != "" || t.Session != "" || t.Terminal != "" || t.Path != "" {
		if t.Remote == "" || t.Session == "" || !sshwork.ValidTerminal(t.Terminal) || t.Terminal == "agent" {
			return "", errors.New("invalid interactive SSH terminal")
		}
		path = "/ws/ssh-terminal"
		q.Set("remote", t.Remote)
		q.Set("session", t.Session)
		q.Set("terminal", t.Terminal)
		q.Set("path", t.Path)
	}
	u := url.URL{Scheme: "ws", Host: addr, Path: path, RawQuery: q.Encode()}
	return u.String(), nil
}

// terminalStream implements terminal.Options.Conn and Resize. The first
// bytes are a passive snapshot, then the socket supplies live PTY data.
type terminalStream struct {
	ctx     context.Context
	ws      *websocket.Conn
	pending io.Reader
	status  terminalNotice
	exit    terminalNotice // read only after terminal.Done
}

func (c *terminalStream) Read(p []byte) (int, error) {
	for {
		if c.pending == nil {
			typ, r, err := c.ws.Reader(c.ctx)
			if err != nil {
				return 0, err
			}
			// ServeSocket sends only exit/error controls after the handshake.
			if typ != websocket.MessageBinary {
				var control terminalNotice
				if err := json.NewDecoder(r).Decode(&control); err != nil {
					return 0, err
				}
				if control.Type == "exit" || control.Type == "error" {
					c.exit = control
					return 0, io.EOF
				}
				return 0, errors.New("unexpected terminal control")
			}
			c.pending = r
		}
		n, err := c.pending.Read(p)
		if err != io.EOF {
			return n, err
		}
		c.pending = nil
		if n > 0 {
			return n, nil
		}
	}
}

func (c *terminalStream) send(kind websocket.MessageType, p []byte) error {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	return c.ws.Write(ctx, kind, p)
}

func (c *terminalStream) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		size := min(len(p), 64<<10)
		if err := c.send(websocket.MessageBinary, p[:size]); err != nil {
			return n, err
		}
		n += size
		p = p[size:]
	}
	return n, nil
}

func (c *terminalStream) Resize(cols, rows int) error {
	return c.send(websocket.MessageText, fmt.Appendf(nil, `{"type":"resize","cols":%d,"rows":%d}`, cols, rows))
}

func (c *terminalStream) Close() error { return c.ws.CloseNow() }

func terminalOptions(conn io.ReadWriteCloser) terminal.Options {
	return terminal.Options{
		Conn: conn,
		// Keep the system monospace metrics. Use installed symbol fonts
		// for prompt glyphs missing from the primary face.
		Font:             terminal.Font{Family: "monospace, Symbols Nerd Font Mono, 0xProto Nerd Font Mono, Maple Mono NF CN", Antialiased: true},
		Cursor:           terminal.CursorBar,
		NoClipboardWrite: true,
		ClipboardRead:    terminal.ClipboardDeny,
		CopyVisibleOnly:  true, // Keep SGR 8 concealed text out of copied commands.
		ImageLimit:       32 << 20,
		OpenLink: func(link string) bool {
			// Let MyGo open only safe web/mail links. Suppress local paths
			// and custom schemes printed by a program or remote shell.
			return !ui.SafeToOpen(link)
		},
	}
}

// Old escape sequences can query the terminal. Decode them in isolation
// so automatic replies from replay can never become input to the live PTY.
func passiveReplay(p []byte) ([]byte, error) {
	r, w := io.Pipe()
	defer w.Close()
	sink := struct {
		io.ReadCloser
		io.Writer
	}{r, io.Discard}
	t, err := terminal.New(terminalOptions(sink))
	if err != nil {
		return nil, err
	}
	defer t.Close()
	t.Feed(p)
	return t.Snapshot(), nil
}

func attachTerminal(ctx context.Context, d *daemon, t workspaceTerminal) (*terminalStream, error) {
	return connectTerminal(ctx, d, t, "resume")
}

func connectTerminal(ctx context.Context, d *daemon, t workspaceTerminal, mode string) (*terminalStream, error) {
	endpoint, err := t.socketURL(d.addr, mode)
	if err != nil {
		return nil, err
	}
	setup, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := *loopbackClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ws, _, err := websocket.Dial(setup, endpoint, &websocket.DialOptions{HTTPClient: &client, HTTPHeader: http.Header{"Authorization": {"Bearer " + d.token}}})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(256 << 10)
	c := &terminalStream{ctx: ctx, ws: ws}
	if err = c.handshake(setup); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *terminalStream) handshake(ctx context.Context) error {
	kind, p, err := c.ws.Read(ctx)
	if err != nil {
		return err
	}
	var st terminalNotice
	if kind != websocket.MessageText || json.Unmarshal(p, &st) != nil || st.Replay < 0 {
		return errors.New("invalid terminal status")
	}
	if st.Type == "error" && st.Error != "" {
		return errors.New(st.Error)
	}
	if st.Type != "status" || !st.Running {
		return errors.New("terminal session unavailable")
	}
	c.status = st
	if st.Replay == 0 {
		return nil
	}
	kind, p, err = c.ws.Read(ctx)
	if err != nil {
		return err
	}
	if kind != websocket.MessageBinary || len(p) != st.Replay {
		return errors.New("invalid terminal replay")
	}
	frame, err := passiveReplay(p)
	if err != nil {
		return err
	}
	c.pending = bytes.NewReader(frame)
	return nil
}

// OpenTerminal resolves when the native view closes. The web panel suspends
// its renderer for that interval so only one client sends replies and resizes.
func (d Desktop) OpenTerminal(ctx context.Context, t workspaceTerminal) error {
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return err
	}
	host := d.s.daemon()
	if host == nil {
		return errors.New("workspace unavailable")
	}
	if err := terminal.Load(); err != nil {
		return err
	}
	conn, err := attachTerminal(ctx, host, t)
	if err != nil {
		return err
	}
	term, err := terminal.New(terminalOptions(conn))
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer term.Close()
	closed := make(chan struct{})
	var win *mygo.Window
	mygo.RunOnMain(func() {
		if parent.IsDestroyed() || ctx.Err() != nil || d.s.quitting.Load() {
			return
		}
		title := tr("nativeTerminal") + " · " + t.Agent
		if t.Remote != "" {
			title += " · SSH " + t.Terminal
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			Parent: parent, Title: title, Width: 900, Height: 560, MinWidth: 360, MinHeight: 200,
			Content: ui.View(func() {
				terminal.View(term).Style(s.Width(s.Fill), s.Height(s.Fill)).Focus()
			}),
		})
		win.OnClosed(func() { close(closed) })
	})
	if win == nil {
		return context.Canceled
	}
	select {
	case <-ctx.Done():
		win.Destroy()
		return ctx.Err()
	case <-closed:
		return nil
	}
}
