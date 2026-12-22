package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/hedeqiang/crewbase/features/devices"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/relay"
	"github.com/hedeqiang/crewbase/kernel"
)

type memSecrets struct {
	mu      sync.Mutex
	data    map[string][]byte
	failErr error
}

func (m *memSecrets) Set(k string, v []byte) error {
	if m.failErr != nil {
		return m.failErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	m.data[k] = cp
	return nil
}

func (m *memSecrets) Get(k string) ([]byte, error) {
	if m.failErr != nil {
		return nil, m.failErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[k]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (m *memSecrets) Delete(k string) error {
	if m.failErr != nil {
		return m.failErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, k)
	return nil
}

func TestConnectionLabel(t *testing.T) {
	for _, tc := range []struct{ mode, address, want string }{
		{"lan", "https://desk.example.ts.net:8443", "Tailscale"},
		{"relay", "https://relay.example.ts.net", "端到端加密中继"},
		{"lan", "https://desk.example.ts.net.example.com", "HTTPS 直连"},
		{"lan", "http://192.168.1.10:7788", "局域网直连"},
	} {
		if got := connectionLabel(HostProfile{Mode: tc.mode, URL: tc.address}); got != tc.want {
			t.Errorf("connection label for %s = %q, want %q", tc.address, got, tc.want)
		}
	}
}

func TestParsePairInput(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantMode string
		wantURL  string
		wantCode string
		wantTok  string
		wantHost string
		wantErr  bool
	}{
		{
			name:     "LAN QR fragment",
			raw:      "http://192.168.1.10:7788/#/pair?code=ABCD1234",
			wantMode: "lan",
			wantURL:  "http://192.168.1.10:7788",
			wantCode: "ABCD1234",
		},
		{
			name:     "Tailscale Serve QR with alternate HTTPS port",
			raw:      "https://desk.example.ts.net:8443/#/pair?code=ABCD-2345",
			wantMode: "lan",
			wantURL:  "https://desk.example.ts.net:8443",
			wantCode: "ABCD-2345",
		},
		{
			name:     "Relay QR fragment",
			raw:      "https://relay.crewbase.app/#/pair?host=host-1&key=PUBKEY123&code=WXYZ9999",
			wantMode: "relay",
			wantURL:  "https://relay.crewbase.app",
			wantHost: "host-1",
			wantCode: "WXYZ9999",
		},
		{
			name:     "Deep link LAN",
			raw:      "crewbase://pair?url=http%3A%2F%2F10.0.0.5%3A7788&code=QWER1111&name=OfficeMac",
			wantMode: "lan",
			wantURL:  "http://10.0.0.5:7788",
			wantCode: "QWER1111",
		},
		{
			name:     "Deep link Relay",
			raw:      "crewbase://pair?relay=https%3A%2F%2Frelay.crewbase.app&host=H9&key=K9&code=ZXCV2222",
			wantMode: "relay",
			wantURL:  "https://relay.crewbase.app",
			wantHost: "H9",
			wantCode: "ZXCV2222",
		},
		{
			name:     "Direct token link",
			raw:      "http://192.168.1.22:7788/?token=tok_secret_123",
			wantMode: "lan",
			wantURL:  "http://192.168.1.22:7788",
			wantTok:  "tok_secret_123",
		},
		{
			name:     "Bare host port",
			raw:      "192.168.1.22:7788/?token=tok_abc",
			wantMode: "lan",
			wantURL:  "http://192.168.1.22:7788",
			wantTok:  "tok_abc",
		},
		{
			name:    "Missing code and token",
			raw:     "http://192.168.1.22:7788/",
			wantErr: true,
		},
		{
			name:    "Empty",
			raw:     "   ",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePairInput(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %+v", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Mode != tc.wantMode || got.BaseURL != tc.wantURL || got.Code != tc.wantCode || got.Token != tc.wantTok || got.HostID != tc.wantHost {
				t.Fatalf("got %+v, want mode=%s url=%s code=%s tok=%s host=%s", got, tc.wantMode, tc.wantURL, tc.wantCode, tc.wantTok, tc.wantHost)
			}
		})
	}
}

func TestPairedHostsView(t *testing.T) {
	one, two := HostProfile{ID: "a", Name: "Office"}, HostProfile{ID: "b", Name: "Home"}
	hosts := ui.NewSignalFunc([]HostProfile{one, two}, slices.Equal)
	active := ui.NewSignal("a")
	var switched, removed string
	tt := ui.NewTester(func() {
		ui.Column().Style(mFill).Children(func() {
			pairedHostsView(hosts, active, func(id string) { switched = id }, func(id string) { removed = id })
		})
	}, 420, 680)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("切换"); err != nil || switched != "b" {
		t.Fatalf("switch to second host: id=%q err=%v", switched, err)
	}
	two.Name = "Renamed"
	hosts.Set([]HostProfile{two, one})
	active.Set("b")
	tt.Frame()
	if _, ok := tt.Find("Renamed"); !ok {
		t.Fatal("renamed host did not update")
	}
	if err := tt.Click("切换"); err != nil || switched != "a" {
		t.Fatalf("switch after reorder: id=%q err=%v", switched, err)
	}
	hosts.Set([]HostProfile{two})
	tt.Frame()
	if err := tt.Click("移除"); err != nil || removed != "b" {
		t.Fatalf("remove after reorder: id=%q err=%v", removed, err)
	}
	hosts.Set(nil)
	tt.Frame()
	if _, ok := tt.Find("已配对主机"); ok {
		t.Fatal("empty card still visible")
	}
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Fatalf("untracked reads: %v", reads)
	}
}

