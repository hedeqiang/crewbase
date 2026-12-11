package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/internal/vecindex"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	libEmbedQueueSize = 1024
	libEmbedBatchSize = 32

	libLocalMinScore  float32 = 0.32
	libNeuralMinScore float32 = 0.25
)

type sharedSemanticConfig struct {
	Enabled   bool    `json:"enabled"`
	Model     string  `json:"model"`
	Alpha     float64 `json:"alpha"`
	AutoIndex bool    `json:"autoIndex"`
	Endpoint  string  `json:"endpoint"`
	APIKeyRef string  `json:"apiKeyRef"`
}

func defaultSharedSemanticConfig() sharedSemanticConfig {
	return sharedSemanticConfig{
		Enabled:   true,
		Model:     "",
		Alpha:     0.5,
		AutoIndex: true,
	}
}

type libEmbedJob struct {
	docID string
	scope string
	kind  string
	text  string
	hash  string
}

func libPassageDocID(itemID, passageID int64) string {
	return fmt.Sprintf("lib:%d:%d", itemID, passageID)
}

func libHeadDocID(itemID int64) string {
	return fmt.Sprintf("lib:%d:head", itemID)
}

func parseLibDocID(docID string) (itemID int64, passageID int64, isHead bool, ok bool) {
	rest, found := strings.CutPrefix(docID, "lib:")
	if !found {
		return 0, 0, false, false
	}
	a, b, has := strings.Cut(rest, ":")
	if !has {
		return 0, 0, false, false
	}
	iid, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return 0, 0, false, false
	}
	if b == "head" {
		return iid, 0, true, true
	}
	pid, err := strconv.ParseInt(b, 10, 64)
	if err != nil {
		return 0, 0, false, false
	}
	return iid, pid, false, true
}

func (s *Service) initSemantic() {
	s.semCfg = defaultSharedSemanticConfig()
	s.semCfgPath = filepath.Join(filepath.Dir(s.root), "semantic.json")
	s.resolver = vecindex.NewResolver(nil, vecindex.ResolverConfig{})
	s.embedQueue = make(chan libEmbedJob, libEmbedQueueSize)
}

// attachSemantic wires optional llm.Registry and credentials lookup from the
// kernel context and loads the shared <dataRoot>/semantic.json config.
func (s *Service) attachSemantic(c *kernel.Context, dataRoot string) {
	var llms *llm.Registry
	if c != nil {
		llms, _ = kernel.Lookup[*llm.Registry](c, llm.ServiceKey)
	}
	s.semMu.Lock()
	s.semCtx = c
	if dataRoot != "" {
		s.semCfgPath = filepath.Join(dataRoot, "semantic.json")
	}
	s.resolver = vecindex.NewResolver(llms, vecindex.ResolverConfig{})
	s.semCfgMtime = time.Time{}
	s.semMu.Unlock()
	s.reloadSemanticConfig()
}

// SetSemanticResolver replaces the vector embedder resolver (for tests or custom wiring).
func (s *Service) SetSemanticResolver(r *vecindex.Resolver) {
	s.semMu.Lock()
	s.resolver = r
	s.semCustom = true
	s.semMu.Unlock()
}

func (s *Service) reloadSemanticConfig() sharedSemanticConfig {
	s.semMu.Lock()
	defer s.semMu.Unlock()
	if s.semCustom || s.semCfgPath == "" {
		return s.semCfg
	}
	fi, err := os.Stat(s.semCfgPath)
	if err != nil {
		return s.semCfg
	}
	if !fi.ModTime().Equal(s.semCfgMtime) {
		if b, err := os.ReadFile(s.semCfgPath); err == nil {
			cfg := defaultSharedSemanticConfig()
			if json.Unmarshal(b, &cfg) == nil {
				if cfg.Alpha < 0 {
					cfg.Alpha = 0
				}
				if cfg.Alpha > 1 {
					cfg.Alpha = 1
				}
				s.semCfg = cfg
				s.semCfgMtime = fi.ModTime()
				s.resolver.SetConfig(vecindex.ResolverConfig{
					ModelRef: cfg.Model,
					Endpoint: strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/"),
					KeyFunc:  s.keyResolverFor(cfg.APIKeyRef),
				})
			}
		}
	}
	return s.semCfg
}

func (s *Service) keyResolverFor(ref string) func(ctx context.Context) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	c := s.semCtx
	return func(ctx context.Context) (string, error) {
		if name, ok := strings.CutPrefix(ref, "env:"); ok {
			return os.Getenv(name), nil
		}
		if c == nil {
			return "", errors.New("credentials service unavailable")
		}
		cs, ok := kernel.Lookup[*credentials.Service](c, credentials.ServiceKey)
		if !ok {
			return "", errors.New("credentials service unavailable")
		}
		return cs.Resolve(ctx, ref)
	}
}

