package relay_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hedeqiang/crewbase/features/devices"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/relay"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestHandshakeAndTamper(t *testing.T) {
	id, _ := relay.NewIdentity()
	d, hello, _ := relay.NewDial(id.Public())
	reply, hostCh, err := id.Accept(hello)
	if err != nil {
		t.Fatal(err)
	}
	devCh, err := d.Finish(reply)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		f := devCh.Seal([]byte("ping"))
		if p, err := hostCh.Open(f); err != nil || string(p) != "ping" {
			t.Fatal(p, err)
		}
		g := hostCh.Seal([]byte("pong"))
		if p, err := devCh.Open(g); err != nil || string(p) != "pong" {
			t.Fatal(p, err)
		}
	}
	// a flipped bit, a replay and a reflected frame all fail
	f := devCh.Seal([]byte("x"))
	f[len(f)-1] ^= 1
	if _, err := hostCh.Open(f); err == nil {
		t.Fatal("tampered frame accepted")
	}
	// pinning: a different host key cannot finish the handshake usefully
	other, _ := relay.NewIdentity()
	d2, hello2, _ := relay.NewDial(id.Public())
	reply2, evilCh, _ := other.Accept(hello2) // a relay pretending to be the host
	ch2, err := d2.Finish(reply2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evilCh.Open(ch2.Seal([]byte("secret"))); err == nil {
		t.Fatal("an impostor without the host key read the device's frame")
	}
	// host auth signatures
	chal := make([]byte, 32)
	rand.Read(chal)
	sig, _ := id.Sign(chal)
	if !relay.VerifyHost(id.Public(), chal, sig) || relay.VerifyHost(other.Public(), chal, sig) {
		t.Fatal("host signature check")
	}
}

const deskTok = "desktop-token-relay-test-xxxxxxxxxxxxxxx"

