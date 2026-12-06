package vecindex

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestLocalEmbedderBilingualAndDeterministic(t *testing.T) {
	e := NewLocalEmbedder()
	v1 := e.EmbedOne("database migration schedule for friday")
	v2 := e.EmbedOne("database migrating scheduled friday")
	v3 := e.EmbedOne("completely unrelated banana smoothie recipe")

	if len(v1) != LocalDim {
		t.Fatalf("dim = %d, want %d", len(v1), LocalDim)
	}
	// Deterministic
	v1b := e.EmbedOne("database migration schedule for friday")
	if Dot(v1, v1b) < 0.9999 {
		t.Fatalf("not deterministic: dot=%v", Dot(v1, v1b))
	}
	// Related texts score much higher than unrelated texts
	simRelated := Dot(v1, v2)
	simUnrelated := Dot(v1, v3)
	if simRelated <= 0.35 || simRelated <= simUnrelated+0.2 {
		t.Fatalf("expected related (%v) >> unrelated (%v)", simRelated, simUnrelated)
	}

	// CJK matching
	zh1 := e.EmbedOne("我们下周五要完成数据库迁移计划，通知运维团队")
	zh2 := e.EmbedOne("数据库迁移计划和运维")
	zh3 := e.EmbedOne("完全不存在的内容")
	if s1, s2 := Dot(zh1, zh2), Dot(zh1, zh3); s1 <= 0.35 || s2 >= 0.25 {
		t.Fatalf("CJK similarity: related=%v unrelated=%v", s1, s2)
	}
}

func TestBlobEncodeDecodeAndDot(t *testing.T) {
	in := []float32{0.3, -0.4, 0.5, 0.2, -0.1, 0.6, 0.1, -0.2, 0.9}
	norm := Normalize(in)
	if n := Dot(norm, norm); math.Abs(float64(n-1.0)) > 1e-5 {
		t.Fatalf("norm^2 = %v, want 1", n)
	}
	blob := EncodeVec(norm)
	dec := DecodeVec(blob)
	if len(dec) != len(norm) {
		t.Fatalf("len=%d want %d", len(dec), len(norm))
	}
	if d := Dot(norm, dec); math.Abs(float64(d-1.0)) > 1e-5 {
		t.Fatalf("roundtrip dot = %v", d)
	}
	if DecodeVec([]byte{1, 2, 3}) != nil {
		t.Fatal("malformed blob should return nil")
	}
}

func TestSQLiteVectorStoreCRUDAndSearch(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := EnsureSchema(db); err != nil {
		t.Fatal(err)
	}
	e := NewLocalEmbedder()
	docs := []struct {
		id, scope, kind, text string
	}{
		{"mem:a:1", "a", "memory", "staging postgres database migration plan"},
		{"mem:a:2", "a", "memory", "user prefers dark theme and concise answers"},
		{"mem:b:1", "b", "memory", "staging postgres database migration plan"},
	}
	for _, d := range docs {
		h := ContentHash(d.text)
		if err := Upsert(db, d.id, d.scope, d.kind, LocalModelID, h, e.EmbedOne(d.text)); err != nil {
			t.Fatal(err)
		}
		if !HasHash(db, d.id, LocalModelID, h) {
			t.Fatalf("HasHash false for %s", d.id)
		}
	}

	total, byModel, err := Stats(db)
	if err != nil || total != 3 || byModel[LocalModelID] != 3 {
		t.Fatalf("stats total=%d byModel=%v err=%v", total, byModel, err)
	}

	q := e.EmbedOne("postgres database migrating")
	hits, err := Search(db, "a", "memory", LocalModelID, q, 5, 0.25)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].DocID != "mem:a:1" {
		t.Fatalf("scoped search hits = %+v", hits)
	}

	if err := DeleteScope(db, "a", "memory"); err != nil {
		t.Fatal(err)
	}
	total, _, _ = Stats(db)
	if total != 1 {
		t.Fatalf("after DeleteScope total = %d, want 1", total)
	}
}

