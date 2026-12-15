package library

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/internal/semantic"
	"github.com/hedeqiang/crewbase/internal/vecindex"
)

const (
	libEmbedQueueSize = 1024

	libLocalMinScore  float32 = 0.32
	libNeuralMinScore float32 = 0.25
)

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

func (s *Service) reloadSemanticConfig() semantic.Config {
	s.semMu.Lock()
	defer s.semMu.Unlock()
	fi, err := os.Stat(s.semCfgPath)
	if err == nil && !fi.ModTime().Equal(s.semCfgMtime) {
		if cfg, err := semantic.Load(s.semCfgPath); err == nil {
			s.resolver.SetConfig(cfg.ResolverConfig(s.semCtx))
			s.semCfg, s.semCfgMtime = cfg, fi.ModTime()
		}
	}
	return s.semCfg
}

func (s *Service) indexVecTx(tx *sql.Tx, docID, scope, kind, text string) *vecindex.Document {
	if !s.reloadSemanticConfig().AutoIndex {
		return nil
	}
	return s.resolver.Stage(context.Background(), tx, vecindex.Document{ID: docID, Scope: scope, Kind: kind, Text: text})
}

func (s *Service) embedWorker(ctx context.Context) {
	for batch := range s.embedQueue.Batches(ctx, s.db) {
		if !s.reloadSemanticConfig().AutoIndex {
			continue
		}
		if err := s.resolver.IndexPending(ctx, s.db, &s.mu, batch); err != nil && ctx.Err() == nil {
			slog.Warn("library: index vectors", "err", err)
		}
	}
}

// ReindexVectors computes and stores vectors for all library items and passages
// using the currently active embedder.
func (s *Service) ReindexVectors(ctx context.Context) error {
	s.reloadSemanticConfig()
	docs, err := s.vectorDocuments(ctx)
	if err != nil {
		return err
	}
	return s.resolver.Reindex(ctx, s.db, &s.mu, docs)
}

func (s *Service) vectorDocuments(ctx context.Context) ([]vecindex.Document, error) {
	var docs []vecindex.Document
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.item, i.team, p.body FROM passages p JOIN items i ON i.id = p.item`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid, iid int64
		var team, body string
		if err := rows.Scan(&pid, &iid, &team, &body); err != nil {
			return nil, err
		}
		if strings.TrimSpace(body) != "" {
			docs = append(docs, vecindex.Document{ID: libPassageDocID(iid, pid), Scope: team, Kind: "passage", Text: body})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM items`)
	if err != nil {
		return nil, err
	}
	defer items.Close()
	var heads []Item
	for items.Next() {
		it, err := scanItem(items)
		if err != nil {
			return nil, err
		}
		heads = append(heads, it)
	}
	if err := items.Err(); err != nil {
		return nil, err
	}
	// headOf may query the same database. Exhaust the rows first.
	for _, it := range heads {
		if text := s.headOf(it); strings.TrimSpace(text) != "" {
			docs = append(docs, vecindex.Document{ID: libHeadDocID(it.ID), Scope: it.Team, Kind: "head", Text: text})
		}
	}
	return docs, nil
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
	team := agent.TeamOf(v.Team)
	qVec, info, err := s.resolver.QueryVector(ctx, s.rdb, q, team, "")
	if err != nil {
		return lexHits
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
