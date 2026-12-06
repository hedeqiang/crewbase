package providers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
)

// CheckInput selects how a mounted provider is probed.
type CheckInput struct {
	// Model probes one specific model (chat stream or embedding) directly.
	// When empty, Check tests the provider listing and optionally probes a
	// fast enabled model (unless Probe == "list").
	Model string `json:"model,omitempty"`
	// Probe controls what to run: "" / "auto" (list + fast model probe),
	// "list" (listing / health only), "chat", or "embed".
	Probe string `json:"probe,omitempty"`
}

// CheckResult reports live connectivity, latency and capability diagnostics
// for a mounted provider or one of its models.
type CheckResult struct {
	OK            bool           `json:"ok"`
	Provider      string         `json:"provider"`
	Kind          string         `json:"kind,omitempty"`
	Endpoint      string         `json:"endpoint,omitempty"`
	Version       string         `json:"version,omitempty"`
	SupportsEmbed bool           `json:"supportsEmbed,omitempty"`
	ListOK        bool           `json:"listOk"`
	ListMs        int64          `json:"listMs,omitempty"`
	ModelCount    int            `json:"modelCount"`
	Counts        map[string]int `json:"counts,omitempty"`
	ProbeOK       bool           `json:"probeOk,omitempty"`
	ProbeKind     string         `json:"probeKind,omitempty"` // list | chat | embedding
	ProbeModel    string         `json:"probeModel,omitempty"`
	TTFTMs        int64          `json:"ttftMs,omitempty"`
	LatencyMs     int64          `json:"latencyMs"`
	EmbedDim      int            `json:"embedDim,omitempty"`
	Reply         string         `json:"reply,omitempty"`
	Error         string         `json:"error,omitempty"`
	CheckedAt     string         `json:"checkedAt"`
}

