package providers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/providers"
	"github.com/hedeqiang/crewbase/kernel"
)

// Time limits written in providers.json reach the adapter (a stalled
// stream fails over as ErrUnavailable within idleTimeout) and survive an
// edit made in Settings.
func TestStoredTimeoutsReachAdapter(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"m1","object":"model"}]}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(": hello\n\n"))
		w.(http.Flusher).Flush()
		select { // headers sent, then silence
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	dir := t.TempDir()
	stored := `[{"id":"slow","name":"Slow","api":"openai","baseURL":"` + srv.URL + `","models":["m1"],"idleTimeout":"300ms","created":"2026-01-01T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	h.Load(llm.Plugin, kernel.LoadOptions{})
	h.Load(credentials.Plugin, kernel.LoadOptions{})
	mb := credentials.NewMemory()
	cs := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	cs.SetBackend("vault", mb)
	cs.SetBackend("keychain", mb)
	if _, err := h.Load(providers.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": dir}}); err != nil {
		t.Fatal(err)
	}
	s := kernel.Use[*providers.Service](h.Root(), providers.ServiceKey)
	reg := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)

	a, ok := reg.Get("slow")
	if !ok {
		t.Fatal("provider not registered")
	}
	start := time.Now()
	_, err := a.Stream(context.Background(), llm.Request{Model: "m1", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "ping")}}, func(llm.Chunk) error { return nil })
	var le *llm.Error
	if !errors.As(err, &le) || le.Kind != llm.ErrUnavailable {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("stall detected after %v; the stored 300ms idleTimeout was not applied", d)
	}

	if _, err := s.Update("slow", providers.Patch{Name: ptr("Slow 2")}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"idleTimeout": "300ms"`) && !strings.Contains(string(b), `"idleTimeout":"300ms"`) {
		t.Fatalf("idleTimeout lost on update:\n%s", b)
	}
}
