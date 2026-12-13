//go:build live

package live

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

// Use a dedicated test application: this consumer acknowledges and discards
// inbound events. Run this test alone, without a second connection to the app.
func TestFeishuNetworkRecovery(t *testing.T) {
	id, path := os.Getenv("CREWBASE_FEISHU_RECOVERY_APP"), os.Getenv("CREWBASE_FEISHU_RECOVERY_SECRET_FILE")
	if id == "" || path == "" {
		t.Skip("dedicated Feishu test credentials required")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		t.Fatal("use a private credential file")
	}
	secret, err := os.ReadFile(path)
	if err != nil || len(secret) == 0 {
		t.Fatal("cannot read credential file")
	}
	// The SDK copies the default dialer when constructing its WebSocket client.
	// Keep the actual TLS handshake and only interrupt this test's socket.
	sockets := make(chan net.Conn, 8)
	old := websocket.DefaultDialer
	d := *old
	d.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, addr)
		if err == nil {
			select {
			case sockets <- conn:
			case <-ctx.Done():
				conn.Close()
				return nil, ctx.Err()
			}
		}
		return conn, err
	}
	websocket.DefaultDialer = &d
	t.Cleanup(func() { websocket.DefaultDialer = old })
	e := imtest.New(t)
	if err = e.Creds.Set("mem:recovery", strings.TrimSpace(string(secret))); err != nil {
		t.Fatal("credential unavailable")
	}
	cfg := feishu.Config{AppID: id, Config: im.Config{BriefOnly: true, BotTokenRef: "mem:recovery"}}
	g, err := im.Start(e.Host.Root(), "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) { return feishu.New(g, cfg), nil })
	if err != nil {
		t.Fatal("start failed")
	}
	connected := func(since time.Time) net.Conn {
		t.Helper()
		deadline := time.After(120 * time.Second)
		var socket net.Conn
		for {
			select {
			case socket = <-sockets:
			case <-time.After(100 * time.Millisecond):
				status := g.Status()
				if socket != nil && status.Connected && status.Since.After(since) {
					return socket
				}
			case <-deadline:
				t.Fatal("timed out waiting for Feishu")
			}
		}
	}
	first := connected(time.Time{})
	started := time.Now()
	if err := first.Close(); err != nil {
		t.Fatal("cannot interrupt test socket")
	}
	if connected(started) == first {
		t.Fatal("expected a new connection")
	}
	t.Logf("new Feishu socket connected after %s", time.Since(started).Round(time.Millisecond))
}
