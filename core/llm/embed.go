package llm

import "context"

// EmbedRequest asks an adapter to compute dense vector embeddings for Input.
type EmbedRequest struct {
	Model      string
	Input      []string
	Dimensions int
}

// EmbedResponse holds the embedding vectors in the same order as Input.
type EmbedResponse struct {
	Vectors [][]float32
	Usage   Usage
}

// Embedder is optionally implemented by adapters that produce vector embeddings.
type Embedder interface {
	Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
}

// Embedders returns all registered adapters implementing Embedder, sorted by ID.
func (r *Registry) Embedders() []Adapter {
	all := r.List()
	out := make([]Adapter, 0, len(all))
	for _, a := range all {
		if _, ok := a.(Embedder); ok {
			out = append(out, a)
		}
	}
	return out
}
