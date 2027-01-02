package terminal

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type outputProcess struct {
	Process
	src *bytes.Reader
}

func (p outputProcess) Read(buf []byte) (int, error) { return p.src.Read(buf) }
func (p outputProcess) Wait() error                  { return nil }
func (p outputProcess) Close() error                 { return nil }

func BenchmarkTerminalOutput(b *testing.B) {
	data := bytes.Repeat([]byte("sample output\r\n"), 256<<10)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		// Hold the output for a connected renderer without measuring I/O.
		ch := make(chan Event, 512)
		ts := termSession{proc: outputProcess{src: bytes.NewReader(data)}, done: make(chan struct{}), subs: map[chan Event]struct{}{ch: {}}}
		ts.readLoop()
		if ts.total != int64(len(data)) || len(ts.subs) != 1 {
			b.Fatal("incomplete output")
		}
	}
}

func TestReplayWrapAndRecentOutput(t *testing.T) {
	var ts termSession
	var want []byte
	for i, n := range []int{0, 1, maxRingBytes - 3, 7, 32000, maxRingBytes*2 + 1} {
		p := bytes.Repeat([]byte{byte(i)}, n)
		want = append(want, p...)
		ts.recordLocked(p)
		for _, size := range []int{0, 1, 32768, maxRingBytes} {
			if got := ts.tailLocked(size); !bytes.Equal(got, want[max(0, len(want)-size):]) {
				t.Fatalf("write %d, incorrect last %d bytes", i, size)
			}
		}
	}
	snapshot := ts.tailLocked(maxRingBytes)
	ts.recordLocked(bytes.Repeat([]byte("X"), maxRingBytes))
	if !bytes.Equal(snapshot, want[len(want)-maxRingBytes:]) {
		t.Fatal("live output changed an earlier snapshot")
	}
}

func TestDrainOutput(t *testing.T) {
	ch := make(chan Event, 3)
	ch <- Event{Kind: "chunk", Data: []byte("31m")}
	ch <- Event{Kind: "chunk", Data: []byte("红色")}
	ch <- Event{Kind: "exit"}
	close(ch)
	data, last := drainOutput(nil, Event{Kind: "chunk", Data: []byte("\x1b[")}, ch)
	if string(data) != "\x1b[31m红色" || last.Kind != "exit" {
		t.Fatalf("output %q, last event %q", data, last.Kind)
	}
	ch = make(chan Event, 1)
	ch <- Event{Kind: "chunk", Data: []byte("last")}
	data, _ = drainOutput(data[:0], Event{Kind: "chunk", Data: make([]byte, 64<<10)}, ch)
	if len(data) != 64<<10 || len(ch) != 1 {
		t.Fatal("read beyond the frame budget")
	}
	data, last = drainOutput(data[:0], <-ch, ch)
	if string(data) != "last" || last.Kind != "chunk" {
		t.Fatalf("remaining output %q, event %q", data, last.Kind)
	}
}

func TestPTYAttachStartWriteStreamAndStop(t *testing.T) {
	svc := NewService(nil)
	t.Cleanup(svc.CloseAll)

	cwd := t.TempDir()
	st, replay, ch, unsub, err := svc.AttachOrStart("nova", cwd, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	if !st.Running || st.PID == 0 || len(replay) != 0 {
		t.Fatalf("expected fresh running PTY, got st=%+v replayLen=%d", st, len(replay))
	}

	if err := svc.Resize("nova", 100, 30); err != nil {
		t.Fatalf("resize failed: %v", err)
	}

	if err := svc.Write("nova", []byte("echo CREWBASE_PTY_OK\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	var out strings.Builder
	deadline := time.After(4 * time.Second)
	for !strings.Contains(out.String(), "CREWBASE_PTY_OK") {
		select {
		case ev := <-ch:
			if ev.Kind == "chunk" {
				out.Write(ev.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PTY output; got %q", out.String())
		}
	}

	// Re-attaching reuses the running PTY and returns the replay buffer
	st2, replay2, _, unsub2, err := svc.AttachOrStart("nova", cwd, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub2()
	if !st2.Running || st2.PID != st.PID || !strings.Contains(string(replay2), "CREWBASE_PTY_OK") {
		t.Fatalf("expected reused PTY with replay buffer, got st=%+v replay=%q", st2, string(replay2))
	}

	svc.Stop("nova")
}

func TestTerminalWSOriginCheck(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	const tok = "term-ws-origin-test-token"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": tok}}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(nil)
	t.Cleanup(svc.CloseAll)
	if err := h.Root().Provide(ServiceKey, svc); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	wsURL := "ws://" + gw.Addr() + "/ws/terminal?agent=nova&token=" + tok
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// Malicious third-party web Origin must be rejected with 403.
	if c, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://evil.example"}},
	}); err == nil {
		c.CloseNow()
		t.Fatal("malicious third-party origin was accepted on /ws/terminal")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("malicious origin on /ws/terminal: resp=%v err=%v, want 403", resp, err)
	}

	// Same-origin (or local dev loopback origin) is accepted.
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"http://localhost:5173"}},
	})
	if err != nil {
		t.Fatalf("loopback origin rejected on /ws/terminal: %v", err)
	}
	conn.Close(websocket.StatusNormalClosure, "")
}

// B-29: REST terminal endpoints and /ws/terminal must return 404 when the
// requested agent ID does not exist in agent.Registry (never falling back to $HOME).
func TestTerminalUnknownAgentReturns404(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	const tok = "term-404-token"
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": tok}},
		{Plugin, nil},
		{APIPlugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	for _, ep := range []string{"start", "input", "resize", "stop"} {
		req := httptest.NewRequest(http.MethodPost, "/api/agents/does-not-exist/terminal/"+ep, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST /terminal/%s for missing agent = %d, want 404", ep, rec.Code)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	wsURL := "ws://" + gw.Addr() + "/ws/terminal?agent=does-not-exist&token=" + tok
	if c, resp, err := websocket.Dial(ctx, wsURL, nil); err == nil {
		c.CloseNow()
		t.Fatal("expected /ws/terminal to reject missing agent")
	} else if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/ws/terminal missing agent: resp=%v err=%v, want 404", resp, err)
	}
}
