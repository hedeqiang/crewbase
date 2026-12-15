package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/internal/semantic"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/internal/vecindex"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	semanticVaultRef = "vault:crewbase/memory-semantic"
	embedQueueSize   = 2048
)

// Retry policy of failed background neural embeddings: a failed job is
// requeued after embedRetryBase·2^(attempt-1) (capped at embedRetryCap) up
// to embedMaxAttempts times; after that ReindexVectors catches it up.
const (
	embedRetryBase   = 5 * time.Second
	embedRetryCap    = 5 * time.Minute
	embedMaxAttempts = 5
)

// SemanticConfig is shared with the library through semantic.json.
type SemanticConfig = semantic.Config

// SemanticStatus reports the live embedding engine and vector index state.
type SemanticStatus struct {
	Mode          string         `json:"mode"`  // "neural" | "local"
	Model         string         `json:"model"` // active model ref
	Dim           int            `json:"dim"`
	Indexed       int            `json:"indexed"`
	ByModel       map[string]int `json:"byModel"`
	Reindexing    bool           `json:"reindexing"`
	ReindexFailed bool           `json:"reindexFailed,omitempty"`
	Providers     []string       `json:"providers,omitempty"` // registered llm.Embedder provider IDs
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
	Session       string          `json:"-"` // optional session restriction for history_search
	AllowedAgents map[string]bool `json:"-"` // nil = unrestricted
}

// HybridHit is one result returned by HybridSearch.
type HybridHit struct {
	Hit
	Text string `json:"text"`
}

func (h HybridHit) docID() string {
	if h.Kind == "memory" {
		return memDocID(h.Agent, h.Text)
	}
	return msgDocID(h.Session, h.Seq)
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
	return filepath.Join(s.cfg.Root, semantic.File)
}

func (s *Store) initSemantic() {
	s.semCfg, _ = semantic.Load(s.semanticConfigPath())
	s.resolver = semantic.NewResolver(s.c, s.semCfg.ResolverConfig(s.c))
	s.embedQueue = make(vecindex.Queue, embedQueueSize)
}

// SemanticConfig returns a copy of the current semantic search configuration.
func (s *Store) SemanticConfig() SemanticConfig {
	s.semMu.RLock()
	defer s.semMu.RUnlock()
	return s.semCfg
}

// A saved credential belongs to its endpoint, including during an unsaved probe.
func (s *Store) prepareSemanticConfig(cfg SemanticConfig) (SemanticConfig, error) {
	cfg, err := cfg.Normalize()
	if cfg.APIKeyRef != "" {
		saved := s.SemanticConfig()
		if cfg.Endpoint != saved.Endpoint && cfg.APIKeyRef == saved.APIKeyRef {
			cfg.APIKeyRef = ""
		}
	}
	return cfg, err
}

