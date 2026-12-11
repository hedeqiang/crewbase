// Package vecindex provides a pure-Go hybrid vector engine backed by SQLite
// BLOB storage, a zero-config bilingual feature-hashing local embedder,
// provider-backed neural embedding resolution, and Reciprocal Rank Fusion (RRF).
package vecindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hedeqiang/crewbase/core/llm"
)

// Local embedder identity.
const (
	LocalModelID = "local/hash-256"
	LocalDim     = 256
)

// Info describes the active embedding engine.
type Info struct {
	Mode  string `json:"mode"`  // "neural" | "local"
	Model string `json:"model"` // e.g. "local/hash-256" or "openai/text-embedding-3-small"
	Dim   int    `json:"dim"`
}

// AvailableModel describes an embedding model offered to the user.
type AvailableModel struct {
	Ref      string `json:"ref"`      // "local" or "provider/model"
	Provider string `json:"provider"` // "local" or adapter ID
	Model    string `json:"model"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind"` // "local" | "api" | "gateway"
	Mode     string `json:"mode"` // "local" | "neural"
}

// ---------------------------------------------------------------- local embedder

// LocalEmbedder is a zero-config, deterministic, pure-Go bilingual feature
// hashing embedder (256-dim signed FNV-1a with sublinear TF weighting).
type LocalEmbedder struct{}

// NewLocalEmbedder returns a new LocalEmbedder.
func NewLocalEmbedder() *LocalEmbedder { return &LocalEmbedder{} }

// Info reports the local embedder metadata.
func (e *LocalEmbedder) Info() Info {
	return Info{Mode: "local", Model: LocalModelID, Dim: LocalDim}
}

// Embed encodes texts into L2-normalized float32 vectors of length LocalDim.
func (e *LocalEmbedder) Embed(texts []string) [][]float32 {
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = e.EmbedOne(s)
	}
	return out
}