// End to end: host behind a relay, a device pairs and calls the API
// through the tunnel, then is revoked.
func TestRelayEndToEnd(t *testing.T) {
	srv := httptest.NewServer(relay.NewServer(relay.ServerConfig{}).Handler())
	defer srv.Close()

	h := kernel.NewHost(nil)
	defer h.Close()
	var gwAddr string
	gateway.Listening.Listen(h.Root(), func(a string) { gwAddr = a })
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": deskTok}},
		{devices.Plugin, map[string]any{"dir": root}},
		{relay.Plugin, map[string]any{"dir": root, "url": srv.URL}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	g.Handle(h.Root(), gateway.Route{Method: "POST", Path: "/api/echo", Devices: []string{"mobile"}, Handle: func(_ context.Context, r *gateway.Request) (any, error) {
		var b map[string]any
		r.Decode(&b)
		return map[string]any{"got": b, "device": r.Device, "id": r.DeviceID}, nil
	}})
	ds := kernel.Use[*devices.Service](h.Root(), devices.ServiceKey)

	// wait for the link
	var st struct {
		Configured bool         `json:"configured"`
		Status     relay.Status `json:"status"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, _ := http.NewRequest("GET", "http://"+gwAddr+"/api/relay", nil)
		req.Header.Set("Authorization", "Bearer "+deskTok)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			json.NewDecoder(resp.Body).Decode(&st)
			resp.Body.Close()
		}
		if st.Status.Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay link not up: %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// pairing link carries host id and key in the fragment
	p, _ := ds.StartPairing("")
	req, _ := http.NewRequest("POST", "http://"+gwAddr+"/api/relay/pair-link", strings.NewReader(`{"code":"`+p.Code+`"}`))
	req.Header.Set("Authorization", "Bearer "+deskTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var link map[string]string
	json.NewDecoder(resp.Body).Decode(&link)
	resp.Body.Close()
	if !strings.HasPrefix(link["url"], srv.URL+"/#/pair?host="+st.Status.HostID+"&key=") {
		t.Fatalf("pair link %q", link["url"])
	}
	key := link["url"][strings.Index(link["url"], "key=")+4:]
	key = key[:strings.Index(key, "&")]
	pub, _ := relayKey(key)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := relay.Connect(ctx, srv.URL, st.Status.HostID, pub)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	// redeem through the tunnel (no token yet)
	body, _ := json.Marshal(map[string]string{"code": p.Code, "name": "手机"})
	r, err := cl.Do(ctx, "POST", "/api/pair", map[string]string{"Content-Type": "application/json"}, body)
	if err != nil || r.Status != 200 {
		t.Fatal(r.Status, string(r.Body), err)
	}
	var paired devices.Paired
	json.Unmarshal(r.Body, &paired)
	if paired.Device.Via != "relay" {
		t.Fatalf("via %q", paired.Device.Via)
	}
	auth := map[string]string{"Authorization": "Bearer " + paired.Token, "Content-Type": "application/json"}
	r, err = cl.Do(ctx, "POST", "/api/echo", auth, []byte(`{"hi":"那边"}`))
	if err != nil || r.Status != 200 || !bytes.Contains(r.Body, []byte(`"hi":"那边"`)) || !bytes.Contains(r.Body, []byte(`"device":"mobile"`)) {
		t.Fatal(r.Status, string(r.Body), err)
	}
	// a large body survives chunking
	big := bytes.Repeat([]byte("x"), 3<<20)
	bb, _ := json.Marshal(map[string]string{"blob": string(big)})
	r, err = cl.Do(ctx, "POST", "/api/echo", auth, bb)
	if err != nil || r.Status != 200 || len(r.Body) < 3<<20 {
		t.Fatal(r.Status, len(r.Body), err)
	}
	// only /api/ paths are tunnelled; desktop routes stay closed to mobile
	if r, _ := cl.Do(ctx, "GET", "/etc/passwd", auth, nil); r.Status != 404 {
		t.Fatalf("non-api path: %d", r.Status)
	}
	if r, _ := cl.Do(ctx, "GET", "/api/devices", auth, nil); r.Status != 403 {
		t.Fatalf("mobile listed devices through the relay: %d", r.Status)
	}
	// revoke: the token stops working
	ds.Revoke(paired.Device.ID)
	if r, _ := cl.Do(ctx, "POST", "/api/echo", auth, []byte(`{}`)); r.Status != 401 {
		t.Fatalf("revoked device still served: %d", r.Status)
	}
}

// The relay refuses a host that cannot sign for its id, and a device that
// sends garbage is disconnected.
func TestRelayRefusesImpostorsAndGarbage(t *testing.T) {
	rs := relay.NewServer(relay.ServerConfig{})
	srv := httptest.NewServer(rs.Handler())
	defer srv.Close()
	id, _ := relay.NewIdentity()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/host?pub="+id.PublicB64(), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Read(ctx) // challenge
	c.Write(ctx, websocket.MessageText, []byte(`{"sig":"AAAA"}`))
	_, b, _ := c.Read(ctx)
	if !strings.Contains(string(b), "failed") || rs.Online(id.HostID()) {
		t.Fatalf("impostor accepted: %s", b)
	}
	c.CloseNow()

	// a real host; a device sends a bad hello and gets dropped
	h, _ := relay.NewHost(id, srv.URL, http.NotFoundHandler(), nil)
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	go h.Run(hctx)
	for !rs.Online(id.HostID()) {
		time.Sleep(20 * time.Millisecond)
	}
	d, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/client?host="+id.HostID(), nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Write(ctx, websocket.MessageBinary, []byte("not a hello"))
	if _, _, err := d.Read(ctx); err == nil {
		t.Fatal("garbage hello kept the connection open")
	}
	// unknown host
	d2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/client?host=nope", nil)
	if err == nil {
		if _, _, err := d2.Read(ctx); err == nil {
			t.Fatal("client to an offline host stayed open")
		}
	}
}

func relayKey(b64 string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(b64)
}

func TestRelayServerCloseTerminatesActiveLinks(t *testing.T) {
	rs := relay.NewServer(relay.ServerConfig{})
	srv := httptest.NewServer(rs.Handler())
	defer srv.Close()

	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, err := relay.NewHost(id, srv.URL, http.NotFoundHandler(), nil)
	if err != nil {
		t.Fatal(err)
	}
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	go h.Run(hctx)

	deadline := time.Now().Add(3 * time.Second)
	for !rs.Online(id.HostID()) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !rs.Online(id.HostID()) {
		t.Fatal("host did not come online")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := relay.Connect(ctx, srv.URL, id.HostID(), id.Public())
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	defer cl.Close()

	// Closing the relay server must actively drop active host and client connections
	// and reject new ones.
	if err := rs.Close(); err != nil {
		t.Fatal(err)
	}
	// Idempotent second Close.
	if err := rs.Close(); err != nil {
		t.Fatal(err)
	}
	if rs.Online(id.HostID()) {
		t.Fatal("host still marked online after Server.Close()")
	}

	// Client call must fail promptly after server close.
	cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer ccancel()
	if _, err := cl.Do(cctx, "GET", "/api/health", nil, nil); err == nil {
		t.Fatal("client request succeeded after relay Server.Close()")
	}

	// New connections are refused with 503.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/client?host=" + id.HostID()
	if c, resp, err := websocket.Dial(cctx, wsURL, nil); err == nil {
		c.CloseNow()
		t.Fatal("new client connection accepted after Server.Close()")
	} else if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("new client after Close: resp=%v err=%v, want 503", resp, err)
	}
}

func TestRelayServerCloseDoesNotBlockOnStalledPeers(t *testing.T) {
	rs := relay.NewServer(relay.ServerConfig{})
	srv := httptest.NewServer(rs.Handler())
	defer srv.Close()

	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Authenticate a raw host WebSocket and then stop reading so the host peer is stalled.
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	hostWS, _, err := websocket.Dial(ctx, wsBase+"/v1/host?pub="+id.PublicB64(), nil)
	if err != nil {
		t.Fatalf("dial host: %v", err)
	}
	defer hostWS.CloseNow()

	_, rawChal, err := hostWS.Read(ctx)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	var chal struct {
		Challenge []byte `json:"challenge"`
	}
	if err := json.Unmarshal(rawChal, &chal); err != nil || len(chal.Challenge) == 0 {
		t.Fatalf("bad challenge %q: %v", string(rawChal), err)
	}
	sig, err := id.Sign(chal.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	ans, _ := json.Marshal(map[string]any{"sig": sig})
	if err := hostWS.Write(ctx, websocket.MessageText, ans); err != nil {
		t.Fatalf("write auth answer: %v", err)
	}
	if _, _, err := hostWS.Read(ctx); err != nil {
		t.Fatalf("read auth ok: %v", err)
	}
	if !rs.Online(id.HostID()) {
		t.Fatal("stalled host not marked online")
	}

	// Attach multiple client WebSockets that also never read or answer close frames.
	clients := make([]*websocket.Conn, 0, 3)
	for range 3 {
		c, _, err := websocket.Dial(ctx, wsBase+"/v1/client?host="+id.HostID(), nil)
		if err != nil {
			t.Fatalf("dial stalled client: %v", err)
		}
		defer c.CloseNow()
		clients = append(clients, c)
	}
	// Let serveClient register every client in h.clients before closing.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	if err := rs.Close(); err != nil {
		t.Fatalf("Server.Close() error: %v", err)
	}
	if took := time.Since(start); took >= time.Second {
		t.Fatalf("Server.Close() blocked for %v on stalled peers, want < 1s", took)
	}
	if rs.Online(id.HostID()) {
		t.Fatal("host still online after Close")
	}
}

// B-05 & B-06: Cancelling a webhook or client connection must not tear down
// the host tunnel, and replacing a stalled host connection must not block.
func TestRelayClientOrWebhookCancelDoesNotDropHost(t *testing.T) {
	rs := relay.NewServer(relay.ServerConfig{})
	srv := httptest.NewServer(rs.Handler())
	defer srv.Close()
	defer rs.Close()

	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hookTok := strings.Repeat("a", 48)
	h, err := relay.NewHost(id, srv.URL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	h.SetHooks(func() []string { return []string{hookTok} }, func(ctx context.Context, token string, hdr http.Header, body []byte) int {
		return http.StatusAccepted
	})
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	go h.Run(hctx)
	deadline := time.Now().Add(5 * time.Second)
	for !rs.Online(id.HostID()) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !rs.Online(id.HostID()) {
		t.Fatal("host never came online")
	}
	// Let hook tokens propagate.
	time.Sleep(80 * time.Millisecond)

	// Burst of immediately-cancelled webhook requests must not kill the host tunnel.
	for range 10 {
		rctx, rcancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(rctx, http.MethodPost, srv.URL+"/v1/hooks/"+hookTok, strings.NewReader(`{"x":1}`))
		rcancel()
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}
	// Burst of client connects + abrupt CloseNow must not kill the host tunnel.
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	for range 5 {
		dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, _, err := websocket.Dial(dctx, wsBase+"/v1/client?host="+id.HostID(), nil)
		dcancel()
		if err == nil {
			_ = c.Write(context.Background(), websocket.MessageBinary, []byte("short"))
			c.CloseNow()
		}
	}
	time.Sleep(50 * time.Millisecond)
	if !rs.Online(id.HostID()) {
		t.Fatal("host tunnel dropped after client/webhook cancellations")
	}
	// Verify a healthy webhook still succeeds after the cancellations.
	resp, err := http.Post(srv.URL+"/v1/hooks/"+hookTok, "application/json", strings.NewReader(`{"ok":true}`))
	if err != nil {
		t.Fatalf("healthy webhook failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("healthy webhook status = %d, want 202", resp.StatusCode)
	}
}

func TestRelayHostReplacementDoesNotBlockOnStalledOldHost(t *testing.T) {
	rs := relay.NewServer(relay.ServerConfig{})
	srv := httptest.NewServer(rs.Handler())
	defer srv.Close()
	defer rs.Close()

	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialAuth := func(t *testing.T) *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, wsBase+"/v1/host?pub="+id.PublicB64(), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, rawChal, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var chal struct {
			Challenge []byte `json:"challenge"`
		}
		if err := json.Unmarshal(rawChal, &chal); err != nil {
			t.Fatal(err)
		}
		sig, err := id.Sign(chal.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		ans, _ := json.Marshal(map[string]any{"sig": sig})
		if err := c.Write(ctx, websocket.MessageText, ans); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// First host never reads again (simulating a half-open dead TCP peer).
	stalled := dialAuth(t)
	defer stalled.CloseNow()

	start := time.Now()
	replacement := dialAuth(t)
	defer replacement.CloseNow()
	if took := time.Since(start); took >= time.Second {
		t.Fatalf("host replacement blocked %v on stalled old host, want < 1s", took)
	}
	if !rs.Online(id.HostID()) {
		t.Fatal("replacement host not online")
	}
}
