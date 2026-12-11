package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/internal/vecindex"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	semanticConfigFile = "semantic.json"
	semanticVaultRef   = "vault:crewbase/memory-semantic"
	embedQueueSize     = 2048
	embedBatchSize     = 32
)

// Retry policy of failed background neural embeddings: a failed job is
// requeued after embedRetryBase·2^(attempt-1) (capped at embedRetryCap) up
// to embedMaxAttempts times; after that ReindexVectors catches it up.
var (
	embedRetryBase   = 5 * time.Second
	embedRetryCap    = 5 * time.Minute
	embedMaxAttempts = 5
)

// SemanticConfig persists the semantic hybrid search settings at <root>/semantic.json.
type SemanticConfig struct {
	Enabled   bool    `json:"enabled"`
	Model     string  `json:"model"`               // "" = auto, "local" = hash-256, or "provider/model"
	Alpha     float64 `json:"alpha"`               // 0..1 (0 = lexical, 0.5 = balanced hybrid, 1 = semantic)
	AutoIndex bool    `json:"autoIndex"`           // automatically index vectors on write
	Endpoint  string  `json:"endpoint,omitempty"`  // optional custom OpenAI-compatible base URL
	APIKeyRef string  `json:"apiKeyRef,omitempty"` // optional vault:/env: ref (never raw key)
}

// DefaultSemanticConfig returns the zero-config defaults.
func DefaultSemanticConfig() SemanticConfig {
	return SemanticConfig{
		Enabled:   true,
		Model:     "",
		Alpha:     0.5,
		AutoIndex: true,
	}
}

// SemanticStatus reports the live embedding engine and vector index state.
type SemanticStatus struct {
	Mode       string         `json:"mode"`  // "neural" | "local"
	Model      string         `json:"model"` // active model ref
	Dim        int            `json:"dim"`
	Indexed    int            `json:"indexed"`
	ByModel    map[string]int `json:"byModel"`
	Reindexing bool           `json:"reindexing"`
	Providers  []string       `json:"providers,omitempty"` // registered llm.Embedder provider IDs
}

// SemanticTestResult reports the result of testing an embedding model/endpoint.
type SemanticTestResult struct {
	OK    bool   `json:"ok"`
	Mode  string `json:"mode"`
	Model string `json:"model"`
	Dim   int    `json:"dim"`
	Ms    int64  `json:"ms"`
	Error string `json:"error,omitempty"`
}

// SearchRequest specifies a hybrid memory/history search.
type SearchRequest struct {
	Query         string          `json:"query"`
	Agent         string          `json:"agent,omitempty"`
	Kind          string          `json:"kind,omitempty"` // "" | "memory" | "message"
	Mode          string          `json:"mode,omitempty"` // "" | "hybrid" | "semantic" | "lexical"
	Limit         int             `json:"limit,omitempty"`
	AllowedAgents map[string]bool `json:"-"` // nil = unrestricted
}

