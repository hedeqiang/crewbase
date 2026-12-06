package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/kernel"
)

// bilingualNeuralEmbedder simulates a neural embedding model that maps English
// and Chinese paraphrases of the same concept to the same semantic vector.
type bilingualNeuralEmbedder struct {
	id string
}

func (b *bilingualNeuralEmbedder) ID() string   { return b.id }
func (b *bilingualNeuralEmbedder) Kind() string { return "api" }
func (b *bilingualNeuralEmbedder) Models(context.Context) ([]llm.ModelInfo, error) {
	return []llm.ModelInfo{
		{ID: "neural-embed-v1", Provider: b.id, Kind: llm.KindEmbedding, Capabilities: []string{"embedding"}, Enabled: true},
	}, nil
}
func (b *bilingualNeuralEmbedder) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{}, nil
}
func (b *bilingualNeuralEmbedder) Embed(_ context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	vecs := make([][]float32, len(req.Input))
	for i, s := range req.Input {
		l := strings.ToLower(s)
		switch {
		case strings.Contains(l, "revenue") || strings.Contains(l, "营收") || strings.Contains(l, "q3") || strings.Contains(l, "第三季度"):
			vecs[i] = []float32{1, 0, 0, 0}
		case strings.Contains(l, "deploy") || strings.Contains(l, "上线") || strings.Contains(l, "发布"):
			vecs[i] = []float32{0, 1, 0, 0}
		case strings.Contains(l, "coffee") || strings.Contains(l, "咖啡"):
			vecs[i] = []float32{0, 0, 1, 0}
		default:
			vecs[i] = []float32{0, 0, 0, 1}
		}
	}
	return llm.EmbedResponse{Vectors: vecs}, nil
}

func TestSemanticConfigPersistenceAndValidation(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, true)

	cfg := e.mem.SemanticConfig()
	if !cfg.Enabled || cfg.Alpha != 0.5 || !cfg.AutoIndex {
		t.Fatalf("defaults = %+v", cfg)
	}

	// Non-HTTPS non-localhost endpoint must be rejected
	if _, err := e.mem.SetSemanticConfig(memory.SemanticConfig{
		Enabled:  true,
		Model:    "bge-m3",
		Endpoint: "http://evil.example.com/v1",
	}, ""); err == nil {
		t.Fatal("expected http remote endpoint to be rejected")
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

func TestSemanticCrossLingualNeuralHybridSearch(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, true)
	llms := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey)
	if err := llms.Register(e.h.Root(), &bilingualNeuralEmbedder{id: "testemb"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.SetSemanticConfig(memory.SemanticConfig{
		Enabled:   true,
		Model:     "testemb/neural-embed-v1",
		Alpha:     0.5,
		AutoIndex: true,
	}, ""); err != nil {
		t.Fatal(err)
	}

	a, _ := e.agents.Create(agent.Spec{Name: "Luna"})
	if _, err := e.mem.Add(a.ID(), "第三季度营收增长达到百分之二十五"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Add(a.ID(), "客户喜欢美式咖啡"); err != nil {
		t.Fatal(err)
	}
	// Run synchronous vector reindex so neural vectors are immediately present
	if err := e.mem.ReindexVectors(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Zero lexical overlap: English query finds Chinese memory via neural vector!
	hits, err := e.mem.SearchMemory(a.ID(), "Q3 revenue growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || !strings.Contains(hits[0].Snippet, "营收增长") {
		t.Fatalf("cross-lingual SearchMemory = %+v", hits)
	}
	if hits[0].MatchMode != "semantic" || hits[0].Score <= 0 {
		t.Fatalf("expected semantic match metadata: %+v", hits[0])
	}

	// HybridSearch modes: lexical returns 0 for cross-lingual, semantic/hybrid find it
	lexHits, err := e.mem.HybridSearch(context.Background(), memory.SearchRequest{
		Query: "Q3 revenue growth",
		Agent: a.ID(),
		Kind:  "memory",
		Mode:  "lexical",
		Limit: 5,
	})
	if err != nil || len(lexHits) != 0 {
		t.Fatalf("lexical should not match cross-lingual: %+v %v", lexHits, err)
	}
	semHits, err := e.mem.HybridSearch(context.Background(), memory.SearchRequest{
		Query: "Q3 revenue growth",
		Agent: a.ID(),
		Kind:  "memory",
		Mode:  "semantic",
		Limit: 5,
	})
	if err != nil || len(semHits) != 1 || !strings.Contains(semHits[0].Text, "营收增长") {
		t.Fatalf("semantic mode = %+v %v", semHits, err)
	}

	// Status & TestSemantic
	st := e.mem.SemanticStatus(context.Background())
	if st.Mode != "neural" || st.Model != "testemb/neural-embed-v1" || st.Dim != 4 || st.Indexed < 2 {
		t.Fatalf("status = %+v", st)
	}
	tr := e.mem.TestSemantic(context.Background(), "testemb/neural-embed-v1", "", "", "")
	if !tr.OK || tr.Mode != "neural" || tr.Dim != 4 {
		t.Fatalf("TestSemantic = %+v", tr)
	}
}

func TestSemanticPanelRoutesAndTeamAccess(t *testing.T) {
	root := t.TempDir()
	e := newEnv(t, root, true)
	if _, err := e.h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "desktop-tok"}}); err != nil {
		// In sandboxed environments where net.Listen may be blocked, test directly with a mock-free gateway if possible.
		t.Skipf("gateway listen unavailable in sandbox: %v", err)
	}
	gw := kernel.Use[*gateway.Gateway](e.h.Root(), gateway.ServiceKey)
	gw.AddToken("mobile-tok", "mobile")
	if _, err := e.h.Load(teams.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": root}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Load(memory.PanelAPIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	a, _ := e.agents.Create(agent.Spec{Name: "Aria"})
	_, _ = e.mem.Add(a.ID(), "production deployment happens every Tuesday")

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
	for time.Now().Before(deadline) {
		if !e.mem.SemanticStatus(context.Background()).Reindexing {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}
