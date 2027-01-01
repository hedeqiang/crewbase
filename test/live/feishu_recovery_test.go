//go:build live

package live

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	ws "github.com/larksuite/oapi-sdk-go/v3/ws"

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

	// Relay the Feishu WS bootstrap and socket through a local coder/websocket
	// proxy so the real upstream TLS connection stays intact while the test can
	// drop individual sockets without mutating global dialer state.
	upstreamBase, _ := url.Parse(lark.FeishuBaseUrl)
	reverseProxy := httputil.NewSingleHostReverseProxy(upstreamBase)
	var mu sync.Mutex
	var upstreamWSURL string
	conns := make(chan *websocket.Conn, 8)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case ws.GenEndpointUri:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			req, err := http.NewRequestWithContext(r.Context(), r.Method, lark.FeishuBaseUrl+ws.GenEndpointUri, bytes.NewReader(body))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			req.Header = r.Header.Clone()
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			var ep ws.EndpointResp
			if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &ep) == nil && ep.Data != nil && ep.Data.Url != "" {
				mu.Lock()
				upstreamWSURL = ep.Data.Url
				mu.Unlock()
				if u, err := url.Parse(ep.Data.Url); err == nil {
					ep.Data.Url = "ws://" + r.Host + "/ws-proxy?" + u.RawQuery
					if rewritten, err := json.Marshal(&ep); err == nil {
						raw = rewritten
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(raw)
		case "/ws-proxy":
			mu.Lock()
			target := upstreamWSURL
			mu.Unlock()
			up, _, err := websocket.Dial(r.Context(), target, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			down, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				up.CloseNow()
				return
			}
			select {
			case conns <- down:
			case <-r.Context().Done():
				down.CloseNow()
				up.CloseNow()
				return
			}
			pipeCtx, cancelPipe := context.WithCancel(t.Context())
			defer cancelPipe()
			var wg sync.WaitGroup
			pipe := func(dst, src *websocket.Conn) {
				defer cancelPipe()
				for {
					typ, data, err := src.Read(pipeCtx)
					if err != nil {
						dst.CloseNow()
						return
					}
					if err := dst.Write(pipeCtx, typ, data); err != nil {
						src.CloseNow()
						return
					}
				}
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				pipe(up, down)
			}()
			pipe(down, up)
			wg.Wait()
		default:
			reverseProxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(proxySrv.Close)

	e := imtest.New(t)
	if err = e.Creds.Set("mem:recovery", strings.TrimSpace(string(secret))); err != nil {
		t.Fatal("credential unavailable")
	}
	cfg := feishu.Config{AppID: id, Domain: proxySrv.URL, Config: im.Config{BriefOnly: true, BotTokenRef: "mem:recovery"}}
	g, err := im.Start(e.Host.Root(), "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) { return feishu.New(g, cfg), nil })
	if err != nil {
		t.Fatal("start failed")
	}
	connected := func(since time.Time) *websocket.Conn {
		t.Helper()
		deadline := time.After(120 * time.Second)
		var socket *websocket.Conn
		for {
			select {
			case socket = <-conns:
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
	if err := first.CloseNow(); err != nil {
		t.Fatal("cannot interrupt test socket")
	}
	if connected(started) == first {
		t.Fatal("expected a new connection")
	}
	t.Logf("new Feishu socket connected after %s", time.Since(started).Round(time.Millisecond))
}
