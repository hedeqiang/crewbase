package gateway

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

// mountGateway is a gateway whose one paired device ("dev_1", token
// "paired") has the tier in *tier, and whose guard hides agent "hidden".
func mountGateway(t *testing.T) (*Gateway, func(string)) {
	t.Helper()
	var mu sync.Mutex
	tier := "desktop"
	g := &Gateway{tokens: map[string]string{"local": "desktop"}, hub: NewHub()}
	v := Verifier(func(tok string) (string, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		if tok != "paired" || tier == "" {
			return "", "", false
		}
		return tier, "dev_1", true
	})
	g.verifiers = []*Verifier{&v}
	g.guard = func(r *Request, route string) error {
		if r.Params["id"] == "hidden" {
			return NotFound()
		}
		if r.HTTP.Method != "GET" && r.Device == "viewer" {
			return &Error{Status: 403, Code: "forbidden"}
		}
		return nil
	}
	return g, func(s string) { mu.Lock(); tier = s; mu.Unlock() }
}

func TestAuthorizeMountAppliesTierAndGuard(t *testing.T) {
	g, setTier := mountGateway(t)
	try := func(tok, agent, method string, devices ...string) int {
		r := httptest.NewRequest("GET", "/ws/x?token="+tok, nil)
		_, err := g.AuthorizeMount(r, "/api/agents/{id}/x", method, map[string]string{"id": agent}, devices...)
		if err == nil {
			return 200
		}
		return err.(*Error).Status
	}
	if got := try("nope", "a", "GET"); got != 401 {
		t.Fatalf("bad token: %d, want 401", got)
	}
	if got := try("paired", "hidden", "GET"); got != 404 {
		t.Fatalf("guarded agent: %d, want 404", got)
	}
	if got := try("paired", "a", "POST"); got != 200 {
		t.Fatalf("desktop device: %d, want 200", got)
	}
	setTier("mobile")
	if got := try("paired", "a", "GET"); got != 403 {
		t.Fatalf("mobile on a desktop-only mount: %d, want 403", got)
	}
	setTier("viewer")
	if got := try("paired", "a", "GET", "mobile"); got != 200 {
		t.Fatalf("viewer reading a mobile mount: %d, want 200", got)
	}
	if got := try("paired", "a", "POST", "mobile"); got != 403 {
		t.Fatalf("viewer writing: %d, want 403", got)
	}
}

func TestHeldMountEndsWhenAccessIsLost(t *testing.T) {
	hold := func(g *Gateway) context.Context {
		r := httptest.NewRequest("GET", "/ws/x?token=paired", nil)
		m, err := g.AuthorizeMount(r, "/api/agents/{id}/x", "POST", map[string]string{"id": "a"})
		if err != nil {
			t.Fatal(err)
		}
		return m.hold(context.Background(), 20*time.Millisecond)
	}
	ended := func(ctx context.Context, within time.Duration) bool {
		select {
		case <-ctx.Done():
			return true
		case <-time.After(within):
			return false
		}
	}

	g, _ := mountGateway(t)
	ctx := hold(g)
	if ended(ctx, 100*time.Millisecond) {
		t.Fatal("held connection ended while access stands")
	}
	g.Kick("dev_1")
	if !ended(ctx, 50*time.Millisecond) {
		t.Fatal("kicked device kept its connection")
	}

	g, setTier := mountGateway(t)
	ctx = hold(g)
	setTier("viewer") // demoted: no longer passes a desktop-only write
	if !ended(ctx, time.Second) {
		t.Fatal("demoted device kept its connection")
	}

	g, setTier = mountGateway(t)
	ctx = hold(g)
	setTier("") // revoked without a kick
	if !ended(ctx, time.Second) {
		t.Fatal("revoked token kept its connection")
	}

	// B-48: local-owner (device == "") held mounts are NOT kicked by Kick("")
	// but ARE cancelled by closeWatchers() during gateway shutdown, and
	// AuthorizeMount emits AuthFailed on invalid tokens.
	g, _ = mountGateway(t)
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	g.host = h
	var authFails int
	AuthFailed.Listen(h.Root(), func(AuthFailure) { authFails++ })
	badReq := httptest.NewRequest("GET", "/ws/x?token=wrong", nil)
	if _, err := g.AuthorizeMount(badReq, "/api/agents/{id}/x", "GET", nil); err == nil {
		t.Fatal("expected 401 for wrong token")
	}
	if authFails != 1 {
		t.Fatalf("AuthFailed count = %d, want 1", authFails)
	}
	localReq := httptest.NewRequest("GET", "/ws/x?token=local", nil)
	lm, err := g.AuthorizeMount(localReq, "/api/agents/{id}/x", "POST", map[string]string{"id": "a"})
	if err != nil {
		t.Fatal(err)
	}
	lctx := lm.hold(context.Background(), time.Minute)
	g.Kick("")
	if ended(lctx, 50*time.Millisecond) {
		t.Fatal("Kick(\"\") must not cancel local-owner mounts")
	}
	g.closeWatchers()
	if !ended(lctx, 100*time.Millisecond) {
		t.Fatal("closeWatchers must cancel local-owner mounts on shutdown")
	}
}

// Desktop-only events (approvals waiting on this computer) reach the local
// token's stream, never a paired device's, whatever its tier.
func TestDesktopEventsOnlyForLocalToken(t *testing.T) {
	g, _ := mountGateway(t)
	got := func(tok string) bool {
		ctx, cancel := context.WithCancel(context.Background())
		r := httptest.NewRequest("GET", "/api/events?token="+tok, nil).WithContext(ctx)
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { g.ServeHTTP(w, r); close(done) }()
		deadline := time.Now().Add(time.Second)
		for len(g.hub.list()) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		g.hub.PublishDesktop("approval", map[string]string{"x": "SECRET"})
		time.Sleep(50 * time.Millisecond)
		cancel()
		<-done
		return containsSecret(w.Body.String())
	}
	if !got("local") {
		t.Fatal("local token missed a desktop-only event")
	}
	if got("paired") {
		t.Fatal("paired desktop-tier device received a desktop-only event")
	}
}

func containsSecret(s string) bool {
	for i := 0; i+6 <= len(s); i++ {
		if s[i:i+6] == "SECRET" {
			return true
		}
	}
	return false
}
