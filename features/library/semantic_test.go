package library

import (
	"context"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/internal/vecindex"
	"github.com/hedeqiang/crewbase/kernel"
)

type libMockEmbedder struct{}

func (libMockEmbedder) ID() string   { return "mockemb" }
func (libMockEmbedder) Kind() string { return "api" }
func (libMockEmbedder) Models(context.Context) ([]llm.ModelInfo, error) {
	return []llm.ModelInfo{
		{ID: "embed-v1", Provider: "mockemb", Kind: llm.KindEmbedding, Capabilities: []string{"embedding"}, Enabled: true},
	}, nil
}
func (libMockEmbedder) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{}, nil
}
func (libMockEmbedder) Embed(_ context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	vecs := make([][]float32, len(req.Input))
	for i, s := range req.Input {
		l := strings.ToLower(s)
		switch {
		case strings.Contains(l, "q3") || strings.Contains(l, "revenue") || strings.Contains(l, "第三季度") || strings.Contains(l, "营收增长"):
			vecs[i] = []float32{1, 0, 0, 0}
		case strings.Contains(l, "security") || strings.Contains(l, "安全审计"):
			vecs[i] = []float32{0, 1, 0, 0}
		default:
			vecs[i] = []float32{0, 0, 1, 0}
		}
	}
	return llm.EmbedResponse{Vectors: vecs}, nil
}

func TestLibrarySemanticPassagesLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	it, err := s.Add(ctx, AddRequest{
		Name:   "migration.md",
		Data:   []byte("# Infrastructure\n\n## Database Migration\n\nWe are migrating PostgreSQL clusters on Friday.\n"),
		Source: SourceUpload,
	})
	if err != nil {
		t.Fatal(err)
	}
	indexAll(s)

	total, _, err := vecindex.Stats(s.db)
	if err != nil || total == 0 {
		t.Fatalf("expected vectors to be indexed, total=%d err=%v", total, err)
	}

	// Fuzzy morphological query ("migrating" vs "migration" / "database") finds the doc
	hits, err := s.Search(ctx, Viewer{Team: "default"}, "postgres database migrating", 5)
	if err != nil || len(hits) == 0 || hits[0].ID != it.ID {
		t.Fatalf("hybrid search = %+v %v", hits, err)
	}

	// Delete removes all passage and head vectors
	if err := s.Delete(Viewer{Team: "default"}, it.ID); err != nil {
		t.Fatal(err)
	}
	total, _, _ = vecindex.Stats(s.db)
	if total != 0 {
		t.Fatalf("expected vectors deleted on item Delete, got %d", total)
	}
}

func TestLibraryCrossLingualNeuralSearchAndPrivacy(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	h := kernel.NewHost(nil)
	defer h.Close()
	reg := llm.NewRegistry()
	if err := reg.Register(h.Root(), libMockEmbedder{}); err != nil {
		t.Fatal(err)
	}
	s.SetSemanticResolver(vecindex.NewResolver(reg, vecindex.ResolverConfig{ModelRef: "mockemb/embed-v1"}))

	zhDoc, err := s.Add(ctx, AddRequest{
		Team:   "default",
		Name:   "财报.md",
		Data:   []byte("# 财务总结\n\n## 季度亮点\n\n第三季度营收增长显著，海外业务贡献了主要增量。\n"),
		Source: SourceUpload,
		Agent:  "kai",
	})
	if err != nil {
		t.Fatal(err)
	}
	privDoc, err := s.Add(ctx, AddRequest{
		Team:    "default",
		Name:    "secret.md",
		Data:    []byte("# Secret\n\n第三季度营收增长内部预测。\n"),
		Source:  SourceAgent,
		Agent:   "kai",
		Private: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Add(ctx, AddRequest{
		Team:   "default",
		Name:   "security.md",
		Data:   []byte("# 安全审计\n\n年度渗透测试完成。\n"),
		Source: SourceUpload,
		Agent:  "kai",
	})
	indexAll(s)
	if err := s.ReindexVectors(ctx); err != nil {
		t.Fatal(err)
	}

	// Cross-lingual query ("Q3 revenue growth") matches Chinese doc ("第三季度营收增长")
	// without any exact keyword overlap, and hides kai's private doc from mia!
	hits, err := s.Search(ctx, Viewer{Team: "default", Agent: "mia"}, "Q3 revenue growth", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != zhDoc.ID {
		t.Fatalf("mia cross-lingual hits = %+v", hits)
	}
	if hits[0].Passage == nil || hits[0].Passage.Heading != "季度亮点" || !strings.Contains(hits[0].Snippet, "营收增长") {
		t.Fatalf("expected semantic passage metadata: passage=%+v snippet=%q", hits[0].Passage, hits[0].Snippet)
	}

	// kai sees both public and private docs
	kaiHits, err := s.Search(ctx, Viewer{Team: "default", Agent: "kai"}, "Q3 revenue growth", 5)
	if err != nil || len(kaiHits) != 2 {
		t.Fatalf("kai hits = %+v %v", kaiHits, err)
	}
	foundPriv := false
	for _, hh := range kaiHits {
		if hh.ID == privDoc.ID {
			foundPriv = true
		}
	}
	if !foundPriv {
		t.Fatalf("kai did not see own private doc: %+v", kaiHits)
	}

	// Other team sees nothing
	otherHits, err := s.Search(ctx, Viewer{Team: "other", Agent: "zoe"}, "Q3 revenue growth", 5)
	if err != nil || len(otherHits) != 0 {
		t.Fatalf("other team leaked hits = %+v %v", otherHits, err)
	}
}