// HybridHit is one result returned by HybridSearch.
type HybridHit struct {
	Kind      string  `json:"kind"` // "memory" | "message"
	Agent     string  `json:"agent,omitempty"`
	Session   string  `json:"session,omitempty"`
	Seq       int64   `json:"seq"`
	Role      string  `json:"role,omitempty"`
	Time      string  `json:"time,omitempty"`
	Text      string  `json:"text"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
	MatchMode string  `json:"matchMode"` // "hybrid" | "semantic" | "lexical"
}

type embedJob struct {
	docID    string
	scope    string
	kind     string
	text     string
	hash     string
	attempts int // failed embedding attempts so far
}

func (s *Store) logger() *slog.Logger {
	if s.c != nil {
		return s.c.Log()
	}
	return slog.Default()
}

func memDocID(agentID, text string) string {
	return "mem:" + agentID + ":" + vecindex.ContentHash(text)
}

func msgDocID(sessionID string, seq int64) string {
	return "msg:" + sessionID + ":" + strconv.FormatInt(seq, 10)
}

func parseMsgDocID(docID string) (sessionID string, seq int64, ok bool) {
	rest, found := strings.CutPrefix(docID, "msg:")
	if !found {
		return "", 0, false
	}
	i := strings.LastIndex(rest, ":")
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.ParseInt(rest[i+1:], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return rest[:i], n, true
}

func (s *Store) semanticConfigPath() string {
	return filepath.Join(s.cfg.Root, semanticConfigFile)
}

func (s *Store) initSemantic() {
	cfg := DefaultSemanticConfig()
	if b, err := os.ReadFile(s.semanticConfigPath()); err == nil {
		var loaded SemanticConfig
		if json.Unmarshal(b, &loaded) == nil {
			cfg = normalizeSemanticConfig(loaded)
		}
	}
	var llms *llm.Registry
	if s.c != nil {
		llms, _ = kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey)
	}
	s.semCfg = cfg
	s.resolver = vecindex.NewResolver(llms, s.resolverConfigFor(cfg))
	s.embedQueue = make(chan embedJob, embedQueueSize)
}

func normalizeSemanticConfig(cfg SemanticConfig) SemanticConfig {
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.APIKeyRef = strings.TrimSpace(cfg.APIKeyRef)
	if cfg.Alpha < 0 {
		cfg.Alpha = 0
	}
	if cfg.Alpha > 1 {
		cfg.Alpha = 1
	}
	return cfg
}

func validateSemanticConfig(cfg SemanticConfig) error {
	if cfg.Endpoint != "" &&
		!strings.HasPrefix(cfg.Endpoint, "https://") &&
		!strings.HasPrefix(cfg.Endpoint, "http://127.0.0.1") &&
		!strings.HasPrefix(cfg.Endpoint, "http://localhost") {
		return errors.New("endpoint must use https (http is only allowed for localhost)")
	}
	return nil
}

func (s *Store) resolverConfigFor(cfg SemanticConfig) vecindex.ResolverConfig {
	return vecindex.ResolverConfig{
		ModelRef: cfg.Model,
		Endpoint: cfg.Endpoint,
		KeyFunc:  s.keyResolverFor(cfg.APIKeyRef),
	}
}

func (s *Store) keyResolverFor(ref string) func(ctx context.Context) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	return func(ctx context.Context) (string, error) {
		if name, ok := strings.CutPrefix(ref, "env:"); ok {
			return os.Getenv(name), nil
		}
		if s.c == nil {
			return "", errors.New("credentials service unavailable")
		}
		cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
		if !ok {
			return "", errors.New("credentials service unavailable")
		}
		return cs.Resolve(ctx, ref)
	}
}

// SemanticConfig returns a copy of the current semantic search configuration.
func (s *Store) SemanticConfig() SemanticConfig {
	s.semMu.RLock()
	defer s.semMu.RUnlock()
	return s.semCfg
}

// SetSemanticConfig validates, atomically persists, and applies cfg.
// If apiKey is non-empty, it is stored in the credentials vault (never in JSON).
// Returns modelChanged=true if the active embedding model or endpoint changed.
func (s *Store) SetSemanticConfig(cfg SemanticConfig, apiKey string) (modelChanged bool, err error) {
	cfg = normalizeSemanticConfig(cfg)
	if err := validateSemanticConfig(cfg); err != nil {
		return false, err
	}
	if strings.TrimSpace(apiKey) != "" {
		if s.c == nil {
			return false, errors.New("credentials service unavailable; cannot store API key")
		}
		cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
		if !ok {
			return false, errors.New("credentials service unavailable; cannot store API key")
		}
		if err := cs.Set(semanticVaultRef, strings.TrimSpace(apiKey)); err != nil {
			return false, fmt.Errorf("store semantic api key: %w", err)
		}
		cfg.APIKeyRef = semanticVaultRef
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, err
	}
	if err := atomicfile.WriteFile(s.semanticConfigPath(), b, 0o600); err != nil {
		return false, err
	}

	s.semMu.Lock()
	prev := s.semCfg
	s.semCfg = cfg
	s.semMu.Unlock()

	s.resolver.SetConfig(s.resolverConfigFor(cfg))
	modelChanged = prev.Model != cfg.Model || prev.Endpoint != cfg.Endpoint
	return modelChanged, nil
}

// SemanticStatus returns the current vector index and active embedder status.
func (s *Store) SemanticStatus(ctx context.Context) SemanticStatus {
	info := s.resolver.ActiveInfo(ctx)
	total, byModel, err := vecindex.Stats(s.db)
	if err != nil {
		byModel = map[string]int{}
	}
	if info.Dim == 0 && info.Mode == "neural" {
		// Check if we already indexed vectors for this model and know its dim.
		var d int
		if s.db.QueryRow(`SELECT dim FROM vectors WHERE model = ? LIMIT 1`, info.Model).Scan(&d) == nil {
			info.Dim = d
		}
	}
	return SemanticStatus{
		Mode:       info.Mode,
		Model:      info.Model,
		Dim:        info.Dim,
		Indexed:    total,
		ByModel:    byModel,
		Reindexing: s.reindexing.Load(),
		Providers:  s.resolver.EmbedderProviders(),
	}
}

// AvailableSemanticModels lists all discovered embedding models plus local/hash-256.
func (s *Store) AvailableSemanticModels(ctx context.Context) []vecindex.AvailableModel {
	return s.resolver.AvailableModels(ctx)
}

// TestSemantic runs a single-string live embedding probe against the requested
// model/endpoint (or the currently active config when empty) and reports dim & latency.
func (s *Store) TestSemantic(ctx context.Context, model, endpoint, apiKey, apiKeyRef string) SemanticTestResult {
	cfg := s.SemanticConfig()
	if model != "" {
		cfg.Model = strings.TrimSpace(model)
	}
	if endpoint != "" {
		cfg.Endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	}
	if apiKeyRef != "" {
		cfg.APIKeyRef = strings.TrimSpace(apiKeyRef)
	}
	if err := validateSemanticConfig(cfg); err != nil {
		return SemanticTestResult{OK: false, Error: err.Error()}
	}
	rcfg := s.resolverConfigFor(cfg)
	if strings.TrimSpace(apiKey) != "" {
		literal := strings.TrimSpace(apiKey)
		rcfg.KeyFunc = func(context.Context) (string, error) { return literal, nil }
	}
	var llms *llm.Registry
	if s.c != nil {
		llms, _ = kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey)
	}
	r := vecindex.NewResolver(llms, rcfg)
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	t0 := time.Now()
	vecs, info, err := r.EmbedStrict(tctx, []string{"Crewbase semantic memory test 语义向量测试"})
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		msg := err.Error()
		if len(apiKey) >= 6 {
			msg = strings.ReplaceAll(msg, apiKey, "[redacted]")
		}
		return SemanticTestResult{
			OK:    false,
			Mode:  info.Mode,
			Model: info.Model,
			Ms:    ms,
			Error: msg,
		}
	}
	dim := info.Dim
	if dim == 0 && len(vecs) > 0 {
		dim = len(vecs[0])
	}
	return SemanticTestResult{
		OK:    true,
		Mode:  info.Mode,
		Model: info.Model,
		Dim:   dim,
		Ms:    ms,
	}
}

// ---------------------------------------------------------------- async vector indexing

func (s *Store) enqueueEmbed(job embedJob) {
	if job.docID == "" || strings.TrimSpace(job.text) == "" {
		return
	}
	select {
	case s.embedQueue <- job:
	default:
		// Bounded queue full: never block callers; ReindexVectors catches up.
	}
}

// embedWorker drains async neural embedding jobs in small batches.
func (s *Store) embedWorker(ctx context.Context) {
	batch := make([]embedJob, 0, embedBatchSize)
	for {
		select {
		case <-ctx.Done():
			return
		case first := <-s.embedQueue:
			batch = append(batch[:0], first)
			// Coalesce burst arrivals briefly
			for len(batch) < embedBatchSize {
				select {
				case next := <-s.embedQueue:
					batch = append(batch, next)
				default:
					goto process
				}
			}
		process:
			s.processEmbedBatch(ctx, batch)
		}
	}
}

func (s *Store) processEmbedBatch(ctx context.Context, batch []embedJob) {
	if len(batch) == 0 || !s.SemanticConfig().AutoIndex {
		return
	}
	info := s.resolver.ActiveInfo(ctx)
	// Deduplicate within batch (last write wins) and skip unchanged hashes.
	dedup := make([]embedJob, 0, len(batch))
	seen := make(map[string]int, len(batch))
	for _, j := range batch {
		if idx, ok := seen[j.docID]; ok {
			dedup[idx] = j
			continue
		}
		seen[j.docID] = len(dedup)
		dedup = append(dedup, j)
	}
	todo := make([]embedJob, 0, len(dedup))
	for _, j := range dedup {
		if !vecindex.HasHash(s.db, j.docID, info.Model, j.hash) {
			todo = append(todo, j)
		}
	}
	if len(todo) == 0 {
		return
	}
	texts := make([]string, len(todo))
	for i, j := range todo {
		texts[i] = j.text
	}
	// Strict: a provider failure must not be papered over with local
	// vectors (the local fallback vector is already stored); it is retried.
	ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
	vecs, actualInfo, err := s.resolver.EmbedStrict(ectx, texts)
	cancel()
	if err == nil && len(vecs) != len(todo) {
		err = fmt.Errorf("embedder returned %d vectors for %d texts", len(vecs), len(todo))
	}
	if err != nil {
		if ctx.Err() == nil {
			s.retryEmbed(ctx, todo, actualInfo.Model, err)
		}
		return
	}
	if err := s.storeEmbeddings(todo, actualInfo.Model, vecs); err != nil {
		s.logger().Warn("memory: store neural vectors", "model", actualInfo.Model, "count", len(todo), "err", err)
	}
}

func (s *Store) storeEmbeddings(todo []embedJob, model string, vecs [][]float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, j := range todo {
		if err := vecindex.Upsert(tx, j.docID, j.scope, j.kind, model, j.hash, vecs[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// embedRetryDelay is the backoff before retry number attempt (1-based).
func embedRetryDelay(attempt int) time.Duration {
	d := embedRetryBase
	for i := 1; i < attempt && d < embedRetryCap; i++ {
		d *= 2
	}
	return min(d, embedRetryCap)
}

// retryEmbed logs a failed embedding batch and requeues its jobs after an
// exponential backoff; jobs out of attempts are dropped (with a log) for
// ReindexVectors to catch up.
func (s *Store) retryEmbed(ctx context.Context, jobs []embedJob, model string, cause error) {
	var again []embedJob
	dropped := 0
	attempt := 0
	for _, j := range jobs {
		j.attempts++
		if j.attempts >= embedMaxAttempts {
			dropped++
			continue
		}
		attempt = max(attempt, j.attempts)
		again = append(again, j)
	}
	log := s.logger()
	if dropped > 0 {
		log.Warn("memory: neural embedding failed; giving up until the next reindex",
			"model", model, "count", dropped, "attempts", embedMaxAttempts, "err", cause)
	}
	if len(again) == 0 {
		return
	}
	delay := embedRetryDelay(attempt)
	log.Warn("memory: neural embedding failed; will retry",
		"model", model, "count", len(again), "attempt", attempt, "retry_in", delay.String(), "err", cause)
	time.AfterFunc(delay, func() {
		if ctx.Err() != nil {
			return
		}
		for _, j := range again {
			s.enqueueEmbed(j)
		}
	})
}

// indexLocalVecTx writes a local hash vector inside tx (microseconds) and returns
// an optional async neural embedJob if a neural embedder is active.
func (s *Store) indexLocalVecTx(tx *sql.Tx, docID, scope, kind, text string) *embedJob {
	if !s.SemanticConfig().AutoIndex || strings.TrimSpace(text) == "" {
		return nil
	}
	hash := vecindex.ContentHash(text)
	ctx := context.Background()
	if s.c != nil {
		ctx = s.c.Context()
	}
	info := s.resolver.ActiveInfo(ctx)
	if info.Mode == "neural" {
		if vecindex.HasHash(tx, docID, info.Model, hash) {
			return nil
		}
		// Keep a local fallback vector immediately if none exists yet,
		// and compute the neural vector asynchronously.
		if !vecindex.HasHash(tx, docID, vecindex.LocalModelID, hash) {
			v := s.resolver.Local().EmbedOne(text)
			_ = vecindex.Upsert(tx, docID, scope, kind, vecindex.LocalModelID, hash, v)
		}
		return &embedJob{docID: docID, scope: scope, kind: kind, text: text, hash: hash}
	}
	if vecindex.HasHash(tx, docID, vecindex.LocalModelID, hash) {
		return nil
	}
	v := s.resolver.Local().EmbedOne(text)
	_ = vecindex.Upsert(tx, docID, scope, kind, vecindex.LocalModelID, hash, v)
	return nil
}

// StartVectorReindex kicks off a non-blocking background reindex of all memory
// and message vectors using the active embedder. Returns true if started.
func (s *Store) StartVectorReindex(onDone func()) bool {
	if !s.reindexing.CompareAndSwap(false, true) {
		return false
	}
	run := func(ctx context.Context) {
		defer func() {
			s.reindexing.Store(false)
			if onDone != nil {
				onDone()
			}
		}()
		_ = s.ReindexVectors(ctx)
	}
	if s.c != nil {
		s.c.Go(run)
	} else {
		go run(context.Background())
	}
	return true
}

// ReindexVectors synchronously rebuilds all memory and message vectors in
// index.sqlite using the active embedder.
func (s *Store) ReindexVectors(ctx context.Context) error {
	// Ensure MEMORY.md files are reflected in docs first.
	for _, a := range s.agents.List() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = s.refreshMemory(a, false)
	}
	var jobs []embedJob

	// Collect memory entries
	mRows, err := s.db.Query(`SELECT agent, text FROM docs WHERE kind = 'memory'`)
	if err != nil {
		return err
	}
	for mRows.Next() {
		var ag, text string
		if mRows.Scan(&ag, &text) == nil && strings.TrimSpace(text) != "" {
			jobs = append(jobs, embedJob{
				docID: memDocID(ag, text),
				scope: ag,
				kind:  "memory",
				text:  text,
				hash:  vecindex.ContentHash(text),
			})
		}
	}
	mRows.Close()

	// Collect session messages grouped by (session, seq)
	type msgKey struct {
		session string
		seq     int64
	}
	msgOrder := []msgKey{}
	msgTexts := map[msgKey]*strings.Builder{}
	sRows, err := s.db.Query(`SELECT session, seq, text FROM docs WHERE kind = 'message' ORDER BY rowid`)
	if err != nil {
		return err
	}
	for sRows.Next() {
		var sess, text string
		var seq int64
		if sRows.Scan(&sess, &seq, &text) == nil && strings.TrimSpace(text) != "" {
			k := msgKey{session: sess, seq: seq}
			b, ok := msgTexts[k]
			if !ok {
				b = &strings.Builder{}
				msgTexts[k] = b
				msgOrder = append(msgOrder, k)
			} else {
				b.WriteByte('\n')
			}
			b.WriteString(text)
		}
	}
	sRows.Close()
	for _, k := range msgOrder {
		text := msgTexts[k].String()
		jobs = append(jobs, embedJob{
			docID: msgDocID(k.session, k.seq),
			scope: k.session,
			kind:  "message",
			text:  text,
			hash:  vecindex.ContentHash(text),
		})
	}

	// Embed in batches
	for start := 0; start < len(jobs); start += embedBatchSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(start+embedBatchSize, len(jobs))
		chunk := jobs[start:end]
		texts := make([]string, len(chunk))
		for i, j := range chunk {
			texts[i] = j.text
		}
		vecs, info, err := s.resolver.Embed(ctx, texts)
		if err != nil || len(vecs) != len(chunk) {
			continue
		}
		s.mu.Lock()
		tx, err := s.db.Begin()
		if err == nil {
			for i, j := range chunk {
				_ = vecindex.Upsert(tx, j.docID, j.scope, j.kind, info.Model, j.hash, vecs[i])
			}
			_ = tx.Commit()
		}
		s.mu.Unlock()
	}
	return nil
}

// ---------------------------------------------------------------- hybrid search

const (
	localMinScoreMemory  float32 = 0.32
	localMinScoreMessage float32 = 0.34
	neuralMinScore       float32 = 0.25
	explicitSemanticMin  float32 = 0.20
)

type queryHitRow struct {
	hit  Hit
	text string
}

func (s *Store) queryWithText(where string, args []any, q string, limit int) ([]queryHitRow, error) {
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)
	scan := func(rows *sql.Rows) ([]queryHitRow, error) {
		defer rows.Close()
		var out []queryHitRow
		for rows.Next() {
			var r queryHitRow
			if err := rows.Scan(&r.hit.Kind, &r.hit.Agent, &r.hit.Session, &r.hit.Seq, &r.hit.Role, &r.hit.Time, &r.hit.Snippet, &r.text); err != nil {
				return nil, err
			}
			r.hit.Snippet = strings.Join(strings.Fields(r.hit.Snippet), " ")
			out = append(out, r)
		}
		return out, rows.Err()
	}
	if hasCJK(q) {
		for _, op := range []string{"AND", "OR"} {
			fts := trigramQuery(q, op)
			if fts == "" {
				break
			}
			rows, err := s.db.Query(`SELECT kind, agent, session, seq, role, time, snippet(docs_tri, 0, '«', '»', '…', 16), docs.text
				FROM docs_tri JOIN docs ON docs.rowid = docs_tri.rowid WHERE docs_tri MATCH ? AND `+where+` ORDER BY docs_tri.rank LIMIT ?`,
				append(append([]any{fts}, args...), limit)...)
			if err != nil {
				return nil, err
			}
			h, err := scan(rows)
			if err != nil {
				return nil, err
			}
			if len(h) > 0 {
				return h, nil
			}
		}
	}
	run := func(fts string) ([]queryHitRow, error) {
		rows, err := s.db.Query(`SELECT kind, agent, session, seq, role, time, snippet(docs, 0, '«', '»', '…', 16), text
			FROM docs WHERE docs MATCH ? AND `+where+` ORDER BY rank LIMIT ?`, append(append([]any{fts}, args...), limit)...)
		if err != nil {
			return nil, err
		}
		return scan(rows)
	}
	var hits []queryHitRow
	for _, op := range []string{"AND", "OR"} {
		fts := ftsQuery(q, op)
		if fts == "" {
			break
		}
		h, err := run(fts)
		if err != nil {
			return nil, err
		}
		if len(h) > 0 {
			hits = h
			break
		}
	}
	if len(hits) == 0 && strings.TrimSpace(q) != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(q)) + "%"
		rows, err := s.db.Query(`SELECT kind, agent, session, seq, role, time, substr(text, 1, 240), text
			FROM docs WHERE text LIKE ? ESCAPE '\' AND `+where+` ORDER BY rowid DESC LIMIT ?`, append(append([]any{like}, args...), limit)...)
		if err != nil {
			return nil, err
		}
		return scan(rows)
	}
	return hits, nil
}

