package providers

import (
	"context"
	"fmt"
	"slices"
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

	probe := strings.ToLower(strings.TrimSpace(in.Probe))
	switch probe {
	case "":
		probe = "auto"
	case "embed":
		probe = llm.KindEmbedding
	case "auto", "list", llm.KindEmbedding, llm.KindChat:
	default:
		res.Error = fmt.Sprintf("unknown probe %q", in.Probe)
		return res, nil
	}
	model := strings.TrimSpace(in.Model)
	secret := s.secretOf(ctx, id)
	res.ProbeKind, res.ProbeModel = probe, model
	// A named chat or embedding probe needs only one inference request.
	// Listing is necessary for discovery, type inference and list-only checks.
	if model == "" || probe == "list" || probe == "auto" {
		lctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		t0 := time.Now()
		var models []llm.ModelInfo
		var err error
		if rf, ok := ad.(interface{ Refresh(context.Context) error }); ok && (model == "" || probe == "list") {
			err = rf.Refresh(lctx)
		}
		if err == nil {
			models, err = s.llms.ModelsOf(lctx, ad)
		}
		cancel()
		res.ListMs = time.Since(t0).Milliseconds()
		res.LatencyMs = res.ListMs
		if err != nil {
			res.Error = scrub(err.Error(), secret)
			return res, nil
		}
		res.ListOK = true
		res.ModelCount = len(models)
		res.Counts = countByKind(models)
		if model != "" {
			i := slices.IndexFunc(models, func(m llm.ModelInfo) bool { return m.ID == model })
			if probe == "auto" {
				if i >= 0 {
					res.ProbeKind = models[i].OutputKind()
				} else {
					res.ProbeKind = llm.ClassifyModel(model)
				}
			}
			if i < 0 && res.ProbeKind != llm.KindChat && res.ProbeKind != llm.KindEmbedding {
				res.Error = fmt.Sprintf("model %q is not listed", model)
				return res, nil
			}
		} else if probe != "list" {
			res.ProbeModel, res.ProbeKind = pickProbeModel(models, probe, supportsEmbed)
			if res.ProbeModel == "" && probe != "auto" {
				res.Error = fmt.Sprintf("no enabled %s model available for this probe", probe)
				return res, nil
			}
		}
	}
	switch res.ProbeKind {
	case llm.KindEmbedding:
		return s.probeEmbedding(ctx, ad, res, secret), nil
	case llm.KindChat:
		return s.probeChat(ctx, ad, res, secret), nil
	default:
		// Do not generate media for a connectivity check.
		res.ProbeKind, res.OK = "list", true
		return res, nil
	}
}

func (s *Service) probeChat(ctx context.Context, ad llm.Adapter, res CheckResult, secret string) CheckResult {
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
	resp, err := llm.Auxiliary(s.c, ad, "provider-check", "", "").Stream(pctx, req, func(ch llm.Chunk) error {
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
	if txt == "" {
		res.Error = fmt.Sprintf("empty reply returned by %s", res.ProbeModel)
		return res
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
	if len(resp.Vectors) != 1 || len(resp.Vectors[0]) == 0 {
		res.Error = fmt.Sprintf("expected one nonempty embedding from %s", res.ProbeModel)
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

// Only an automatic check may choose a different kind. Prefer lightweight
// chat models and, for each hint, an automatic routing group.
func pickProbeModel(models []llm.ModelInfo, probe string, supportsEmbed bool) (id, kind string) {
	hints := []string{"haiku", "mini", "flash", "nano", "lite", "small", "fast", "chat"}
	best := len(hints)*2 + 1
	var embedding string
	for _, m := range models {
		if !m.Enabled {
			continue
		}
		switch m.OutputKind() {
		case llm.KindEmbedding:
			if supportsEmbed && embedding == "" {
				embedding = m.ID
			}
		case llm.KindChat:
			if probe == llm.KindEmbedding {
				continue
			}
			low := strings.ToLower(m.ID)
			rank := len(hints) * 2
			for i, hint := range hints {
				if strings.Contains(low, hint) {
					rank = 2 * i
					if !strings.HasPrefix(low, "auto/") {
						rank++
					}
					break
				}
			}
			if rank < best {
				id, best = m.ID, rank
			}
		}
	}
	if id != "" {
		return id, llm.KindChat
	}
	if probe != llm.KindChat && embedding != "" {
		return embedding, llm.KindEmbedding
	}
	return "", probe
}