func TestHostStoreLifecycleAndFallback(t *testing.T) {
	dir := t.TempDir()
	sec := &memSecrets{}

	st, err := newHostStore(dir, sec)
	if err != nil {
		t.Fatal(err)
	}
	h1, err := st.Upsert(HostProfile{Name: "Office Mac", Mode: "lan", URL: "http://192.168.1.10:7788/"}, "tok-office")
	if err != nil {
		t.Fatal(err)
	}
	if h1.URL != "http://192.168.1.10:7788" {
		t.Fatalf("expected trailing slash trimmed, got %q", h1.URL)
	}
	if got := st.Token(h1.ID); got != "tok-office" {
		t.Fatalf("expected keychain token tok-office, got %q", got)
	}

	// Deduplicating the same endpoint updates in place and preserves ID
	h1dup, err := st.Upsert(HostProfile{Name: "Office Mac Pro", Mode: "lan", URL: "http://192.168.1.10:7788"}, "tok-office-2")
	if err != nil {
		t.Fatal(err)
	}
	if h1dup.ID != h1.ID {
		t.Fatalf("expected deduplication to keep ID %s, got %s", h1.ID, h1dup.ID)
	}
	if len(st.List()) != 1 {
		t.Fatalf("expected 1 host after dedup, got %d", len(st.List()))
	}

	h2, err := st.Upsert(HostProfile{Name: "Home Relay", Mode: "relay", URL: "https://relay.example.com", HostID: "hid1", HostKey: "hkey1"}, "tok-home")
	if err != nil {
		t.Fatal(err)
	}
	if cur, ok := st.Active(); !ok || cur.ID != h2.ID {
		t.Fatalf("expected newest host %s active, got %+v", h2.ID, cur)
	}
	if err := st.SetBiometricLock(true); err != nil {
		t.Fatal(err)
	}

	// Reload from disk with same keychain backend
	st2, err := newHostStore(dir, sec)
	if err != nil {
		t.Fatal(err)
	}
	if !st2.BiometricLock() || len(st2.List()) != 2 {
		t.Fatalf("reload mismatch: bio=%v count=%d", st2.BiometricLock(), len(st2.List()))
	}
	if _, ok := st2.SetActive(h1.ID); !ok {
		t.Fatal("SetActive failed")
	}
	if err := st2.Remove(h1.ID); err != nil {
		t.Fatal(err)
	}
	if st2.Token(h1.ID) != "" {
		t.Fatal("expected deleted host token wiped from keychain")
	}
	if cur, ok := st2.Active(); !ok || cur.ID != h2.ID {
		t.Fatalf("expected active fallback to remaining host %s, got %+v", h2.ID, cur)
	}

	// Fallback token storage when Keychain is unsupported (e.g. unsigned simulator)
	fbDir := t.TempDir()
	fbSec := &memSecrets{failErr: errors.ErrUnsupported}
	stFB, err := newHostStore(fbDir, fbSec)
	if err != nil {
		t.Fatal(err)
	}
	hf, err := stFB.Upsert(HostProfile{Name: "Sim Host", Mode: "lan", URL: "http://127.0.0.1:7788"}, "tok-fallback")
	if err != nil {
		t.Fatal(err)
	}
	stFBReload, err := newHostStore(fbDir, fbSec)
	if err != nil {
		t.Fatal(err)
	}
	if got := stFBReload.Token(hf.ID); got != "tok-fallback" {
		t.Fatalf("expected fallback token persisted, got %q", got)
	}
}