// EmbedOne encodes a single text into an L2-normalized float32 vector of length LocalDim.
func (e *LocalEmbedder) EmbedOne(text string) []float32 {
	vec := make([]float32, LocalDim)
	if strings.TrimSpace(text) == "" {
		return vec
	}
	type feat struct {
		count  int
		weight float64
	}
	feats := make(map[uint64]feat, 64)
	add := func(h uint64, w float64) {
		f := feats[h]
		f.count++
		if w > f.weight {
			f.weight = w
		}
		feats[h] = f
	}

	var words []string
	var curWord []rune
	var cjkRun []rune

	flushWord := func() {
		if len(curWord) == 0 {
			return
		}
		w := string(curWord)
		curWord = curWord[:0]
		if len(w) < 2 {
			return
		}
		words = append(words, w)
		add(fnvFeature("w:", w), 1.0)
		// Prefix stems help match morphological variants (migrate/migration, deploy/deployment).
		if len(w) >= 5 {
			add(fnvFeature("p4:", w[:4]), 0.55)
		}
		if len(w) >= 7 {
			add(fnvFeature("p6:", w[:6]), 0.65)
		}
	}

	flushCJK := func() {
		n := len(cjkRun)
		if n == 0 {
			return
		}
		for i := 0; i < n; i++ {
			add(fnvRunes("c1:", cjkRun[i:i+1]), 0.45)
			if i+1 < n {
				add(fnvRunes("c2:", cjkRun[i:i+2]), 1.0)
			}
			if i+2 < n {
				add(fnvRunes("c3:", cjkRun[i:i+3]), 1.25)
			}
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			cjkRun = append(cjkRun, r)
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'):
			flushCJK()
			curWord = append(curWord, unicode.ToLower(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			curWord = append(curWord, unicode.ToLower(r))
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()

	for i := 0; i+1 < len(words); i++ {
		add(fnvBigram(words[i], words[i+1]), 0.8)
	}

	for h, f := range feats {
		tf := f.weight * (1.0 + math.Log(float64(f.count)))
		// Dual signed projection reduces random single-bin collisions.
		b1 := int(h & (LocalDim - 1))
		s1 := float32(1.0)
		if (h>>63)&1 != 0 {
			s1 = -1.0
		}
		vec[b1] += s1 * float32(tf)

		h2 := mix64(h)
		b2 := int(h2 & (LocalDim - 1))
		s2 := float32(1.0)
		if (h2>>63)&1 != 0 {
			s2 = -1.0
		}
		vec[b2] += s2 * float32(tf*0.5)
	}
	return Normalize(vec)
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

const (
	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

func fnvFeature(prefix, s string) uint64 {
	var h uint64 = fnvOffset64
	for i := 0; i < len(prefix); i++ {
		h ^= uint64(prefix[i])
		h *= fnvPrime64
	}
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	return h
}

func fnvBigram(a, b string) uint64 {
	var h uint64 = fnvOffset64
	h ^= uint64('b')
	h *= fnvPrime64
	h ^= uint64(':')
	h *= fnvPrime64
	for i := 0; i < len(a); i++ {
		h ^= uint64(a[i])
		h *= fnvPrime64
	}
	h ^= uint64(0)
	h *= fnvPrime64
	for i := 0; i < len(b); i++ {
		h ^= uint64(b[i])
		h *= fnvPrime64
	}
	return h
}

func fnvRunes(prefix string, rs []rune) uint64 {
	var h uint64 = fnvOffset64
	for i := 0; i < len(prefix); i++ {
		h ^= uint64(prefix[i])
		h *= fnvPrime64
	}
	for _, r := range rs {
		h ^= uint64(r & 0xff)
		h *= fnvPrime64
		h ^= uint64((r >> 8) & 0xff)
		h *= fnvPrime64
		h ^= uint64((r >> 16) & 0xff)
		h *= fnvPrime64
	}
	return h
}

func mix64(x uint64) uint64 {
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	return x
}

// ---------------------------------------------------------------- vector math

// Normalize returns an L2-normalized copy of v (or a zero copy if norm is 0).
func Normalize(v []float32) []float32 {
	out := make([]float32, len(v))
	if len(v) == 0 {
		return out
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return out
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

// Dot computes the dot product of two equal-length float32 vectors using a
// 4-way unrolled loop. Returns 0 on length mismatch or empty slices.
func Dot(a, b []float32) float32 {
	n := len(a)
	if n == 0 || n != len(b) {
		return 0
	}
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+3 < n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	total := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		total += a[i] * b[i]
	}
	return total
}

// EncodeVec serializes a float32 slice as little-endian IEEE 754 bytes.
func EncodeVec(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}

// DecodeVec deserializes little-endian IEEE 754 bytes into a float32 slice.
func DecodeVec(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	n := len(b) / 4
	v := make([]float32, n)
	for i := 0; i < n; i++ {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}

// ContentHash returns a compact deterministic 16-char SHA-256 hex digest of s.
func ContentHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// ---------------------------------------------------------------- resolver

// ResolverConfig configures how Resolver picks an embedding backend.
type ResolverConfig struct {
	// ModelRef: "" (auto), "local" (local hash-256), or "provider/model".
	// When Endpoint is set, ModelRef is the model id sent to that endpoint.
	ModelRef string
	// Endpoint is an optional custom OpenAI-compatible base URL (without /embeddings).
	Endpoint string
	// KeyFunc resolves an optional bearer token for Endpoint at request time.
	KeyFunc func(ctx context.Context) (string, error)
	// HTTPClient is used for custom Endpoint requests (defaults to 30s timeout).
	HTTPClient *http.Client
}

// Resolver selects and invokes either a provider-backed neural llm.Embedder,
// a custom OpenAI-compatible embeddings endpoint, or the built-in LocalEmbedder.
type Resolver struct {
	llms  *llm.Registry
	local *LocalEmbedder

	mu        sync.RWMutex
	cfg       ResolverConfig
	lastDim   map[string]int // modelRef -> last observed vector dimension
	autoCache *autoTarget
	autoAt    time.Time
}

type autoTarget struct {
	adapter llm.Adapter
	embed   llm.Embedder
	model   string
	ref     string
}

// NewResolver builds a Resolver backed by llms (may be nil) and cfg.
func NewResolver(llms *llm.Registry, cfg ResolverConfig) *Resolver {
	return &Resolver{
		llms:    llms,
		local:   NewLocalEmbedder(),
		cfg:     cfg,
		lastDim: map[string]int{},
	}
}

// SetConfig updates the resolver configuration and invalidates auto-discovery cache.
func (r *Resolver) SetConfig(cfg ResolverConfig) {
	r.mu.Lock()
	r.cfg = cfg
	r.autoCache = nil
	r.autoAt = time.Time{}
	r.mu.Unlock()
}

// Local returns the built-in LocalEmbedder.
func (r *Resolver) Local() *LocalEmbedder { return r.local }

func (r *Resolver) getConfig() ResolverConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg
}

func (r *Resolver) recordDim(model string, dim int) {
	if dim <= 0 || model == "" {
		return
	}
	r.mu.Lock()
	r.lastDim[model] = dim
	r.mu.Unlock()
}

func (r *Resolver) knownDim(model string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastDim[model]
}

// ActiveInfo reports the currently selected embedding engine (without making a
// remote embedding call).
func (r *Resolver) ActiveInfo(ctx context.Context) Info {
	cfg := r.getConfig()
	modelRef := strings.TrimSpace(cfg.ModelRef)
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")

	if endpoint != "" && modelRef != "" && modelRef != "local" {
		ref := "custom/" + modelRef
		return Info{Mode: "neural", Model: ref, Dim: r.knownDim(ref)}
	}
	if modelRef == "local" {
		return r.local.Info()
	}
	if modelRef != "" {
		if ref, err := llm.ParseRef(modelRef); err == nil && r.llms != nil {
			if a, ok := r.llms.Get(ref.Provider); ok {
				if _, isEmb := a.(llm.Embedder); isEmb {
					full := ref.String()
					return Info{Mode: "neural", Model: full, Dim: r.knownDim(full)}
				}
			}
		}
		// Configured provider not currently registered -> falls back to local.
		return r.local.Info()
	}
	// Auto mode: prefer local neural embedder, then API/gateway embedder.
	if tgt := r.discoverAuto(ctx); tgt != nil {
		return Info{Mode: "neural", Model: tgt.ref, Dim: r.knownDim(tgt.ref)}
	}
	return r.local.Info()
}

// Embed computes L2-normalized vectors for texts using the resolved model.
// If a remote/neural provider returns an error, it gracefully falls back to
// LocalEmbedder so search never breaks.
func (r *Resolver) Embed(ctx context.Context, texts []string) ([][]float32, Info, error) {
	if len(texts) == 0 {
		return nil, r.ActiveInfo(ctx), nil
	}
	vecs, info, err := r.EmbedStrict(ctx, texts)
	if err == nil {
		return vecs, info, nil
	}
	// Graceful fallback to local hash embedder so search stays operational.
	return r.local.Embed(texts), r.local.Info(), nil
}

// EmbedStrict computes L2-normalized vectors using the resolved model without
// falling back on provider errors (useful for connection tests and background
// neural indexing).
func (r *Resolver) EmbedStrict(ctx context.Context, texts []string) ([][]float32, Info, error) {
	if len(texts) == 0 {
		return nil, r.ActiveInfo(ctx), nil
	}
	cfg := r.getConfig()
	modelRef := strings.TrimSpace(cfg.ModelRef)
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")

	if endpoint != "" && modelRef != "" && modelRef != "local" {
		vecs, err := r.embedEndpoint(ctx, cfg, endpoint, modelRef, texts)
		if err != nil {
			return nil, Info{Mode: "neural", Model: "custom/" + modelRef}, err
		}
		dim := len(vecs[0])
		ref := "custom/" + modelRef
		r.recordDim(ref, dim)
		return vecs, Info{Mode: "neural", Model: ref, Dim: dim}, nil
	}
	if modelRef == "local" {
		return r.local.Embed(texts), r.local.Info(), nil
	}
	if modelRef != "" {
		ref, err := llm.ParseRef(modelRef)
		if err != nil {
			return nil, Info{Mode: "neural", Model: modelRef}, err
		}
		if r.llms == nil {
			return nil, Info{Mode: "neural", Model: modelRef}, fmt.Errorf("llm registry unavailable")
		}
		a, ok := r.llms.Get(ref.Provider)
		if !ok {
			return nil, Info{Mode: "neural", Model: modelRef}, fmt.Errorf("provider %q is not registered", ref.Provider)
		}
		emb, ok := a.(llm.Embedder)
		if !ok {
			return nil, Info{Mode: "neural", Model: modelRef}, fmt.Errorf("provider %q does not support embeddings", ref.Provider)
		}
		resp, err := emb.Embed(ctx, llm.EmbedRequest{Model: ref.Model, Input: texts})
		if err != nil {
			return nil, Info{Mode: "neural", Model: ref.String()}, err
		}
		vecs := normalizeBatch(resp.Vectors)
		if len(vecs) != len(texts) || len(vecs[0]) == 0 {
			return nil, Info{Mode: "neural", Model: ref.String()}, errors.New("empty embedding response")
		}
		dim := len(vecs[0])
		r.recordDim(ref.String(), dim)
		return vecs, Info{Mode: "neural", Model: ref.String(), Dim: dim}, nil
	}

	// Auto mode
	if tgt := r.discoverAuto(ctx); tgt != nil {
		resp, err := tgt.embed.Embed(ctx, llm.EmbedRequest{Model: tgt.model, Input: texts})
		if err != nil {
			return nil, Info{Mode: "neural", Model: tgt.ref}, err
		}
		vecs := normalizeBatch(resp.Vectors)
		if len(vecs) != len(texts) || len(vecs[0]) == 0 {
			return nil, Info{Mode: "neural", Model: tgt.ref}, errors.New("empty embedding response")
		}
		dim := len(vecs[0])
		r.recordDim(tgt.ref, dim)
		return vecs, Info{Mode: "neural", Model: tgt.ref, Dim: dim}, nil
	}
	return r.local.Embed(texts), r.local.Info(), nil
}

func normalizeBatch(vs [][]float32) [][]float32 {
	out := make([][]float32, len(vs))
	for i, v := range vs {
		out[i] = Normalize(v)
	}
	return out
}

func (r *Resolver) discoverAuto(ctx context.Context) *autoTarget {
	if r.llms == nil {
		return nil
	}
	r.mu.RLock()
	if r.autoCache != nil && time.Since(r.autoAt) < 30*time.Second {
		tgt := r.autoCache
		r.mu.RUnlock()
		return tgt
	}
	r.mu.RUnlock()

	embedders := r.llms.Embedders()
	if len(embedders) == 0 {
		return nil
	}
	// Prefer local servers (Ollama, LM Studio, vLLM) first, then API/gateway.
	ordered := make([]llm.Adapter, 0, len(embedders))
	for _, a := range embedders {
		if a.Kind() == "local" {
			ordered = append(ordered, a)
		}
	}
	for _, a := range embedders {
		if a.Kind() != "local" {
			ordered = append(ordered, a)
		}
	}
	var found *autoTarget
	for _, a := range ordered {
		emb, ok := a.(llm.Embedder)
		if !ok {
			continue
		}
		mctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		ms, err := r.llms.ModelsOf(mctx, a)
		cancel()
		if err != nil {
			continue
		}
		for _, m := range ms {
			if !m.Enabled {
				continue
			}
			if isEmbedModelInfo(m) {
				found = &autoTarget{
					adapter: a,
					embed:   emb,
					model:   m.ID,
					ref:     a.ID() + "/" + m.ID,
				}
				break
			}
		}
		if found != nil {
			break
		}
	}
	r.mu.Lock()
	r.autoCache = found
	r.autoAt = time.Now()
	r.mu.Unlock()
	return found
}

func isEmbedModelInfo(m llm.ModelInfo) bool {
	return m.OutputKind() == llm.KindEmbedding || slices.Contains(m.Capabilities, "embedding")
}

// AvailableModels returns all discovered embedding models across registered
// Embedder adapters plus the built-in local/hash-256 fallback.
func (r *Resolver) AvailableModels(ctx context.Context) []AvailableModel {
	out := []AvailableModel{
		{
			Ref:      "local",
			Provider: "local",
			Model:    LocalModelID,
			Name:     "Local Hash-256 (Zero-config Offline)",
			Kind:     "local",
			Mode:     "local",
		},
	}
	if r.llms == nil {
		return out
	}
	for _, a := range r.llms.Embedders() {
		mctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ms, err := r.llms.ModelsOf(mctx, a)
		cancel()
		if err != nil {
			continue
		}
		for _, m := range ms {
			if !m.Enabled || !isEmbedModelInfo(m) {
				continue
			}
			name := m.Name
			if name == "" {
				name = m.ID
			}
			out = append(out, AvailableModel{
				Ref:      a.ID() + "/" + m.ID,
				Provider: a.ID(),
				Model:    m.ID,
				Name:     name,
				Kind:     a.Kind(),
				Mode:     "neural",
			})
		}
	}
	return out
}

// EmbedderProviders returns the IDs of all registered adapters implementing
// llm.Embedder (useful for manual "provider/model" entry when a provider's
// /models endpoint doesn't enumerate embedding models).
func (r *Resolver) EmbedderProviders() []string {
	if r.llms == nil {
		return nil
	}
	ads := r.llms.Embedders()
	out := make([]string, 0, len(ads))
	for _, a := range ads {
		out = append(out, a.ID())
	}
	return out
}

// EmbeddingsURL is the embeddings URL of an OpenAI-compatible base URL.
// A bare origin ("http://127.0.0.1:3425", no path) means the server's
// standard /v1 API, as with OpenAI's own SDKs; a base URL with any path
// ("…/v1", "…/v1-openai", "…/api/v3") is used as given.
func EmbeddingsURL(endpoint string) string {
	base := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if u, err := url.Parse(base); err == nil && u.Scheme != "" && u.Host != "" && u.Path == "" && u.RawQuery == "" {
		base += "/v1"
	}
	return base + "/embeddings"
}

func (r *Resolver) embedEndpoint(ctx context.Context, cfg ResolverConfig, endpoint, model string, texts []string) ([][]float32, error) {
	payload, err := json.Marshal(map[string]any{
		"model": model,
		"input": texts,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, EmbeddingsURL(endpoint), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.KeyFunc != nil {
		key, err := cfg.KeyFunc(ctx)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return nil, fmt.Errorf("embeddings endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var er struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&er); err != nil {
		return nil, fmt.Errorf("decode embeddings response: %w", err)
	}
	if len(er.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings count mismatch: got %d, want %d", len(er.Data), len(texts))
	}
	sort.SliceStable(er.Data, func(i, j int) bool { return er.Data[i].Index < er.Data[j].Index })
	out := make([][]float32, len(er.Data))
	for i, d := range er.Data {
		if len(d.Embedding) == 0 {
			return nil, errors.New("empty embedding vector in response")
		}
		out[i] = Normalize(d.Embedding)
	}
	return out, nil
}

// ---------------------------------------------------------------- SQLite store

// DBTX is satisfied by both *sql.DB and *sql.Tx.
type DBTX interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

const vectorSchema = `
CREATE TABLE IF NOT EXISTS vectors (
  doc_id TEXT PRIMARY KEY,
  scope TEXT NOT NULL,
  kind TEXT NOT NULL,
  model TEXT NOT NULL,
  dim INTEGER NOT NULL,
  hash TEXT NOT NULL,
  vec BLOB NOT NULL,
  updated INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS vectors_scope_kind ON vectors(scope, kind);
CREATE INDEX IF NOT EXISTS vectors_model ON vectors(model);
`

// versionSchema keeps a per (model, scope) change counter maintained by
// triggers, so every writer (including raw SQL elsewhere) invalidates the
// in-memory search cache. The BEFORE INSERT trigger catches rows that
// INSERT OR REPLACE removes (REPLACE does not fire delete triggers).
const versionSchema = `
CREATE TABLE IF NOT EXISTS vectors_ver (
  model TEXT NOT NULL,
  scope TEXT NOT NULL,
  ver INTEGER NOT NULL,
  PRIMARY KEY (model, scope)
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS vectors_ver_bi BEFORE INSERT ON vectors BEGIN
  UPDATE vectors_ver SET ver = ver + 1
   WHERE (model, scope) IN (SELECT model, scope FROM vectors WHERE doc_id = NEW.doc_id);
END;
CREATE TRIGGER IF NOT EXISTS vectors_ver_ai AFTER INSERT ON vectors BEGIN
  INSERT INTO vectors_ver(model, scope, ver) VALUES (NEW.model, NEW.scope, 1)
    ON CONFLICT(model, scope) DO UPDATE SET ver = ver + 1;
END;
CREATE TRIGGER IF NOT EXISTS vectors_ver_au AFTER UPDATE ON vectors BEGIN
  UPDATE vectors_ver SET ver = ver + 1 WHERE model = OLD.model AND scope = OLD.scope;
  INSERT INTO vectors_ver(model, scope, ver) VALUES (NEW.model, NEW.scope, 1)
    ON CONFLICT(model, scope) DO UPDATE SET ver = ver + 1;
END;
CREATE TRIGGER IF NOT EXISTS vectors_ver_ad AFTER DELETE ON vectors BEGIN
  UPDATE vectors_ver SET ver = ver + 1 WHERE model = OLD.model AND scope = OLD.scope;
END;
`

// EnsureSchema creates the vectors table, indexes and change-tracking
// triggers if they do not exist. The first time the triggers are added to
// an existing table, every (model, scope) present is registered.
func EnsureSchema(db *sql.DB) error {
	if _, err := db.Exec(vectorSchema); err != nil {
		return err
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = 'vectors_ver_ad'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(versionSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO vectors_ver(model, scope, ver) SELECT model, scope, 1 FROM vectors GROUP BY model, scope`); err != nil {
		return err
	}
	return tx.Commit()
}

// Upsert stores or replaces a vector for docID.
func Upsert(db DBTX, docID, scope, kind, model, hash string, vec []float32) error {
	if docID == "" || len(vec) == 0 {
		return nil
	}
	norm := Normalize(vec)
	_, err := db.Exec(
		`INSERT OR REPLACE INTO vectors(doc_id, scope, kind, model, dim, hash, vec, updated) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		docID, scope, kind, model, len(norm), hash, EncodeVec(norm), time.Now().Unix(),
	)
	return err
}

// HasHash reports whether docID is already stored with the given model and content hash.
func HasHash(db DBTX, docID, model, hash string) bool {
	var existing string
	if err := db.QueryRow(`SELECT hash FROM vectors WHERE doc_id = ? AND model = ?`, docID, model).Scan(&existing); err != nil {
		return false
	}
	return existing == hash
}

// Delete removes one vector by docID.
func Delete(db DBTX, docID string) error {
	_, err := db.Exec(`DELETE FROM vectors WHERE doc_id = ?`, docID)
	return err
}

// DeleteScope removes all vectors matching scope and (optionally) kind.
func DeleteScope(db DBTX, scope, kind string) error {
	if kind == "" {
		_, err := db.Exec(`DELETE FROM vectors WHERE scope = ?`, scope)
		return err
	}
	_, err := db.Exec(`DELETE FROM vectors WHERE scope = ? AND kind = ?`, scope, kind)
	return err
}

// DeletePrefix removes all vectors whose doc_id starts with prefix.
func DeletePrefix(db DBTX, prefix string) error {
	escaped := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(prefix) + "%"
	_, err := db.Exec(`DELETE FROM vectors WHERE doc_id LIKE ? ESCAPE '\'`, escaped)
	return err
}

// Stats returns the total vector count and counts grouped by model.
func Stats(db DBTX) (total int, byModel map[string]int, err error) {
	byModel = map[string]int{}
	rows, err := db.Query(`SELECT model, COUNT(*) FROM vectors GROUP BY model`)
	if err != nil {
		return 0, byModel, err
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return 0, byModel, err
		}
		byModel[m] = n
		total += n
	}
	return total, byModel, rows.Err()
}

// VecHit is a semantic vector search match.
type VecHit struct {
	DocID string  `json:"docId"`
	Scope string  `json:"scope"`
	Kind  string  `json:"kind"`
	Score float32 `json:"score"`
}

// Search scans vectors filtered by optional scope, kind, and model, returning
// the top limit matches with cosine similarity >= minScore.
func Search(db DBTX, scope, kind, model string, queryVec []float32, limit int, minScore float32) ([]VecHit, error) {
	var scopes []string
	if scope != "" {
		scopes = []string{scope}
	}
	return SearchScopes(db, scopes, kind, model, queryVec, limit, minScore)
}

// ---------------------------------------------------------------- RRF merge

// FusedHit is one merged result from Reciprocal Rank Fusion.
type FusedHit struct {
	ID        string  `json:"id"`
	Score     float64 `json:"score"`     // normalized 0..1
	MatchMode string  `json:"matchMode"` // "hybrid" | "semantic" | "lexical"
}

// RRFMerge combines ordered lexical result IDs with semantic VecHits using
// Reciprocal Rank Fusion weighted by alpha in [0, 1] (0 = pure lexical,
// 0.5 = balanced hybrid, 1 = pure semantic).
func RRFMerge(lexicalIDs []string, vecHits []VecHit, alpha float64, limit int) []FusedHit {
	const rrfK = 60.0
	if alpha < 0 {
		alpha = 0
	}
	if alpha > 1 {
		alpha = 1
	}

	type acc struct {
		id       string
		raw      float64
		vecScore float32
		inLex    bool
		inVec    bool
		order    int
	}
	byID := make(map[string]*acc, len(lexicalIDs)+len(vecHits))
	order := 0

	if alpha < 1.0 {
		lexW := 1.0 - alpha
		for r, id := range lexicalIDs {
			if id == "" {
				continue
			}
			a, ok := byID[id]
			if !ok {
				a = &acc{id: id, order: order}
				byID[id] = a
				order++
			}
			if !a.inLex {
				a.inLex = true
				a.raw += lexW / (rrfK + float64(r) + 1.0)
			}
		}
	}

	if alpha > 0.0 {
		for r, vh := range vecHits {
			if vh.DocID == "" {
				continue
			}
			a, ok := byID[vh.DocID]
			if !ok {
				a = &acc{id: vh.DocID, order: order}
				byID[vh.DocID] = a
				order++
			}
			if !a.inVec {
				a.inVec = true
				a.vecScore = vh.Score
				a.raw += alpha / (rrfK + float64(r) + 1.0)
			}
		}
	}

	if len(byID) == 0 {
		return nil
	}

	list := make([]*acc, 0, len(byID))
	for _, a := range byID {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		if math.Abs(list[i].raw-list[j].raw) > 1e-12 {
			return list[i].raw > list[j].raw
		}
		if list[i].vecScore != list[j].vecScore {
			return list[i].vecScore > list[j].vecScore
		}
		return list[i].order < list[j].order
	})

	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}

	maxTheoretical := 1.0 / (rrfK + 1.0)
	out := make([]FusedHit, len(list))
	for i, a := range list {
		mode := "lexical"
		switch {
		case a.inLex && a.inVec:
			mode = "hybrid"
		case a.inVec:
			mode = "semantic"
		}
		score := a.raw / maxTheoretical
		if score > 1.0 {
			score = 1.0
		}
		if score < 0 {
			score = 0
		}
		out[i] = FusedHit{
			ID:        a.id,
			Score:     math.Round(score*10000) / 10000,
			MatchMode: mode,
		}
	}
	return out
}