// logVecErr logs a failed vector search; hybrid search then degrades to
// its lexical half instead of failing.
func (s *Store) logVecErr(err error) {
	if err != nil {
		s.logger().Warn("memory: vector search failed; using lexical results only", "err", err)
	}
}

func (s *Store) embedQueryForSearch(ctx context.Context, q string, preferredKind string) (qVec []float32, info vecindex.Info, ok bool) {
	vecs, active, err := s.resolver.Embed(ctx, []string{q})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return nil, active, false
	}
	// If neural is active, check whether we have indexed vectors for this model yet;
	// if not, fall back to local vectors if available so searches still work immediately.
	if active.Mode == "neural" {
		var n int
		qCount := `SELECT COUNT(*) FROM vectors WHERE model = ?`
		args := []any{active.Model}
		if preferredKind != "" {
			qCount += ` AND kind = ?`
			args = append(args, preferredKind)
		}
		if s.db.QueryRow(qCount, args...).Scan(&n) == nil && n == 0 {
			lv := s.resolver.Local().EmbedOne(q)
			return lv, s.resolver.Local().Info(), true
		}
	}
	return vecs[0], active, true
}

func (s *Store) searchMemoryHybrid(ctx context.Context, agentID, q string, limit int) ([]Hit, error) {
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)
	lexRows, err := s.queryWithText(`kind = 'memory' AND agent = ?`, []any{agentID}, q, limit*2)
	if err != nil {
		return nil, err
	}
	cfg := s.SemanticConfig()
	if !cfg.Enabled || strings.TrimSpace(q) == "" || cfg.Alpha <= 0 {
		out := make([]Hit, 0, min(len(lexRows), limit))
		for i := 0; i < len(lexRows) && i < limit; i++ {
			h := lexRows[i].hit
			h.MatchMode = "lexical"
			out = append(out, h)
		}
		return out, nil
	}

	qVec, info, ok := s.embedQueryForSearch(ctx, q, "memory")
	if !ok {
		out := make([]Hit, 0, min(len(lexRows), limit))
		for i := 0; i < len(lexRows) && i < limit; i++ {
			out = append(out, lexRows[i].hit)
		}
		return out, nil
	}
	minScore := localMinScoreMemory
	if info.Mode == "neural" {
		minScore = neuralMinScore
	}
	vecHits, err := vecindex.Search(s.db, agentID, "memory", info.Model, qVec, max(limit*2, 20), minScore)
	if err != nil {
		return nil, err
	}

	lexIDs := make([]string, 0, len(lexRows))
	byID := make(map[string]Hit, len(lexRows))
	for _, r := range lexRows {
		id := memDocID(agentID, r.text)
		if _, exists := byID[id]; !exists {
			lexIDs = append(lexIDs, id)
			byID[id] = r.hit
		}
	}

	fused := vecindex.RRFMerge(lexIDs, vecHits, cfg.Alpha, limit)
	if len(fused) == 0 {
		return nil, nil
	}

	// Hydrate any pure-semantic memory hits from docs.
	needHydrate := false
	for _, f := range fused {
		if _, ok := byID[f.ID]; !ok {
			needHydrate = true
			break
		}
	}
	if needHydrate {
		rows, err := s.db.Query(`SELECT seq, text FROM docs WHERE kind = 'memory' AND agent = ?`, agentID)
		if err == nil {
			for rows.Next() {
				var seq int64
				var text string
				if rows.Scan(&seq, &text) == nil {
					id := memDocID(agentID, text)
					if _, exists := byID[id]; !exists {
						byID[id] = Hit{
							Kind:    "memory",
							Agent:   agentID,
							Seq:     seq,
							Role:    "memory",
							Snippet: textutil.TruncateBytes(strings.Join(strings.Fields(text), " "), 240),
						}
					}
				}
			}
			rows.Close()
		}
	}

	out := make([]Hit, 0, len(fused))
	for _, f := range fused {
		h, ok := byID[f.ID]
		if !ok {
			continue
		}
		h.Score = f.Score
		h.MatchMode = f.MatchMode
		out = append(out, h)
	}
	return out, nil
}

