package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/internal/common"
)

const (
	maxGeminiEmbedJSON   = 64 << 20
	geminiEmbedBatchSize = 100
)

var _ llm.Embedder = (*Adapter)(nil)

type geminiEmbedPart struct {
	Text string `json:"text"`
}

type geminiEmbedContent struct {
	Parts []geminiEmbedPart `json:"parts"`
}

type geminiEmbedReq struct {
	Model                string             `json:"model"`
	Content              geminiEmbedContent `json:"content"`
	OutputDimensionality int                `json:"outputDimensionality,omitempty"`
}

type geminiBatchEmbedReq struct {
	Requests []geminiEmbedReq `json:"requests"`
}

type geminiEmbeddingVal struct {
	Values []float32 `json:"values"`
}

// Embed computes vector embeddings using Gemini's :embedContent (single input)
// or :batchEmbedContents (multi-input, chunked to 100 per call).
func (a *Adapter) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	model := strings.TrimPrefix(strings.TrimSpace(req.Model), "models/")
	if model == "" {
		return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "no embedding model specified"}
	}
	if len(req.Input) == 0 {
		return llm.EmbedResponse{}, nil
	}
	inTok := 0
	for _, s := range req.Input {
		inTok += llm.EstimateTokens(s)
	}
	if len(req.Input) == 1 {
		payload := geminiEmbedReq{
			Model:                "models/" + model,
			Content:              geminiEmbedContent{Parts: []geminiEmbedPart{{Text: req.Input[0]}}},
			OutputDimensionality: req.Dimensions,
		}
		var out struct {
			Embedding geminiEmbeddingVal `json:"embedding"`
		}
		u := a.apiBase() + a.version() + "/models/" + url.PathEscape(model) + ":embedContent"
		if err := a.doEmbedJSON(ctx, u, payload, &out); err != nil {
			return llm.EmbedResponse{}, err
		}
		if len(out.Embedding.Values) == 0 {
			return llm.EmbedResponse{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: "empty embedding vector in response"}
		}
		return llm.EmbedResponse{
			Vectors: [][]float32{out.Embedding.Values},
			Usage:   llm.Usage{InputTokens: inTok, Estimated: true},
		}, nil
	}

	vecs := make([][]float32, 0, len(req.Input))
	u := a.apiBase() + a.version() + "/models/" + url.PathEscape(model) + ":batchEmbedContents"
	for start := 0; start < len(req.Input); start += geminiEmbedBatchSize {
		end := min(start+geminiEmbedBatchSize, len(req.Input))
		chunk := req.Input[start:end]
		reqs := make([]geminiEmbedReq, len(chunk))
		for i, s := range chunk {
			reqs[i] = geminiEmbedReq{
				Model:                "models/" + model,
				Content:              geminiEmbedContent{Parts: []geminiEmbedPart{{Text: s}}},
				OutputDimensionality: req.Dimensions,
			}
		}
		var out struct {
			Embeddings []geminiEmbeddingVal `json:"embeddings"`
		}
		if err := a.doEmbedJSON(ctx, u, geminiBatchEmbedReq{Requests: reqs}, &out); err != nil {
			return llm.EmbedResponse{}, err
		}
		if len(out.Embeddings) != len(chunk) {
			return llm.EmbedResponse{}, &llm.Error{
				Kind:     llm.ErrUnavailable,
				Provider: a.id,
				Message:  fmt.Sprintf("embeddings count mismatch: got %d, want %d", len(out.Embeddings), len(chunk)),
			}
		}
		for _, e := range out.Embeddings {
			if len(e.Values) == 0 {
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

func (a *Adapter) doEmbedJSON(ctx context.Context, u string, in, out any) error {
	key, err := a.keys.Key(ctx, a.id)
	if err != nil {
		return err
	}
	if key == "" {
		return &llm.Error{Kind: llm.ErrAuth, Provider: a.id, Message: "no API key configured"}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "cannot encode embed request"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return &llm.Error{Kind: llm.ErrBadRequest, Provider: a.id, Message: "bad request url"}
	}
	req.Header.Set("x-goog-api-key", key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range a.headers {
		req.Header.Set(k, v)
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return common.TransportError(ctx, a.id, err, key)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return common.HTTPError(a.id, resp, key)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGeminiEmbedJSON))
	if err != nil {
		return common.TransportError(ctx, a.id, err, key)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &llm.Error{Kind: llm.ErrUnavailable, Provider: a.id, Message: common.Sanitize("bad embed response", key)}
	}
	return nil
}
