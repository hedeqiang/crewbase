package openai

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

const maxEmbedJSON = 64 << 20

var _ llm.Embedder = (*Adapter)(nil)

type embedReqBody struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitempty"`
}

type embedRespBody struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

// Embed calls POST /embeddings on OpenAI and OpenAI-compatible APIs
// (OpenAI, SiliconFlow, Qwen, Zhipu, OpenRouter, LM Studio, vLLM, etc.).
func (a *Adapter) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	if req.Model == "" {
		return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "no embedding model specified"}
	}
	if len(req.Input) == 0 {
		return llm.EmbedResponse{}, nil
	}
	body := embedReqBody{
		Model:      req.Model,
		Input:      req.Input,
		Dimensions: req.Dimensions,
	}
	var resp embedRespBody
	if err := a.doJSON(ctx, http.MethodPost, "/embeddings", body, &resp, maxEmbedJSON); err != nil {
		return llm.EmbedResponse{}, err
	}
	if len(resp.Data) != len(req.Input) {
		return llm.EmbedResponse{}, &llm.Error{
			Kind:     llm.ErrUnavailable,
			Provider: a.id,
			Message:  fmt.Sprintf("embeddings count mismatch: got %d, want %d", len(resp.Data), len(req.Input)),
		}
	}
	sort.SliceStable(resp.Data, func(i, j int) bool {
		return resp.Data[i].Index < resp.Data[j].Index
	})
	vecs := make([][]float32, len(resp.Data))
	for i, d := range resp.Data {
		if len(d.Embedding) == 0 {
			return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "empty embedding vector in response"}
		}
		vecs[i] = d.Embedding
	}
	inTok := resp.Usage.PromptTokens
	if inTok == 0 {
		inTok = resp.Usage.TotalTokens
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