func (s *Store) searchHistoryHybrid(ctx context.Context, agentID, q, sessionID string, limit int) ([]Hit, error) {
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)
	where := `kind = 'message' AND session IN (SELECT session FROM session_agents WHERE agent = ?)`
	args := []any{agentID}
	if sessionID != "" {
		where += ` AND session = ?`
		args = append(args, sessionID)
	}
	lexRows, err := s.queryWithText(where, args, q, limit*2)
	if err != nil {
		return nil, err
	}
	cfg := s.SemanticConfig()
	if !cfg.Enabled || strings.TrimSpace(q) == "" || cfg.Alpha <= 0 {
		out := make([]Hit, 0, min(len(lexRows), limit))
		for i := 0; i < len(lexRows) && i < limit; i++ {
			h := lexRows[i].hit
			h.MatchMode = "lexical"
			out = append(out, h)
		}
		return out, nil
	}

	allowedSessions := s.agentSessions(agentID, sessionID)
	if len(allowedSessions) == 0 {
		out := make([]Hit, 0, min(len(lexRows), limit))
		for i := 0; i < len(lexRows) && i < limit; i++ {
			out = append(out, lexRows[i].hit)
		}
		return out, nil
	}

	qVec, info, ok := s.embedQueryForSearch(ctx, q, "message")
	if !ok {
		out := make([]Hit, 0, min(len(lexRows), limit))
		for i := 0; i < len(lexRows) && i < limit; i++ {
			out = append(out, lexRows[i].hit)
		}
		return out, nil
	}
	minScore := localMinScoreMessage
	if info.Mode == "neural" {
		minScore = neuralMinScore
	}
	vecHits, err := vecindex.SearchScopes(s.db, allowedSessions, "message", info.Model, qVec, max(limit*2, 20), minScore)
	if err != nil {
		return nil, err
	}

	lexIDs := make([]string, 0, len(lexRows))
	byID := make(map[string]Hit, len(lexRows))
	// Track all lexical hits per (session, seq) so multi-row events keep their hits cleanly.
	for _, r := range lexRows {
		id := msgDocID(r.hit.Session, r.hit.Seq)
		if _, exists := byID[id]; !exists {
			lexIDs = append(lexIDs, id)
			byID[id] = r.hit
		}
	}

	fused := vecindex.RRFMerge(lexIDs, vecHits, cfg.Alpha, limit)
	if len(fused) == 0 {
		return nil, nil
	}

	out := make([]Hit, 0, len(fused))
	for _, f := range fused {
		h, exists := byID[f.ID]
		if !exists {
			sess, seq, ok := parseMsgDocID(f.ID)
			if !ok {
				continue
			}
			var ag, role, tm, text string
			if err := s.db.QueryRow(`SELECT agent, role, time, text FROM docs WHERE kind = 'message' AND session = ? AND seq = ? ORDER BY rowid LIMIT 1`, sess, seq).Scan(&ag, &role, &tm, &text); err != nil {
				continue
			}
			h = Hit{
				Kind:    "message",
				Agent:   ag,
				Session: sess,
				Seq:     seq,
				Role:    role,
				Time:    tm,
				Snippet: textutil.TruncateBytes(strings.Join(strings.Fields(text), " "), 240),
			}
		}
		h.Score = f.Score
		h.MatchMode = f.MatchMode
		out = append(out, h)
	}
	return out, nil
}

