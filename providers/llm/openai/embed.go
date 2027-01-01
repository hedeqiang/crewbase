package openai

import (
	"context"
	"fmt"
	"sort"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

var _ llm.Embedder = (*Adapter)(nil)

// Embed calls POST /embeddings on OpenAI and OpenAI-compatible APIs
// (OpenAI, SiliconFlow, Qwen, Zhipu, OpenRouter, LM Studio, vLLM, etc.).
func (a *Adapter) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	if req.Model == "" {
		return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "no embedding model specified"}
	}
	if len(req.Input) == 0 {
		return llm.EmbedResponse{}, nil
	}
	opts, key, err := a.options(ctx)
	if err != nil {
		return llm.EmbedResponse{}, err
	}
	params := sdk.EmbeddingNewParams{
		Model: sdk.EmbeddingModel(req.Model),
		Input: sdk.EmbeddingNewParamsInputUnion{OfArrayOfStrings: req.Input},
	}
	if req.Dimensions > 0 {
		params.Dimensions = param.NewOpt(int64(req.Dimensions))
	}
	svc := sdk.NewEmbeddingService(opts...)
	resp, err := svc.New(ctx, params)
	if err != nil {
		return llm.EmbedResponse{}, a.classifyErr(ctx, err, key)
	}
	if len(resp.Data) != len(req.Input) {
		return llm.EmbedResponse{}, &llm.Error{
			Kind:     llm.ErrUnavailable,
			Provider: a.id,
			Message:  fmt.Sprintf("embeddings count mismatch: got %d, want %d", len(resp.Data), len(req.Input)),
		}
	}
	data := append([]sdk.Embedding(nil), resp.Data...)
	sort.SliceStable(data, func(i, j int) bool {
		return data[i].Index < data[j].Index
	})
	vecs := make([][]float32, len(data))
	for i, d := range data {
		v, err := d.Float32()
		if err != nil || len(v) == 0 {
			return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "empty embedding vector in response"}
		}
		vecs[i] = v
	}
	inTok := int(resp.Usage.PromptTokens)
	if inTok == 0 {
		inTok = int(resp.Usage.TotalTokens)
	}
	return llm.EmbedResponse{
		Vectors: vecs,
		Usage:   llm.Usage{InputTokens: inTok},
	}, nil
}

// withEmbeddingCap ensures embedding models carry the "embedding" capability.
func withEmbeddingCap(mi llm.ModelInfo) llm.ModelInfo {
	if mi.OutputKind() == llm.KindEmbedding && !common.HasCap(mi.Capabilities, "embedding") {
		mi.Capabilities = append(append([]string(nil), mi.Capabilities...), "embedding")
	}
	return mi
}