func (s *Service) getResolver() *vecindex.Resolver {
	s.semMu.RLock()
	defer s.semMu.RUnlock()
	return s.resolver
}

func (s *Service) indexVecTx(tx *sql.Tx, docID, scope, kind, text string) *libEmbedJob {
	cfg := s.reloadSemanticConfig()
	if !cfg.AutoIndex || strings.TrimSpace(text) == "" {
		return nil
	}
	r := s.getResolver()
	if r == nil {
		return nil
	}
	hash := vecindex.ContentHash(text)
	info := r.ActiveInfo(context.Background())
	if info.Mode == "neural" {
		if vecindex.HasHash(tx, docID, info.Model, hash) {
			return nil
		}
		if !vecindex.HasHash(tx, docID, vecindex.LocalModelID, hash) {
			v := r.Local().EmbedOne(text)
			_ = vecindex.Upsert(tx, docID, scope, kind, vecindex.LocalModelID, hash, v)
		}
		return &libEmbedJob{docID: docID, scope: scope, kind: kind, text: text, hash: hash}
	}
	if vecindex.HasHash(tx, docID, vecindex.LocalModelID, hash) {
		return nil
	}
	v := r.Local().EmbedOne(text)
	_ = vecindex.Upsert(tx, docID, scope, kind, vecindex.LocalModelID, hash, v)
	return nil
}

func (s *Service) enqueueEmbed(job libEmbedJob) {
	if s.embedQueue == nil || job.docID == "" || strings.TrimSpace(job.text) == "" {
		return
	}
	select {
	case s.embedQueue <- job:
	default:
	}
}

func (s *Service) embedWorker(ctx context.Context) {
	batch := make([]libEmbedJob, 0, libEmbedBatchSize)
	for {
		select {
		case <-ctx.Done():
			return
		case first := <-s.embedQueue:
			batch = append(batch[:0], first)
			for len(batch) < libEmbedBatchSize {
				select {
				case next := <-s.embedQueue:
					batch = append(batch, next)
				default:
					goto flush
				}
			}
		flush:
			s.processEmbedBatch(ctx, batch)
		}
	}
}

