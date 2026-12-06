package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestGeminiEmbedSingleAndBatch(t *testing.T) {
	var paths []string
	var lastKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		lastKey = r.Header.Get("x-goog-api-key")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":embedContent"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["outputDimensionality"] != float64(4) {
				http.Error(w, "missing dim", 400)
				return
			}
			_, _ = io.WriteString(w, `{"embedding":{"values":[0.1,0.2,0.3,0.4]}}`)
		case strings.HasSuffix(r.URL.Path, ":batchEmbedContents"):
			var body struct {
				Requests []map[string]any `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Requests) != 2 {
				http.Error(w, "want 2", 400)
				return
			}
			_, _ = io.WriteString(w, `{"embeddings":[{"values":[1.0,0.0]},{"values":[0.0,1.0]}]}`)
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = io.WriteString(w, `{"models":[
				{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash","supportedGenerationMethods":["generateContent"],"inputTokenLimit":1048576},
				{"name":"models/gemini-embedding-001","displayName":"Gemini Embedding","supportedGenerationMethods":["embedContent"],"inputTokenLimit":2048},
				{"name":"models/custom-embedder","displayName":"Custom Embedder","supportedGenerationMethods":["embedContent"],"inputTokenLimit":2048}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := newAdapter(srv.URL)

	// Single embed
	r1, err := a.Embed(context.Background(), llm.EmbedRequest{
		Model:      "gemini-embedding-001",
		Input:      []string{"hello"},
		Dimensions: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Vectors) != 1 || len(r1.Vectors[0]) != 4 || r1.Vectors[0][3] != 0.4 {
		t.Fatalf("single resp = %+v", r1)
	}
	if lastKey != "sk-testsecretkey1234567890" {
		t.Fatalf("key header = %q", lastKey)
	}

	// Batch embed
	r2, err := a.Embed(context.Background(), llm.EmbedRequest{
		Model: "text-embedding-004",
		Input: []string{"first", "second"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r2.Vectors) != 2 || r2.Vectors[0][0] != 1.0 || r2.Vectors[1][1] != 1.0 {
		t.Fatalf("batch resp = %+v", r2)
	}

	// Models classification
	ms, err := a.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]llm.ModelInfo{}
	for _, m := range ms {
		byID[m.ID] = m
	}
	for _, id := range []string{"gemini-embedding-001", "custom-embedder"} {
		m := byID[id]
		if m.Kind != llm.KindEmbedding || !slices.Contains(m.Capabilities, "embedding") {
			t.Fatalf("%s: %+v", id, m)
		}
	}
	if byID["gemini-2.5-flash"].OutputKind() != llm.KindChat {
		t.Fatalf("flash: %+v", byID["gemini-2.5-flash"])
	}
}
