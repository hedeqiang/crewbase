package local

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestOllamaEmbedBatchAndClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[
				{"name":"bge-m3:latest","size":1200000000,"digest":"e1"},
				{"name":"qwen3:8b","size":5200000000,"digest":"c1"}
			]}`)
		case "/api/show":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["model"] == "bge-m3:latest" {
				_, _ = io.WriteString(w, `{"capabilities":["embedding"],"model_info":{"bert.context_length":8192}}`)
			} else {
				_, _ = io.WriteString(w, `{"capabilities":["completion"],"model_info":{"qwen3.context_length":40960}}`)
			}
		case "/api/embed":
			var b struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b.Model != "bge-m3:latest" || len(b.Input) != 2 {
				http.Error(w, "bad body", 400)
				return
			}
			_, _ = io.WriteString(w, `{"embeddings":[[0.5,0.5],[0.1,0.9]],"prompt_eval_count":9}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	o := NewOllama(nil, ServerConfig{ID: "ollama", BaseURL: srv.URL})
	ms, err := o.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]llm.ModelInfo{}
	for _, m := range ms {
		byID[m.ID] = m
	}
	if emb := byID["bge-m3:latest"]; emb.Kind != llm.KindEmbedding || !slices.Contains(emb.Capabilities, "embedding") {
		t.Fatalf("bge-m3: %+v", emb)
	}
	if chat := byID["qwen3:8b"]; chat.OutputKind() != llm.KindChat {
		t.Fatalf("qwen3: %+v", chat)
	}

	resp, err := o.Embed(context.Background(), llm.EmbedRequest{
		Model: "bge-m3:latest",
		Input: []string{"alpha", "beta"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Vectors) != 2 || resp.Vectors[0][0] != 0.5 || resp.Vectors[1][1] != 0.9 || resp.Usage.InputTokens != 9 {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestOllamaEmbedLegacyFallback(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/embed":
			http.NotFound(w, r) // legacy Ollama has no /api/embed
		case "/api/embeddings":
			calls++
			var b struct {
				Model  string `json:"model"`
				Prompt string `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b.Prompt == "one" {
				_, _ = io.WriteString(w, `{"embedding":[1.0,0.0]}`)
			} else {
				_, _ = io.WriteString(w, `{"embedding":[0.0,1.0]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	o := NewOllama(nil, ServerConfig{ID: "ollama", BaseURL: srv.URL})
	resp, err := o.Embed(context.Background(), llm.EmbedRequest{
		Model: "nomic-embed-text",
		Input: []string{"one", "two"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(resp.Vectors) != 2 || resp.Vectors[0][0] != 1.0 || resp.Vectors[1][1] != 1.0 {
		t.Fatalf("calls=%d resp=%+v", calls, resp)
	}
}

func TestLocalOpenAICompatibleEmbed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"text-embedding-nomic-embed-text-v1.5"}]}`)
		case "/v1/embeddings":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"index":0,"embedding":[0.2,0.8]}],"usage":{"prompt_tokens":4}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	h := kernel.NewHost(nil)
	defer h.Close()
	reg := llm.NewRegistry()
	d := NewDiscovery(h.Root(), reg, []ServerConfig{{ID: "lmstudio", Type: "openai", BaseURL: srv.URL + "/v1"}}, 0, 0)
	d.Rescan(context.Background())

	a, ok := reg.Get("lmstudio")
	if !ok {
		t.Fatal("lmstudio not registered")
	}
	emb, ok := a.(llm.Embedder)
	if !ok {
		t.Fatal("lmstudio adapter does not implement llm.Embedder")
	}
	resp, err := emb.Embed(context.Background(), llm.EmbedRequest{
		Model: "text-embedding-nomic-embed-text-v1.5",
		Input: []string{"hello local"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Vectors) != 1 || resp.Vectors[0][1] != 0.8 {
		t.Fatalf("resp = %+v", resp)
	}
}