func TestRRFMerge(t *testing.T) {
	lex := []string{"d1", "d2", "d3"}
	vec := []VecHit{
		{DocID: "d2", Score: 0.92},
		{DocID: "d4", Score: 0.85},
		{DocID: "d1", Score: 0.70},
	}

	// Balanced hybrid: d2 and d1 appear in both and should rank top as "hybrid"
	fused := RRFMerge(lex, vec, 0.5, 10)
	if len(fused) != 4 {
		t.Fatalf("len=%d fused=%+v", len(fused), fused)
	}
	if fused[0].MatchMode != "hybrid" || fused[1].MatchMode != "hybrid" {
		t.Fatalf("expected top 2 hybrid: %+v", fused)
	}
	if fused[0].Score <= 0 || fused[0].Score > 1 {
		t.Fatalf("score out of range: %+v", fused[0])
	}

	// Pure lexical
	lexOnly := RRFMerge(lex, vec, 0.0, 10)
	if len(lexOnly) != 3 || lexOnly[0].ID != "d1" || lexOnly[0].MatchMode != "lexical" {
		t.Fatalf("lexOnly=%+v", lexOnly)
	}

	// Pure semantic
	semOnly := RRFMerge(lex, vec, 1.0, 10)
	if len(semOnly) != 3 || semOnly[0].ID != "d2" || semOnly[0].MatchMode != "semantic" {
		t.Fatalf("semOnly=%+v", semOnly)
	}
}

type mockEmbedAdapter struct {
	id     string
	kind   string
	models []llm.ModelInfo
	fail   bool
}

func (m *mockEmbedAdapter) ID() string                                          { return m.id }
func (m *mockEmbedAdapter) Kind() string                                        { return m.kind }
func (m *mockEmbedAdapter) Models(context.Context) ([]llm.ModelInfo, error)     { return m.models, nil }
func (m *mockEmbedAdapter) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{}, nil
}
func (m *mockEmbedAdapter) Embed(_ context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	if m.fail {
		return llm.EmbedResponse{}, errors.New("upstream down")
	}
	vecs := make([][]float32, len(req.Input))
	for i := range req.Input {
		vecs[i] = []float32{0.6, 0.8, 0.0, 0.0}
	}
	return llm.EmbedResponse{Vectors: vecs}, nil
}

func TestResolverAutoPreferenceAndFallback(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	reg := llm.NewRegistry()

	apiAd := &mockEmbedAdapter{
		id:   "openai",
		kind: "api",
		models: []llm.ModelInfo{
			{ID: "text-embedding-3-small", Provider: "openai", Kind: llm.KindEmbedding, Enabled: true},
		},
	}
	localAd := &mockEmbedAdapter{
		id:   "ollama",
		kind: "local",
		models: []llm.ModelInfo{
			{ID: "bge-m3", Provider: "ollama", Kind: llm.KindEmbedding, Enabled: true},
		},
	}
	_ = reg.Register(h.Root(), apiAd)
	_ = reg.Register(h.Root(), localAd)

	ctx := context.Background()

	// Auto prefers local embedder over API embedder
	r := NewResolver(reg, ResolverConfig{})
	vecs, info, err := r.Embed(ctx, []string{"hello"})
	if err != nil || info.Mode != "neural" || info.Model != "ollama/bge-m3" || info.Dim != 4 || len(vecs) != 1 {
		t.Fatalf("auto: info=%+v len=%d err=%v", info, len(vecs), err)
	}

	// Explicit provider/model
	r.SetConfig(ResolverConfig{ModelRef: "openai/text-embedding-3-small"})
	_, info, err = r.Embed(ctx, []string{"hello"})
	if err != nil || info.Model != "openai/text-embedding-3-small" {
		t.Fatalf("explicit: info=%+v err=%v", info, err)
	}

	// Transient error falls back cleanly to LocalEmbedder on Embed(), fails on EmbedStrict()
	apiAd.fail = true
	vecs, info, err = r.Embed(ctx, []string{"hello"})
	if err != nil || info.Mode != "local" || info.Model != LocalModelID || len(vecs[0]) != LocalDim {
		t.Fatalf("fallback: info=%+v err=%v", info, err)
	}
	if _, _, err := r.EmbedStrict(ctx, []string{"hello"}); err == nil {
		t.Fatal("EmbedStrict should surface provider error")
	}

	// Explicit local mode
	r.SetConfig(ResolverConfig{ModelRef: "local"})
	if ai := r.ActiveInfo(ctx); ai.Mode != "local" || ai.Model != LocalModelID {
		t.Fatalf("local mode: %+v", ai)
	}
}
