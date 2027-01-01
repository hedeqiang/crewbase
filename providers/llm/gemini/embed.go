package gemini

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/genai"

	"github.com/hedeqiang/crewbase/core/llm"
)

const geminiEmbedBatchSize = 100

var _ llm.Embedder = (*Adapter)(nil)

// Embed computes vector embeddings using the official google.golang.org/genai
// SDK (Client.Models.EmbedContent, chunked to 100 inputs per call).
func (a *Adapter) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	model := strings.TrimPrefix(strings.TrimSpace(req.Model), "models/")
	if model == "" {
		return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "no embedding model specified"}
	}
	if len(req.Input) == 0 {
		return llm.EmbedResponse{}, nil
	}
	cl, key, err := a.client(ctx)
	if err != nil {
		return llm.EmbedResponse{}, err
	}
	inTok := 0
	for _, s := range req.Input {
		inTok += llm.EstimateTokens(s)
	}
	cfg := &genai.EmbedContentConfig{
		HTTPOptions: &genai.HTTPOptions{APIVersion: a.version()},
	}
	if req.Dimensions > 0 {
		dim := int32(req.Dimensions)
		cfg.OutputDimensionality = &dim
	}
	vecs := make([][]float32, 0, len(req.Input))
	for start := 0; start < len(req.Input); start += geminiEmbedBatchSize {
		end := min(start+geminiEmbedBatchSize, len(req.Input))
		chunk := req.Input[start:end]
		contents := make([]*genai.Content, len(chunk))
		for i, s := range chunk {
			contents[i] = genai.NewContentFromText(s, "")
		}
		resp, err := cl.Models.EmbedContent(ctx, model, contents, cfg)
		if err != nil {
			return llm.EmbedResponse{}, a.classifyErr(ctx, err, key)
		}
		if resp == nil || len(resp.Embeddings) != len(chunk) {
			got := 0
			if resp != nil {
				got = len(resp.Embeddings)
			}
			return llm.EmbedResponse{}, &llm.Error{
				Kind:     llm.ErrUnavailable,
				Provider: a.id,
				Message:  fmt.Sprintf("embeddings count mismatch: got %d, want %d", got, len(chunk)),
			}
		}
		for _, e := range resp.Embeddings {
			if e == nil || len(e.Values) == 0 {
				return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "empty embedding vector in response"}
			}
			vecs = append(vecs, e.Values)
		}
	}
	return llm.EmbedResponse{
		Vectors: vecs,
		Usage:   llm.Usage{InputTokens: inTok, Estimated: true},
	}, nil
}