func TestHostStoreRejectsKeychainFailures(t *testing.T) {
	sec := &memSecrets{failErr: mygo.ErrSecretCanceled}
	st, err := newHostStore(t.TempDir(), sec)
	if err != nil {
		t.Fatal(err)
	}
	host := HostProfile{Name: "Test", URL: "http://127.0.0.1:7788"}
	if _, err := st.Upsert(host, "denied"); !errors.Is(err, mygo.ErrSecretCanceled) {
		t.Fatalf("pairing after cancellation: %v", err)
	}
	if len(st.List()) != 0 {
		t.Fatal("failed pairing left a host behind")
	}
	if _, err := os.Stat(st.tokensPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected fallback after cancellation: %v", err)
	}

	sec.failErr = errors.ErrUnsupported
	paired, err := st.Upsert(host, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{mygo.ErrSecretCanceled, mygo.ErrSecretInvalidated, os.ErrPermission} {
		sec.failErr = failure
		if st.Token(paired.ID) != "" {
			t.Fatalf("used a fallback token after %v", failure)
		}
		if _, err := st.Upsert(host, "denied"); !errors.Is(err, failure) {
			t.Fatalf("expected %v, got %v", failure, err)
		}
	}
	sec.failErr = errors.ErrUnsupported
	if st.Token(paired.ID) != "fallback" {
		t.Fatal("rejected write replaced the previous token")
	}
	sec.failErr = nil
	if _, err := st.Upsert(host, "secure"); err != nil || st.Token(paired.ID) != "secure" {
		t.Fatalf("saving to restored keychain: %v", err)
	}
	if _, err := os.Stat(st.tokensPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale fallback after successful keychain write: %v", err)
	}
}

func TestLocalProxyLANTokenInjectionAndSSE(t *testing.T) {
	const realToken = "real-keychain-bearer-token-999"

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/whoami":
			if r.Header.Get("Authorization") != "Bearer "+realToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tier":"mobile","device":"iPhone"}`))
		case "/api/approvals":
			if r.Header.Get("Authorization") != "Bearer "+realToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"approvals":[{"id":"ap_1","tool":"shell","agent":"nova","reason":"Run deploy"}]}`))
		case "/api/events":
			if r.URL.Query().Get("token") != realToken {
				http.Error(w, "bad query token", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			for i := 1; i <= 2; i++ {
				_, _ = fmt.Fprintf(w, "data: tick-%d\n\n", i)
				if fl != nil {
					fl.Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	st, err := newHostStore(t.TempDir(), &memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	static := fstest.MapFS{
		"index.html":        {Data: []byte("<html>crewbase-spa</html>")},
		"assets/app.min.js": {Data: []byte("console.log('ok')")},
	}
	proxy, err := startLocalProxy(st, static)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	// Before any host is added: /api/whoami returns 503 no_host
	resp, err := http.Get(proxy.Origin() + "/api/whoami")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 with no host, got %d", resp.StatusCode)
	}

	// Static SPA fallback works even with no host
	resp, err = http.Get(proxy.Origin() + "/settings/devices")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "crewbase-spa") {
		t.Fatalf("expected SPA index.html fallback, got %q", string(body))
	}

	// Add host with real token stored in Keychain
	if _, err := st.Upsert(HostProfile{Name: "LAN Test", Mode: "lan", URL: remote.URL}, realToken); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok, _, tier, errMsg := proxy.ProbeActive(ctx)
	if !ok || tier != "mobile" {
		t.Fatalf("ProbeActive failed: ok=%v tier=%q err=%q", ok, tier, errMsg)
	}

	n, title, id, err := proxy.FetchPendingApprovals(ctx)
	if err != nil || n != 1 || id != "ap_1" || title != "Run deploy" {
		t.Fatalf("FetchPendingApprovals mismatch: n=%d title=%q id=%q err=%v", n, title, id, err)
	}

	// Verify SSE sentinel query token is replaced with real Keychain token and flushed
	sseResp, err := http.Get(proxy.Origin() + "/api/events?token=" + proxyTokenSentinel)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 {
		t.Fatalf("SSE status %d", sseResp.StatusCode)
	}
	sc := bufio.NewScanner(sseResp.Body)
	var lines []string
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ") {
			lines = append(lines, sc.Text())
		}
	}
	if len(lines) != 2 || lines[0] != "data: tick-1" || lines[1] != "data: tick-2" {
		t.Fatalf("unexpected SSE lines: %v", lines)
	}
}

func TestLocalProxyE2ERelayPairingAndStreaming(t *testing.T) {
	relaySrv := httptest.NewServer(relay.NewServer(relay.ServerConfig{}).Handler())
	defer relaySrv.Close()

	h := kernel.NewHost(nil)
	defer h.Close()
	var gwAddr string
	gateway.Listening.Listen(h.Root(), func(a string) { gwAddr = a })

	const deskTok = "desktop-tok-mobile-relay-e2e-000000000"
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": deskTok}},
		{devices.Plugin, map[string]any{"dir": root}},
		{relay.Plugin, map[string]any{"dir": root, "url": relaySrv.URL}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatalf("load %s: %v", x.s.Name, err)
		}
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	ds := kernel.Use[*devices.Service](h.Root(), devices.ServiceKey)

	// Wait for relay host registration
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, _ := http.NewRequest("GET", "http://"+gwAddr+"/api/relay", nil)
		req.Header.Set("Authorization", "Bearer "+deskTok)
		var st struct {
			Status relay.Status `json:"status"`
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&st)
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

	p, _ := ds.StartPairing("")
	req, _ := http.NewRequest("POST", "http://"+gwAddr+"/api/relay/pair-link", strings.NewReader(`{"code":"`+p.Code+`"}`))
	req.Header.Set("Authorization", "Bearer "+deskTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var link map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&link)
	resp.Body.Close()
	pairURL := link["url"]
	if pairURL == "" {
		t.Fatalf("relay did not publish pair url: %+v", link)
	}

	parsed, err := ParsePairInput(pairURL)
	if err != nil {
		t.Fatalf("ParsePairInput(%q): %v", pairURL, err)
	}
	if parsed.Mode != "relay" {
		t.Fatalf("expected relay mode, got %+v", parsed)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	prof, tok, err := RedeemPairing(ctx, parsed, "iPhone E2E Test")
	if err != nil {
		t.Fatalf("RedeemPairing via E2E relay failed: %v", err)
	}

	st, err := newHostStore(t.TempDir(), &memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(prof, tok); err != nil {
		t.Fatal(err)
	}
	proxy, err := startLocalProxy(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	// 1. Standard JSON call over E2E encrypted relay tunnel
	ok, _, tier, errMsg := proxy.ProbeActive(ctx)
	if !ok || tier != "mobile" {
		t.Fatalf("Relay ProbeActive failed: ok=%v tier=%q err=%q", ok, tier, errMsg)
	}

	// 2. Real gateway /api/events SSE stream over E2E encrypted relay tunnel via DoStream
	sseCtx, sseCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, "GET", proxy.Origin()+"/api/events?token="+proxyTokenSentinel, nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 {
		b, _ := io.ReadAll(sseResp.Body)
		t.Fatalf("Relay /api/events status=%d body=%q", sseResp.StatusCode, string(b))
	}

	// Publish a live event from the host gateway and verify it arrives streamed over the E2E tunnel
	go func() {
		time.Sleep(80 * time.Millisecond)
		gw.Hub().Publish("mobile.test", map[string]string{"hello": "from-relay-sse"})
	}()

	sc := bufio.NewScanner(sseResp.Body)
	found := false
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "from-relay-sse") {
			found = true
			sseCancel()
			break
		}
	}
	if !found {
		t.Fatalf("did not receive live SSE event over E2E relay tunnel (err=%v)", sc.Err())
	}
}
