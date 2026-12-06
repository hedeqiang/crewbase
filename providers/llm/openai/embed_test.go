package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestOpenAIEmbed(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		// Return out of order to verify sorting by index
		_, _ = io.WriteString(w, `{
			"object":"list",
			"data":[
				{"object":"embedding","index":1,"embedding":[0.0,1.0,0.5]},
				{"object":"embedding","index":0,"embedding":[1.0,0.0,0.25]}
			],
			"usage":{"prompt_tokens":14,"total_tokens":14}
		}`)
	}))
	defer srv.Close()

	a, err := New(nil, ProviderConfig{ID: "openai", BaseURL: srv.URL, APIKey: "sk-embed-test-key-12345"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Embed(context.Background(), llm.EmbedRequest{
		Model:      "text-embedding-3-small",
		Input:      []string{"hello", "world"},
		Dimensions: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/embeddings" || gotAuth != "Bearer sk-embed-test-key-12345" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "text-embedding-3-small" || gotBody["dimensions"] != float64(3) {
		t.Fatalf("body=%+v", gotBody)
	}
	if len(resp.Vectors) != 2 || resp.Vectors[0][0] != 1.0 || resp.Vectors[1][1] != 1.0 {
		t.Fatalf("vectors=%+v", resp.Vectors)
	}
	if resp.Usage.InputTokens != 14 {
		t.Fatalf("usage=%+v", resp.Usage)
	}
}

func TestOpenAIEmbedModelClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[
			{"id":"gpt-4o"},
			{"id":"text-embedding-3-small"},
			{"id":"BAAI/bge-m3"},
			{"id":"nomic-embed-text"}
		]}`)
	}))
	defer srv.Close()

	a, err := New(nil, ProviderConfig{ID: "custom", BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := a.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]llm.ModelInfo{}
	for _, m := range ms {
		byID[m.ID] = m
	}
	if byID["gpt-4o"].OutputKind() != llm.KindChat {
		t.Fatalf("gpt-4o: %+v", byID["gpt-4o"])
	}
	for _, id := range []string{"text-embedding-3-small", "BAAI/bge-m3", "nomic-embed-text"} {
		m := byID[id]
		if m.Kind != llm.KindEmbedding || !slices.Contains(m.Capabilities, "embedding") {
			t.Fatalf("%s: %+v", id, m)
		}
	}
}