func (s *Service) processEmbedBatch(ctx context.Context, batch []libEmbedJob) {
	cfg := s.reloadSemanticConfig()
	if len(batch) == 0 || !cfg.AutoIndex {
		return
	}
	r := s.getResolver()
	if r == nil {
		return
	}
	info := r.ActiveInfo(ctx)
	todo := make([]libEmbedJob, 0, len(batch))
	seen := map[string]bool{}
	for _, j := range batch {
		if seen[j.docID] {
			continue
		}
		seen[j.docID] = true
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
	ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
	vecs, actualInfo, err := r.Embed(ectx, texts)
	cancel()
	if err != nil || len(vecs) != len(todo) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for i, j := range todo {
		_ = vecindex.Upsert(tx, j.docID, j.scope, j.kind, actualInfo.Model, j.hash, vecs[i])
	}
	_ = tx.Commit()
}

// ReindexVectors computes and stores vectors for all library items and passages
// using the currently active embedder.
func (s *Service) ReindexVectors(ctx context.Context) error {
	s.reloadSemanticConfig()
	r := s.getResolver()
	if r == nil {
		return nil
	}
	var jobs []libEmbedJob

	// Collect all passages
	pRows, err := s.db.Query(`SELECT p.id, p.item, i.team, p.body FROM passages p JOIN items i ON i.id = p.item`)
	if err != nil {
		return err
	}
	for pRows.Next() {
		var pid, iid int64
		var team, body string
		if pRows.Scan(&pid, &iid, &team, &body) == nil && strings.TrimSpace(body) != "" {
			jobs = append(jobs, libEmbedJob{
				docID: libPassageDocID(iid, pid),
				scope: team,
				kind:  "passage",
				text:  body,
				hash:  vecindex.ContentHash(body),
			})
		}
	}
	pRows.Close()

	// Collect item heads
	iRows, err := s.db.Query(`SELECT ` + cols + ` FROM items`)
	if err != nil {
		return err
	}
	var items []Item
	for iRows.Next() {
		if it, err := scanItem(iRows); err == nil {
			items = append(items, it)
		}
	}
	iRows.Close()
	for _, it := range items {
		head := s.headOf(it)
		if strings.TrimSpace(head) == "" {
			continue
		}
		jobs = append(jobs, libEmbedJob{
			docID: libHeadDocID(it.ID),
			scope: it.Team,
			kind:  "head",
			text:  head,
			hash:  vecindex.ContentHash(head),
		})
	}

	for start := 0; start < len(jobs); start += libEmbedBatchSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(start+libEmbedBatchSize, len(jobs))
		chunk := jobs[start:end]
		texts := make([]string, len(chunk))
		for i, j := range chunk {
			texts[i] = j.text
		}
		vecs, info, err := r.Embed(ctx, texts)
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

// ---------------------------------------------------------------- semantic search fusion

type semItemMatch struct {
	item      Item
	passageID int64
	isHead    bool
	score     float32
}

func (s *Service) fuseWithSemantic(ctx context.Context, v Viewer, q string, lexHits []Hit, limit int) []Hit {
	cfg := s.reloadSemanticConfig()
	if !cfg.Enabled || cfg.Alpha <= 0 || strings.TrimSpace(q) == "" {
		return lexHits
	}
	r := s.getResolver()
	if r == nil {
		return lexHits
	}
	vecs, info, err := r.Embed(ctx, []string{q})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return lexHits
	}
	qVec := vecs[0]
	team := agent.TeamOf(v.Team)

	// If neural is active but vectors haven't been indexed for that model yet,
	// fall back to local vectors so search still works immediately.
	if info.Mode == "neural" {
		var n int
		if s.rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM vectors WHERE scope = ? AND model = ?`, team, info.Model).Scan(&n) == nil && n == 0 {
			qVec = r.Local().EmbedOne(q)
			info = r.Local().Info()
		}
	}

	minScore := libLocalMinScore
	if info.Mode == "neural" {
		minScore = libNeuralMinScore
	}
	rawVecs, err := vecindex.Search(s.rdb, team, "", info.Model, qVec, max(limit*4, 40), minScore)
	if err != nil || len(rawVecs) == 0 {
		return lexHits
	}

	// Collapse passage/head matches per item, enforcing Viewer privacy.
	bestByItem := map[int64]semItemMatch{}
	for _, vh := range rawVecs {
		iid, pid, isHead, ok := parseLibDocID(vh.DocID)
		if !ok {
			continue
		}
		if cur, exists := bestByItem[iid]; exists && cur.score >= vh.Score {
			continue
		}
		it, err := s.getFrom(ctx, s.rdb, iid)
		if err != nil || !v.sees(it) {
			continue
		}
		bestByItem[iid] = semItemMatch{item: it, passageID: pid, isHead: isHead, score: vh.Score}
	}
	if len(bestByItem) == 0 {
		return lexHits
	}

	semHits := make([]vecindex.VecHit, 0, len(bestByItem))
	for iid, m := range bestByItem {
		semHits = append(semHits, vecindex.VecHit{
			DocID: strconv.FormatInt(iid, 10),
			Scope: team,
			Kind:  "item",
			Score: m.score,
		})
	}
	sort.Slice(semHits, func(i, j int) bool {
		if semHits[i].Score != semHits[j].Score {
			return semHits[i].Score > semHits[j].Score
		}
		return semHits[i].DocID < semHits[j].DocID
	})

	lexIDs := make([]string, 0, len(lexHits))
	lexByID := make(map[string]Hit, len(lexHits))
	for _, h := range lexHits {
		id := strconv.FormatInt(h.ID, 10)
		if _, exists := lexByID[id]; !exists {
			lexIDs = append(lexIDs, id)
			lexByID[id] = h
		}
	}

	fused := vecindex.RRFMerge(lexIDs, semHits, cfg.Alpha, limit)
	if len(fused) == 0 {
		return lexHits
	}

	out := make([]Hit, 0, len(fused))
	for _, f := range fused {
		if h, ok := lexByID[f.ID]; ok {
			out = append(out, h)
			continue
		}
		iid, err := strconv.ParseInt(f.ID, 10, 64)
		if err != nil {
			continue
		}
		m, ok := bestByItem[iid]
		if !ok {
			continue
		}
		h := Hit{Item: m.item}
		if !m.isHead && m.passageID > 0 {
			var p Passage
			var body string
			if s.rdb.QueryRowContext(ctx, `SELECT start, heading, body FROM passages WHERE id = ?`, m.passageID).Scan(&p.Start, &p.Heading, &body) == nil {
				h.Passage = &p
				snip := body
				if i := strings.Index(snip, "\n"); i >= 0 && strings.HasPrefix(p.Heading+"\n", snip[:i+1]) {
					snip = snip[i+1:]
				}
				snip = strings.TrimSpace(snip)
				if r := []rune(snip); len(r) > 220 {
					snip = string(r[:220]) + "…"
				}
				h.Snippet = snip
			}
		} else if sum, _ := s.summaryOf(ctx, m.item.ID); sum != "" {
			h.Snippet, h.BySummary = sum, true
		} else if m.item.Note != "" {
			h.Snippet = m.item.Note
		}
		out = append(out, h)
	}
	return out
}
