package agentdocs

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Another program (Nacos uses 8848 too) listening on every address takes
// the docs port while the docs server is not up yet; the docs server then
// binds 127.0.0.1 on the same port. The start check must not stay on a
// kept-alive connection to the other program.
func TestWaitUpIsNotFooledByAnotherServerOnThePort(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS lets a program bind 127.0.0.1 next to one listening on every address")
	}
	other, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := other.Addr().(*net.TCPAddr).Port
	go http.Serve(other, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	t.Cleanup(func() { other.Close() })

	// the docs server comes up a moment later, on 127.0.0.1 only
	go func() {
		time.Sleep(400 * time.Millisecond)
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Errorf("bind next to the other server: %v", err)
			return
		}
		t.Cleanup(func() { l.Close() })
		http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"signup":false,"oauth":[]}`))
		}))
	}()
	if err := waitUp(context.Background(), localURL(port), 5*time.Second); err != nil {
		t.Fatalf("waitUp: %v", err)
	}
}

// A port another program listens on (any address) is not offered.
func TestFreePortSkipsAPortTakenOnEveryAddress(t *testing.T) {
	other, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken := other.Addr().(*net.TCPAddr).Port
	got, err := freePort(taken)
	if err != nil {
		t.Fatal(err)
	}
	if got == taken {
		t.Fatalf("freePort gave %d, which another program listens on", taken)
	}
}

// A managed server whose port another program also listens on moves to a
// free one, and the connection (so every agent's MCP server) follows.
func TestMovePortOffASharedPort(t *testing.T) {
	other, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken := other.Addr().(*net.TCPAddr).Port
	m := &Managed{Version: "v0.3.1", Port: taken}
	s := &Service{dir: t.TempDir()}
	s.st.Managed = m
	s.st.Settings.URL = localURL(taken)
	got := s.movePort(m.Port)
	if got == taken || !portFree(got) {
		t.Fatalf("port: %d (was %d)", got, taken)
	}
	if s.st.Settings.URL != localURL(got) {
		t.Fatalf("url: %s", s.st.Settings.URL)
	}
	// a port nobody else uses stays
	free := got
	if after := s.movePort(free); after != free {
		t.Fatalf("moved off a free port: %d → %d", free, after)
	}
}

// B-23: Local() value-copies *Managed safely under concurrent updates,
// disposeListeners prevents listener revival, and /api/agentdocs/embed
// requires LocalOwner().
func TestAgentDocsManagedRaceDisposeAndEmbedLocalOwner(t *testing.T) {
	s := &Service{dir: t.TempDir()}
	s.st.Managed = &Managed{Version: "v0.3.1", Port: 18848, Email: "a@b.c"}
	s.st.Settings = Settings{URL: "http://127.0.0.1:18848", Wake: true}
	s.st.Identities = map[string]Identity{"a1": {Agent: "a1", ID: "id1", Name: "A1"}}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = s.Local()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 50 {
			s.mu.Lock()
			s.st.Managed.Port = 18848 + (i % 3)
			s.mu.Unlock()
		}
	}()
	wg.Wait()

	// After disposeListeners, restartListeners must not spawn new listeners.
	s.disposeListeners()
	s.restartListeners()
	s.mu.Lock()
	cancelAfterDispose := s.cancel
	s.mu.Unlock()
	if cancelAfterDispose != nil {
		t.Fatal("restartListeners revived listeners after disposeListeners")
	}

	// /api/agentdocs/embed must reject paired desktop devices (!LocalOwner).
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "owner-tok"}}); err != nil {
		t.Fatal(err)
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	gw.AddVerifier(h.Root(), func(tok string) (string, string, bool) {
		if tok == "paired-admin-tok" {
			return "desktop", "dev-admin-1", true
		}
		return "", "", false
	})
	if err := h.Root().Provide(ServiceKey, s); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agentdocs/embed", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer paired-admin-tok")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("paired desktop admin POST /api/agentdocs/embed = %d, want 403", rec.Code)
	}
}