// SetSemanticConfig validates, atomically persists, and applies cfg.
// If apiKey is non-empty, it is stored in the credentials vault (never in JSON).
// Returns modelChanged=true if the active embedding model or endpoint changed.
func (s *Store) SetSemanticConfig(cfg SemanticConfig, apiKey string) (modelChanged bool, err error) {
	cfg, err = s.prepareSemanticConfig(cfg)
	if err != nil {
		return false, err
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey != "" {
		if s.c == nil {
			return false, errors.New("credentials service unavailable; cannot store API key")
		}
		cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
		if !ok {
			return false, errors.New("credentials service unavailable; cannot store API key")
		}
		if err := cs.Set(semanticVaultRef, apiKey); err != nil {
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
	s.resolver.SetConfig(cfg.ResolverConfig(s.c))
	s.semMu.Unlock()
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
		Mode:          info.Mode,
		Model:         info.Model,
		Dim:           info.Dim,
		Indexed:       total,
		ByModel:       byModel,
		Reindexing:    s.reindexing.Load(),
		ReindexFailed: s.reindexFailed.Load(),
		Providers:     s.resolver.EmbedderProviders(),
	}
}

// AvailableSemanticModels lists all discovered embedding models plus local/hash-256.
func (s *Store) AvailableSemanticModels(ctx context.Context) []vecindex.AvailableModel {
	return s.resolver.AvailableModels(ctx)
}

func (s *Store) probeSemantic(ctx context.Context, cfg SemanticConfig, apiKey string) SemanticTestResult {
	rcfg := cfg.ResolverConfig(s.c)
	apiKey = strings.TrimSpace(apiKey)
	if apiKey != "" {
		rcfg.KeyFunc = func(context.Context) (string, error) { return apiKey, nil }
	}
	r := semantic.NewResolver(s.c, rcfg)
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	t0 := time.Now()
	_, info, err := r.EmbedStrict(tctx, []string{"Crewbase semantic memory test 语义向量测试"})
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
	return SemanticTestResult{
		OK:    true,
		Mode:  info.Mode,
		Model: info.Model,
		Dim:   info.Dim,
		Ms:    ms,
	}
}

// ---------------------------------------------------------------- async vector indexing

func (s *Store) embedWorker(ctx context.Context) {
	for batch := range s.embedQueue.Batches(ctx, s.db) {
		if !s.SemanticConfig().AutoIndex {
			continue
		}
		err := s.resolver.IndexPending(ctx, s.db, &s.mu, batch)
		if err == nil || ctx.Err() != nil {
			continue
		}
		if failure, ok := errors.AsType[*vecindex.EmbedError](err); ok {
			s.retryEmbed(ctx, batch, failure.Model, failure.Err)
		} else {
			s.logger().Warn("memory: store neural vectors", "count", len(batch), "err", err)
		}
	}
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
func (s *Store) retryEmbed(ctx context.Context, jobs []vecindex.Document, model string, cause error) {
	var again []vecindex.Document
	dropped := 0
	attempt := 0
	for _, j := range jobs {
		j.Attempts++
		if j.Attempts >= embedMaxAttempts {
			dropped++
			continue
		}
		attempt = max(attempt, j.Attempts)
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
			s.embedQueue.Enqueue(j)
		}
	})
}

func (s *Store) indexLocalVecTx(tx *sql.Tx, docID, scope, kind, text string) *vecindex.Document {
	if !s.SemanticConfig().AutoIndex {
		return nil
	}
	return s.resolver.Stage(s.context(), tx, vecindex.Document{ID: docID, Scope: scope, Kind: kind, Text: text})
}

// StartVectorReindex kicks off a non-blocking background reindex of all memory
// and message vectors using the active embedder. Returns true if started.
func (s *Store) StartVectorReindex(onDone func()) bool {
	if !s.reindexing.CompareAndSwap(false, true) {
		return false
	}
	s.reindexFailed.Store(false)
	run := func(ctx context.Context) {
		defer func() {
			s.reindexing.Store(false)
			if onDone != nil {
				onDone()
			}
		}()
		if err := s.ReindexVectors(ctx); err != nil {
			s.reindexFailed.Store(true)
			s.logger().Warn("memory: reindex vectors", "err", err)
		}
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
	for _, a := range s.agents.List() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.syncMemoryFile(a, true, false); err != nil {
			return err
		}
	}
	docs, err := s.vectorDocuments(ctx)
	if err != nil {
		return err
	}
	return s.resolver.Reindex(ctx, s.db, &s.mu, docs)
}

// One message can span several FTS rows. Fold its parts in their original
// order, and close the cursor before opening a vector write transaction.
func (s *Store) vectorDocuments(ctx context.Context) ([]vecindex.Document, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, agent, session, seq, group_concat(text, char(10) ORDER BY rowid)
		FROM docs WHERE kind IN ('memory','message') GROUP BY kind, agent, session, seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []vecindex.Document
	for rows.Next() {
		var h HybridHit
		if err := rows.Scan(&h.Kind, &h.Agent, &h.Session, &h.Seq, &h.Text); err != nil {
			return nil, err
		}
		scope := h.Agent
		if h.Kind == "message" {
			scope = h.Session
		}
		docs = append(docs, vecindex.Document{ID: h.docID(), Scope: scope, Kind: h.Kind, Text: h.Text})
	}
	return docs, rows.Err()
}

// ---------------------------------------------------------------- hybrid search

const (
	localMinScoreMemory  float32 = 0.32
	localMinScoreMessage float32 = 0.34
	neuralMinScore       float32 = 0.25
	explicitSemanticMin  float32 = 0.20
)

func (s *Store) queryWithText(ctx context.Context, where string, args []any, q string, limit int) ([]HybridHit, error) {
	limit = min(limit, 50)
	run := func(statement, term string) ([]HybridHit, error) {
		rows, err := s.db.QueryContext(ctx, statement, append(append([]any{term}, args...), limit)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []HybridHit
		for rows.Next() {
			var r HybridHit
			if err := rows.Scan(&r.Kind, &r.Agent, &r.Session, &r.Seq, &r.Role, &r.Time, &r.Snippet, &r.Text); err != nil {
				return nil, err
			}
			r.Snippet = strings.Join(strings.Fields(r.Snippet), " ")
			out = append(out, r)
		}
		return out, rows.Err()
	}
	search := func(stmt string, match func(string, string) string) ([]HybridHit, error) {
		all := match(q, "AND")
		if all == "" {
			return nil, nil
		}
		hits, err := run(stmt, all)
		if err != nil || len(hits) > 0 {
			return hits, err
		}
		if any := match(q, "OR"); any != all {
			return run(stmt, any)
		}
		return nil, nil
	}
	if textutil.HasCJK(q) {
		hits, err := search(`SELECT kind, agent, session, seq, role, time, snippet(docs_tri, 0, '«', '»', '…', 16), docs.text
			FROM docs_tri JOIN docs ON docs.rowid = docs_tri.rowid WHERE docs_tri MATCH ? AND `+where+` ORDER BY docs_tri.rank LIMIT ?`, textutil.TrigramQuery)
		if err != nil || len(hits) > 0 {
			return hits, err
		}
	}
	hits, err := search(`SELECT kind, agent, session, seq, role, time, snippet(docs, 0, '«', '»', '…', 16), text
		FROM docs WHERE docs MATCH ? AND `+where+` ORDER BY rank LIMIT ?`, textutil.FTSQuery)
	if err != nil || len(hits) > 0 {
		return hits, err
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	return run(`SELECT kind, agent, session, seq, role, time, substr(text, 1, 240), text
		FROM docs WHERE text LIKE ? ESCAPE '\' AND `+where+` ORDER BY rowid DESC LIMIT ?`, like)
}

// Agent tools only expose snippets. An absent agent must never widen a tool
// request to the unrestricted scope supported by the desktop panel.
func (s *Store) searchAgent(ctx context.Context, req SearchRequest) ([]Hit, error) {
	if req.Agent == "" {
		return nil, nil
	}
	if req.Limit <= 0 {
		req.Limit = 10
	}
	matches, err := s.HybridSearch(ctx, req)
	if err != nil {
		return nil, err
	}
	hits := make([]Hit, len(matches))
	for i, m := range matches {
		hits[i] = m.Hit
		// A trigram snippet may cut the answer off even on a short memory line.
		if m.Kind == "memory" && len(m.Text) <= 240 {
			hits[i].Snippet = m.Text
		}
	}
	return hits, nil
}

type searchScope struct {
	kind string
	ids  []string // nil only for unrestricted searches
}

// Use the same permitted agents and sessions for the FTS and vector indexes.
// Empty restricted sets must be omitted: SearchScopes treats no IDs as all IDs.
func (s *Store) searchScopes(ctx context.Context, req SearchRequest) ([]searchScope, error) {
	restricted := req.Agent != "" || req.AllowedAgents != nil
	var agents []string
	if req.Agent != "" {
		if req.AllowedAgents != nil && !req.AllowedAgents[req.Agent] {
			return nil, nil
		}
		agents = []string{req.Agent}
	} else {
		for _, a := range s.agents.List() {
			if !restricted || req.AllowedAgents[a.ID()] {
				agents = append(agents, a.ID())
			}
		}
	}
	if restricted && len(agents) == 0 {
		return nil, nil
	}
	var scopes []searchScope
	if req.Kind != "message" {
		for _, id := range agents {
			if a, ok := s.agents.Get(id); ok {
				if err := s.refreshMemory(a, false); err != nil {
					return nil, err
				}
			}
		}
		if restricted {
			scopes = append(scopes, searchScope{"memory", agents})
		}
	}
	if req.Kind != "memory" {
		s.syncBrief()
		if restricted {
			where, args := inClause("agent", agents)
			if req.Session != "" {
				where += " AND session = ?"
				args = append(args, req.Session)
			}
			rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT session FROM session_agents WHERE "+where, args...)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var sessions []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return nil, err
				}
				sessions = append(sessions, id)
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			if len(sessions) > 0 {
				scopes = append(scopes, searchScope{"message", sessions})
			}
		}
	}
	if !restricted {
		return []searchScope{{kind: req.Kind}}, nil
	}
	return scopes, nil
}

func inClause(column string, ids []string) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return column + " IN (?" + strings.Repeat(",?", len(ids)-1) + ")", args
}

func lexicalFilter(scopes []searchScope) (string, []any) {
	var clauses []string
	var args []any
	for _, scope := range scopes {
		if scope.kind == "" {
			return "1=1", nil
		}
		clause := "kind = ?"
		args = append(args, scope.kind)
		if len(scope.ids) > 0 {
			column := "agent"
			if scope.kind == "message" {
				column = "session"
			}
			where, ids := inClause(column, scope.ids)
			clause += " AND " + where
			args = append(args, ids...)
		}
		clauses = append(clauses, clause)
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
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

	req.Kind = kind
	if req.Session != "" && (kind != "message" || req.Agent == "") {
		return nil, errors.New("a session filter requires a message search for one agent")
	}
	scopes, err := s.searchScopes(ctx, req)
	if err != nil || len(scopes) == 0 {
		return []HybridHit{}, err
	}

	var lexIDs []string
	byID := map[string]HybridHit{}
	if alpha < 1 {
		where, args := lexicalFilter(scopes)
		rows, err := s.queryWithText(ctx, where, args, q, limit*2)
		if err != nil {
			return nil, err
		}
		for _, h := range rows {
			id := h.docID()
			if _, exists := byID[id]; !exists {
				lexIDs = append(lexIDs, id)
				byID[id] = h
			}
		}
	}

	var vecHits []vecindex.VecHit
	if alpha > 0 {
		vecHits, err = s.vectorSearch(ctx, scopes, q, kind, mode, limit)
		if err != nil {
			if alpha == 1 || ctx.Err() != nil {
				return nil, err
			}
			s.logger().Warn("memory: vector search failed; using lexical results only", "err", err)
		}
	}

	fused := vecindex.RRFMerge(lexIDs, vecHits, alpha, limit)
	if len(fused) == 0 {
		return []HybridHit{}, nil
	}

	if err := s.loadVectorHits(ctx, fused, byID); err != nil {
		return nil, err
	}
	out := make([]HybridHit, 0, len(fused))
	for _, f := range fused {
		if h, ok := byID[f.ID]; ok {
			h.Score = f.Score
			h.MatchMode = f.MatchMode
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Store) vectorSearch(ctx context.Context, scopes []searchScope, q, kind, mode string, limit int) ([]vecindex.VecHit, error) {
	var id string
	if len(scopes) == 1 && len(scopes[0].ids) == 1 {
		id = scopes[0].ids[0]
	}
	qVec, info, err := s.resolver.QueryVector(ctx, s.db, q, id, kind)
	if err != nil {
		return nil, err
	}
	var vecHits []vecindex.VecHit
	for _, scope := range scopes {
		minScore := localMinScoreMemory
		switch {
		case mode == "semantic":
			minScore = explicitSemanticMin
		case info.Mode == "neural":
			minScore = neuralMinScore
		case scope.kind == "message":
			minScore = localMinScoreMessage
		}
		hits, err := vecindex.SearchScopes(s.db, scope.ids, scope.kind, info.Model, qVec, max(limit*2, 20), minScore)
		if err != nil {
			return nil, err
		}
		vecHits = append(vecHits, hits...)
	}
	if len(scopes) > 1 {
		sort.Slice(vecHits, func(i, j int) bool {
			if vecHits[i].Score != vecHits[j].Score {
				return vecHits[i].Score > vecHits[j].Score
			}
			return vecHits[i].DocID < vecHits[j].DocID
		})
	}
	return vecHits, nil
}

// The metadata columns in docs are unindexed. Fetch all vector-only matches
// in one scan, keeping FTS snippets and the rank order from the merge.
func (s *Store) loadVectorHits(ctx context.Context, fused []vecindex.FusedHit, byID map[string]HybridHit) error {
	var agents, pairs, clauses []string
	var args []any
	wanted := make(map[string]bool)
	for _, f := range fused {
		if _, ok := byID[f.ID]; ok {
			continue
		}
		wanted[f.ID] = true
		if rest, ok := strings.CutPrefix(f.ID, "mem:"); ok {
			if i := strings.LastIndexByte(rest, ':'); i > 0 {
				agents = append(agents, rest[:i])
			}
		} else if sess, seq, ok := parseMsgDocID(f.ID); ok {
			pairs = append(pairs, "(?,?)")
			args = append(args, sess, seq)
		}
	}
	if len(pairs) > 0 {
		clauses = append(clauses, "kind = 'message' AND (session,seq) IN (VALUES "+strings.Join(pairs, ",")+")")
	}
	if len(agents) > 0 {
		where, ids := inClause("agent", agents)
		clauses = append(clauses, "kind = 'memory' AND "+where)
		args = append(args, ids...)
	}
	if len(clauses) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT kind, agent, session, seq, role, time, text FROM docs WHERE `+strings.Join(clauses, " OR ")+" ORDER BY rowid", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h HybridHit
		if err := rows.Scan(&h.Kind, &h.Agent, &h.Session, &h.Seq, &h.Role, &h.Time, &h.Text); err != nil {
			return err
		}
		id := h.docID()
		if wanted[id] {
			h.Snippet = textutil.TruncateBytes(strings.Join(strings.Fields(h.Text), " "), 240)
			byID[id] = h
			delete(wanted, id)
		}
	}
	return rows.Err()
}
