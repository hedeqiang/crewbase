package vecindex

import "testing"

func TestEmbeddingsURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:3425":          "http://127.0.0.1:3425/v1/embeddings",
		"http://127.0.0.1:3425/":         "http://127.0.0.1:3425/v1/embeddings",
		" https://api.openai.com ":       "https://api.openai.com/v1/embeddings",
		"https://api.openai.com/v1":      "https://api.openai.com/v1/embeddings",
		"https://api.openai.com/v1/":     "https://api.openai.com/v1/embeddings",
		"http://127.0.0.1:80/v1-openai":  "http://127.0.0.1:80/v1-openai/embeddings",
		"https://ark.example.com/api/v3": "https://ark.example.com/api/v3/embeddings",
		"https://gw.example.com/openai":  "https://gw.example.com/openai/embeddings",
		"http://localhost:11434/v1":      "http://localhost:11434/v1/embeddings",
	} {
		if got := EmbeddingsURL(in); got != want {
			t.Errorf("EmbeddingsURL(%q) = %q, want %q", in, got, want)
		}
	}
}