// Check runs a live connectivity diagnostic against any mounted provider
// (built-in, auto-discovered like magpie/ollama, or user-added).
func (s *Service) Check(ctx context.Context, id string, in CheckInput) (CheckResult, error) {
	ad, ok := s.llms.Get(id)
	if !ok {
		return CheckResult{}, errNotFound
	}
	probe := strings.ToLower(strings.TrimSpace(in.Probe))
	if probe == "" {
		probe = "auto"
	}
	model := strings.TrimSpace(in.Model)

	res := CheckResult{
		Provider:  ad.ID(),
		Kind:      ad.Kind(),
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if ep, ok := ad.(interface{ BaseURL() string }); ok {
		res.Endpoint = ep.BaseURL()
	}
	if vr, ok := ad.(interface{ Version() string }); ok {
		res.Version = vr.Version()
	}
	_, supportsEmbed := ad.(llm.Embedder)
	res.SupportsEmbed = supportsEmbed

	secret := s.secretOf(ctx, id)

	var models []llm.ModelInfo
	if model == "" {
		// Provider-level check: refresh live catalog when supported (e.g. magpie)
		// so we always test real network reachability, not just cached state.
		lctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		t0 := time.Now()
		var listErr error
		if rf, ok := ad.(interface{ Refresh(context.Context) error }); ok {
			listErr = rf.Refresh(lctx)
		}
		if listErr == nil {
			models, listErr = s.llms.ModelsOf(lctx, ad)
		}
		res.ListMs = time.Since(t0).Milliseconds()
		cancel()
		if listErr != nil {
			res.LatencyMs = res.ListMs
			res.Error = scrub(listErr.Error(), secret)
			return res, nil
		}
		res.ListOK = true
		res.ModelCount = len(models)
		res.Counts = countByKind(models)
		if probe == "list" {
			res.OK = true
			res.ProbeKind = "list"
			res.LatencyMs = res.ListMs
			return res, nil
		}
		var targetKind string
		model, targetKind = pickProbeModel(models, probe, supportsEmbed)
		if model == "" {
			// e.g. image/video-only provider or no matching model to ping
			res.OK = true
			res.ProbeKind = "list"
			res.LatencyMs = res.ListMs
			return res, nil
		}
		res.ProbeModel = model
		res.ProbeKind = targetKind
	} else {
		// Per-model quick check: avoid full gateway refresh overhead, just look up kind.
		res.ProbeModel = model
		lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if ms, err := s.llms.ModelsOf(lctx, ad); err == nil {
			models = ms
			res.ListOK = true
			res.ModelCount = len(ms)
			res.Counts = countByKind(ms)
		}
		cancel()
		res.ProbeKind = detectModelKind(models, model, probe)
	}

	if res.ProbeKind == llm.KindEmbedding {
		return s.probeEmbedding(ctx, ad, res, secret), nil
	}
	if res.ProbeKind == llm.KindImage || res.ProbeKind == llm.KindVideo {
		// Generating images/videos on a connectivity check would be slow and billable;
		// verify catalog presence instead.
		res.OK = true
		res.ProbeOK = true
		res.ProbeKind = "list"
		res.LatencyMs = res.ListMs
		return res, nil
	}
	return s.probeChat(ctx, ad, res, secret), nil
}

func (s *Service) probeChat(ctx context.Context, ad llm.Adapter, res CheckResult, secret string) CheckResult {
	res.ProbeKind = llm.KindChat
	pctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()

	t0 := time.Now()
	var ttft int64
	var reply strings.Builder
	req := llm.Request{
		Model:     res.ProbeModel,
		MaxTokens: 24,
		Messages:  []llm.Message{llm.TextMessage(llm.RoleUser, "Reply with OK.")},
	}
	resp, err := ad.Stream(pctx, req, func(ch llm.Chunk) error {
		if ttft == 0 && (ch.Text != "" || ch.ToolCall != nil) {
			ttft = time.Since(t0).Milliseconds()
			if ttft == 0 {
				ttft = 1
			}
		}
		if ch.Type == "text" && ch.Text != "" && reply.Len() < 128 {
			reply.WriteString(ch.Text)
		}
		return nil
	})
	elapsed := time.Since(t0).Milliseconds()
	res.LatencyMs = elapsed
	if err != nil {
		res.Error = scrub(err.Error(), secret)
		res.OK = false
		res.ProbeOK = false
		return res
	}
	if ttft == 0 {
		ttft = elapsed
	}
	res.TTFTMs = ttft
	txt := strings.TrimSpace(reply.String())
	if txt == "" {
		txt = strings.TrimSpace(resp.Message.Text())
	}
	if r := []rune(txt); len(r) > 64 {
		txt = string(r[:64]) + "…"
	}
	res.Reply = txt
	res.ProbeOK = true
	res.OK = true
	return res
}

func (s *Service) probeEmbedding(ctx context.Context, ad llm.Adapter, res CheckResult, secret string) CheckResult {
	res.ProbeKind = llm.KindEmbedding
	emb, ok := ad.(llm.Embedder)
	if !ok {
		res.Error = "provider does not support embeddings"
		return res
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	t0 := time.Now()
	resp, err := emb.Embed(pctx, llm.EmbedRequest{
		Model: res.ProbeModel,
		Input: []string{"connectivity check"},
	})
	res.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.Error = scrub(err.Error(), secret)
		return res
	}
	if len(resp.Vectors) == 0 || len(resp.Vectors[0]) == 0 {
		res.Error = fmt.Sprintf("empty embedding vector returned by %s", res.ProbeModel)
		return res
	}
	res.EmbedDim = len(resp.Vectors[0])
	res.ProbeOK = true
	res.OK = true
	return res
}

func (s *Service) secretOf(ctx context.Context, id string) string {
	p, ok := s.Get(id)
	if !ok || p.KeyRef == "" {
		return ""
	}
	cs, err := s.creds()
	if err != nil {
		return ""
	}
	v, _ := cs.Resolve(ctx, p.KeyRef)
	return v
}

func countByKind(models []llm.ModelInfo) map[string]int {
	counts := map[string]int{}
	for _, m := range models {
		if !m.Enabled {
			continue
		}
		counts[m.OutputKind()]++
	}
	return counts
}

func detectModelKind(models []llm.ModelInfo, id, probe string) string {
	if probe == "embed" || probe == llm.KindEmbedding {
		return llm.KindEmbedding
	}
	if probe == llm.KindChat {
		return llm.KindChat
	}
	for _, m := range models {
		if m.ID == id {
			return m.OutputKind()
		}
	}
	return llm.ClassifyModel(id)
}

// pickProbeModel chooses the fastest enabled model for an automatic provider
// health check, preferring lightweight/fast models so checks finish quickly
// and cheaply.
func pickProbeModel(models []llm.ModelInfo, probe string, supportsEmbed bool) (id, kind string) {
	var chats, embeds []llm.ModelInfo
	for _, m := range models {
		if !m.Enabled {
			continue
		}
		switch m.OutputKind() {
		case llm.KindChat:
			chats = append(chats, m)
		case llm.KindEmbedding:
			embeds = append(embeds, m)
		}
	}
	if (probe == "embed" || probe == llm.KindEmbedding) && supportsEmbed && len(embeds) > 0 {
		return embeds[0].ID, llm.KindEmbedding
	}
	if len(chats) > 0 {
		// Prefer fast/cheap models for health pings (preferring routing groups like "auto/" first).
		fastHints := []string{"haiku", "mini", "flash", "nano", "lite", "small", "fast", "chat"}
		for _, hint := range fastHints {
			for _, m := range chats {
				low := strings.ToLower(m.ID)
				if strings.HasPrefix(low, "auto/") && strings.Contains(low, hint) {
					return m.ID, llm.KindChat
				}
			}
			for _, m := range chats {
				if strings.Contains(strings.ToLower(m.ID), hint) {
					return m.ID, llm.KindChat
				}
			}
		}
		return chats[0].ID, llm.KindChat
	}
	if supportsEmbed && len(embeds) > 0 {
		return embeds[0].ID, llm.KindEmbedding
	}
	return "", ""
}