func (s *Store) agentSessions(agentID, sessionID string) []string {
	if sessionID != "" {
		var one string
		if s.db.QueryRow(`SELECT session FROM session_agents WHERE agent = ? AND session = ?`, agentID, sessionID).Scan(&one) == nil {
			return []string{one}
		}
		return nil
	}
	rows, err := s.db.Query(`SELECT session FROM session_agents WHERE agent = ?`, agentID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// HybridSearch executes a configurable lexical / semantic / hybrid search across
// memories and/or conversation history, respecting agent & visibility filters.
func (s *Store) HybridSearch(ctx context.Context, req SearchRequest) ([]HybridHit, error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return []HybridHit{}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "" && kind != "memory" && kind != "message" {
		return nil, fmt.Errorf("invalid kind %q (want memory, message, or empty)", req.Kind)
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	cfg := s.SemanticConfig()
	alpha := cfg.Alpha
	switch mode {
	case "":
		if !cfg.Enabled {
			mode = "lexical"
			alpha = 0
		} else {
			mode = "hybrid"
		}
	case "lexical":
		alpha = 0
	case "semantic":
		alpha = 1
	case "hybrid":
		if alpha <= 0 || alpha >= 1 {
			alpha = 0.5
		}
	default:
		return nil, fmt.Errorf("invalid mode %q (want hybrid, semantic, or lexical)", req.Mode)
	}

	// Determine target agents respecting AllowedAgents.
	var targetAgents []string
	if req.Agent != "" {
		if req.AllowedAgents != nil && !req.AllowedAgents[req.Agent] {
			return []HybridHit{}, nil
		}
		targetAgents = []string{req.Agent}
	} else {
		for _, a := range s.agents.List() {
			if req.AllowedAgents != nil && !req.AllowedAgents[a.ID()] {
				continue
			}
			targetAgents = append(targetAgents, a.ID())
		}
	}

	// Refresh MEMORY.md and drain pending message indexing as needed.
	if kind == "" || kind == "memory" {
		for _, id := range targetAgents {
			if a, ok := s.agents.Get(id); ok {
				_ = s.refreshMemory(a, false)
			}
		}
	}
	if kind == "" || kind == "message" {
		s.syncBrief()
	}

	// Build lexical scope clause and vector scopes.
	var lexWhereParts []string
	var lexArgs []any
	if kind != "" {
		lexWhereParts = append(lexWhereParts, "kind = ?")
		lexArgs = append(lexArgs, kind)
	}
	var allowedSessions []string
	if req.Agent != "" || req.AllowedAgents != nil {
		if len(targetAgents) == 0 {
			return []HybridHit{}, nil
		}
		sessSet := map[string]bool{}
		for _, ag := range targetAgents {
			for _, sid := range s.agentSessions(ag, "") {
				sessSet[sid] = true
			}
		}
		for sid := range sessSet {
			allowedSessions = append(allowedSessions, sid)
		}
		agPH := make([]string, len(targetAgents))
		for i := range targetAgents {
			agPH[i] = "?"
		}
		switch kind {
		case "memory":
			lexWhereParts = append(lexWhereParts, "agent IN ("+strings.Join(agPH, ",")+")")
			for _, ag := range targetAgents {
				lexArgs = append(lexArgs, ag)
			}
		case "message":
			if len(allowedSessions) == 0 {
				return []HybridHit{}, nil
			}
			sPH := make([]string, len(allowedSessions))
			for i := range allowedSessions {
				sPH[i] = "?"
			}
			lexWhereParts = append(lexWhereParts, "session IN ("+strings.Join(sPH, ",")+")")
			for _, sid := range allowedSessions {
				lexArgs = append(lexArgs, sid)
			}
		default:
			if len(allowedSessions) == 0 {
				lexWhereParts = append(lexWhereParts, "(kind = 'memory' AND agent IN ("+strings.Join(agPH, ",")+"))")
				for _, ag := range targetAgents {
					lexArgs = append(lexArgs, ag)
				}
			} else {
				sPH := make([]string, len(allowedSessions))
				for i := range allowedSessions {
					sPH[i] = "?"
				}
				lexWhereParts = append(lexWhereParts,
					"((kind = 'memory' AND agent IN ("+strings.Join(agPH, ",")+")) OR (kind = 'message' AND session IN ("+strings.Join(sPH, ",")+")))")
				for _, ag := range targetAgents {
					lexArgs = append(lexArgs, ag)
				}
				for _, sid := range allowedSessions {
					lexArgs = append(lexArgs, sid)
				}
			}
		}
	}
	lexWhere := "1=1"
	if len(lexWhereParts) > 0 {
		lexWhere = strings.Join(lexWhereParts, " AND ")
	}

	var lexIDs []string
	byID := map[string]HybridHit{}
	if alpha < 1.0 {
		lexRows, err := s.queryWithText(lexWhere, lexArgs, q, limit*2)
		if err != nil {
			return nil, err
		}
		for _, r := range lexRows {
			var docID string
			if r.hit.Kind == "memory" {
				docID = memDocID(r.hit.Agent, r.text)
			} else {
				docID = msgDocID(r.hit.Session, r.hit.Seq)
			}
			if _, exists := byID[docID]; !exists {
				lexIDs = append(lexIDs, docID)
				byID[docID] = HybridHit{
					Kind:    r.hit.Kind,
					Agent:   r.hit.Agent,
					Session: r.hit.Session,
					Seq:     r.hit.Seq,
					Role:    r.hit.Role,
					Time:    r.hit.Time,
					Text:    r.text,
					Snippet: r.hit.Snippet,
				}
			}
		}
	}

	var vecHits []vecindex.VecHit
	if alpha > 0.0 {
		qVec, info, ok := s.embedQueryForSearch(ctx, q, kind)
		if ok {
			var err error
			minScore := localMinScoreMemory
			if info.Mode == "neural" {
				minScore = neuralMinScore
			}
			if mode == "semantic" {
				minScore = explicitSemanticMin
			}
			switch {
			case kind == "memory":
				scopes := targetAgents
				if req.Agent == "" && req.AllowedAgents == nil {
					scopes = nil
				}
				vecHits, err = vecindex.SearchScopes(s.db, scopes, "memory", info.Model, qVec, max(limit*2, 20), minScore)
				s.logVecErr(err)
			case kind == "message":
				scopes := allowedSessions
				if req.Agent == "" && req.AllowedAgents == nil {
					scopes = nil
				} else if len(scopes) == 0 {
					scopes = nil
				}
				if req.Agent == "" && req.AllowedAgents == nil || len(allowedSessions) > 0 {
					vecHits, err = vecindex.SearchScopes(s.db, scopes, "message", info.Model, qVec, max(limit*2, 20), minScore)
					s.logVecErr(err)
				}
			default:
				if req.Agent == "" && req.AllowedAgents == nil {
					vecHits, err = vecindex.Search(s.db, "", "", info.Model, qVec, max(limit*2, 20), minScore)
					s.logVecErr(err)
				} else {
					var combined []vecindex.VecHit
					if len(targetAgents) > 0 {
						mh, err := vecindex.SearchScopes(s.db, targetAgents, "memory", info.Model, qVec, max(limit*2, 20), minScore)
						s.logVecErr(err)
						combined = append(combined, mh...)
					}
					if len(allowedSessions) > 0 {
						sh, err := vecindex.SearchScopes(s.db, allowedSessions, "message", info.Model, qVec, max(limit*2, 20), minScore)
						s.logVecErr(err)
						combined = append(combined, sh...)
					}
					sort.Slice(combined, func(i, j int) bool {
						if combined[i].Score != combined[j].Score {
							return combined[i].Score > combined[j].Score
						}
						return combined[i].DocID < combined[j].DocID
					})
					vecHits = combined
				}
			}
		}
	}

	fused := vecindex.RRFMerge(lexIDs, vecHits, alpha, limit)
	if len(fused) == 0 {
		return []HybridHit{}, nil
	}

	// Hydrate any pure-semantic hits from docs.
	memScopesNeeded := map[string]bool{}
	for _, f := range fused {
		if _, ok := byID[f.ID]; ok {
			continue
		}
		if strings.HasPrefix(f.ID, "mem:") {
			rest := strings.TrimPrefix(f.ID, "mem:")
			if i := strings.LastIndex(rest, ":"); i > 0 {
				memScopesNeeded[rest[:i]] = true
			}
		}
	}
	for ag := range memScopesNeeded {
		rows, err := s.db.Query(`SELECT seq, text FROM docs WHERE kind = 'memory' AND agent = ?`, ag)
		if err != nil {
			continue
		}
		for rows.Next() {
			var seq int64
			var text string
			if rows.Scan(&seq, &text) == nil {
				id := memDocID(ag, text)
				if _, exists := byID[id]; !exists {
					byID[id] = HybridHit{
						Kind:    "memory",
						Agent:   ag,
						Seq:     seq,
						Role:    "memory",
						Text:    text,
						Snippet: textutil.TruncateBytes(strings.Join(strings.Fields(text), " "), 240),
					}
				}
			}
		}
		rows.Close()
	}

	out := make([]HybridHit, 0, len(fused))
	for _, f := range fused {
		h, ok := byID[f.ID]
		if !ok {
			if sess, seq, isMsg := parseMsgDocID(f.ID); isMsg {
				var ag, role, tm, text string
				if err := s.db.QueryRow(`SELECT agent, role, time, text FROM docs WHERE kind = 'message' AND session = ? AND seq = ? ORDER BY rowid LIMIT 1`, sess, seq).Scan(&ag, &role, &tm, &text); err == nil {
					h = HybridHit{
						Kind:    "message",
						Agent:   ag,
						Session: sess,
						Seq:     seq,
						Role:    role,
						Time:    tm,
						Text:    text,
						Snippet: textutil.TruncateBytes(strings.Join(strings.Fields(text), " "), 240),
					}
					ok = true
				}
			}
		}
		if !ok {
			continue
		}
		h.Score = f.Score
		h.MatchMode = f.MatchMode
		out = append(out, h)
	}
	return out, nil
}
