package memory_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestSemanticConfigPersistenceAndValidation(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, true)

	cfg := e.mem.SemanticConfig()
	if !cfg.Enabled || cfg.Alpha != 0.5 || !cfg.AutoIndex {
		t.Fatalf("defaults = %+v", cfg)
	}

	for _, endpoint := range []string{"http://example.org/v1", "http://localhost.example.org/v1", "http://127.0.0.1@example.org/v1"} {
		if _, err := e.mem.SetSemanticConfig(memory.SemanticConfig{Endpoint: endpoint}, ""); err == nil {
			t.Fatalf("accepted non-local http endpoint %q", endpoint)
		}
	}

	// Valid config saves atomically to <root>/semantic.json
	changed, err := e.mem.SetSemanticConfig(memory.SemanticConfig{
		Enabled:   true,
		Model:     "local",
		Alpha:     0.65,
		AutoIndex: true,
		Endpoint:  "http://127.0.0.1:11434/v1",
	}, "")
	if err != nil || !changed {
		t.Fatalf("save: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(root, "semantic.json")); err != nil {
		t.Fatalf("semantic.json not created: %v", err)
	}
	e.h.Close()

	// Reloads cleanly across restarts
	e2 := newEnv(t, root, true)
	got := e2.mem.SemanticConfig()
	if got.Model != "local" || got.Alpha != 0.65 || got.Endpoint != "http://127.0.0.1:11434/v1" {
		t.Fatalf("reloaded = %+v", got)
	}
}

func TestSemanticPanelRoutesAndTeamAccess(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, true)
	if _, err := e.h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "desktop-tok"}}); err != nil {
		t.Fatal(err)
	}
	gw := kernel.Use[*gateway.Gateway](e.h.Root(), gateway.ServiceKey)
	gw.AddToken("mobile-tok", "mobile")
	if _, err := e.h.Load(teams.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": root}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Load(memory.PanelAPIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	a, err := e.agents.Create(agent.Spec{Name: "Aria"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Add(a.ID(), "production deployment happens every Tuesday"); err != nil {
		t.Fatal(err)
	}

	req := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		r := httptest.NewRequest(method, path, rd)
		r.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		return rec
	}

	// GET /api/memories/search
	rec := req("GET", "/api/memories/search?q=production+deploying&mode=hybrid", "desktop-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status %d: %s", rec.Code, rec.Body.String())
	}
	var sr struct {
		Hits []memory.HybridHit `json:"hits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sr); err != nil || len(sr.Hits) == 0 {
		t.Fatalf("search resp: %s", rec.Body.String())
	}

	// GET /api/memory/semantic
	rec = req("GET", "/api/memory/semantic", "desktop-tok", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "local/hash-256") {
		t.Fatalf("GET semantic: %d %s", rec.Code, rec.Body.String())
	}

	// PUT /api/memory/semantic (mobile must be forbidden: desktop only!)
	rec = req("PUT", "/api/memory/semantic", "mobile-tok", map[string]any{"alpha": 0.7})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mobile PUT semantic should be 403, got %d", rec.Code)
	}

	// PUT /api/memory/semantic (desktop allowed)
	rec = req("PUT", "/api/memory/semantic", "desktop-tok", map[string]any{"alpha": 0.7, "model": "local"})
	if rec.Code != http.StatusOK || e.mem.SemanticConfig().Alpha != 0.7 {
		t.Fatalf("PUT semantic: %d %s", rec.Code, rec.Body.String())
	}

	// POST /api/memory/semantic/test (desktop only)
	rec = req("POST", "/api/memory/semantic/test", "desktop-tok", map[string]any{"model": "local"})
	if rec.Code != http.StatusOK {
		t.Fatalf("test semantic: %d %s", rec.Code, rec.Body.String())
	}
	var tr memory.SemanticTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil || !tr.OK || tr.Dim != 256 {
		t.Fatalf("test result: %+v", tr)
	}

	// POST /api/memory/semantic/reindex (desktop only)
	rec = req("POST", "/api/memory/semantic/reindex", "desktop-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reindex: %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status := e.mem.SemanticStatus(t.Context())
		if !status.Reindexing {
			if status.ReindexFailed || status.ByModel["local/hash-256"] != 1 {
				t.Fatalf("reindex failed: %+v", status)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reindex did not complete")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
