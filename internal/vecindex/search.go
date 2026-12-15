package vecindex

import (
	"container/heap"
	"container/list"
	"context"
	"database/sql"
	"sort"
	"strings"
	"sync"
)

// ---------------------------------------------------------------- search cache
//
// Searching used to read and decode every matching BLOB on every query. The
// cache keeps decoded vectors per (database, model, scope), validated
// against the trigger-maintained vectors_ver counter (see EnsureSchema):
// the counter is read before the vectors, so a cached entry is never newer
// than its label and a concurrent write only causes a reload. Entries are
// evicted least-recently-used beyond a byte budget.

// DefaultCacheBytes is the default memory budget of the decoded-vector cache.
const DefaultCacheBytes = 64 << 20

type cacheKey struct {
	db           *sql.DB
	model, scope string
}

type cacheEntry struct {
	key   cacheKey
	ver   int64
	ids   []string
	kinds []string
	vecs  [][]float32
	bytes int64
	elem  *list.Element
}

type vecCache struct {
	mu    sync.Mutex
	max   int64
	used  int64
	m     map[cacheKey]*cacheEntry
	lru   *list.List // front = most recently used
	hits  int64
	loads int64
}

var cache = &vecCache{max: DefaultCacheBytes, m: map[cacheKey]*cacheEntry{}, lru: list.New()}

// SetCacheLimit sets the decoded-vector cache budget in bytes (0 disables
// caching) and evicts down to it.
func SetCacheLimit(bytes int64) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.max = max(bytes, 0)
	cache.evictLocked()
}

// ResetCache drops every cached vector.
func ResetCache() {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.m = map[cacheKey]*cacheEntry{}
	cache.lru.Init()
	cache.used = 0
}

// CacheStats reports cache hits and loads (for tests and diagnostics).
func CacheStats() (hits, loads int64, bytes int64) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.hits, cache.loads, cache.used
}

func (c *vecCache) enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.max > 0
}

func (c *vecCache) get(k cacheKey, ver int64) *cacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[k]
	if e == nil {
		return nil
	}
	if e.ver != ver {
		c.removeLocked(e)
		return nil
	}
	c.hits++
	c.lru.MoveToFront(e.elem)
	return e
}

func (c *vecCache) put(e *cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loads++
	if e.bytes > c.max {
		return // larger than the whole budget: used for this query only
	}
	if old := c.m[e.key]; old != nil {
		if old.ver > e.ver {
			return // a newer load won the race
		}
		c.removeLocked(old)
	}
	e.elem = c.lru.PushFront(e)
	c.m[e.key] = e
	c.used += e.bytes
	c.evictLocked()
}

func (c *vecCache) removeLocked(e *cacheEntry) {
	if c.m[e.key] == e {
		delete(c.m, e.key)
		c.lru.Remove(e.elem)
		c.used -= e.bytes
	}
}

func (c *vecCache) evictLocked() {
	for c.used > c.max && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back().Value.(*cacheEntry))
	}
}

// loadEntry reads and decodes every vector of (model, scope).
func loadEntry(db *sql.DB, k cacheKey, ver int64) (*cacheEntry, error) {
	rows, err := db.Query(`SELECT doc_id, kind, vec FROM vectors WHERE model = ? AND scope = ?`, k.model, k.scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	e := &cacheEntry{key: k, ver: ver}
	var id, kind string
	var blob sql.RawBytes
	for rows.Next() {
		if err := rows.Scan(&id, &kind, &blob); err != nil {
			return nil, err
		}
		v := DecodeVec(blob)
		if v == nil {
			continue
		}
		e.ids = append(e.ids, id)
		e.kinds = append(e.kinds, kind)
		e.vecs = append(e.vecs, v)
		e.bytes += int64(len(v)*4+len(id)+len(kind)) + 64
	}
	return e, rows.Err()
}

// ---------------------------------------------------------------- top-k

// hitHeap is a min-heap of the best hits so far: the root is the worst kept
// hit (lowest score; on ties the greatest DocID).
type hitHeap []VecHit

func worse(a, b VecHit) bool {
	if a.Score != b.Score {
		return a.Score < b.Score
	}
	return a.DocID > b.DocID
}

func (h hitHeap) Len() int           { return len(h) }
func (h hitHeap) Less(i, j int) bool { return worse(h[i], h[j]) }
func (h hitHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *hitHeap) Push(x any)        { *h = append(*h, x.(VecHit)) }
func (h *hitHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

type topK struct {
	h     hitHeap
	limit int
}

func (t *topK) offer(hit VecHit) {
	if len(t.h) < t.limit {
		heap.Push(&t.h, hit)
		return
	}
	if worse(t.h[0], hit) {
		t.h[0] = hit
		heap.Fix(&t.h, 0)
	}
}

func (t *topK) sorted() []VecHit {
	out := []VecHit(t.h)
	sort.Slice(out, func(i, j int) bool { return worse(out[j], out[i]) })
	return out
}

// ---------------------------------------------------------------- search

// QueryVector uses the immediate local index until the selected model has
// searchable rows. Never send the query to a model with no corresponding index.
func (r *Resolver) QueryVector(ctx context.Context, db *sql.DB, q, scope, kind string) ([]float32, Info, error) {
	if err := ctx.Err(); err != nil {
		return nil, Info{}, err
	}
	info := r.ActiveInfo(ctx)
	if info.Mode == "neural" {
		where, args := "model = ?", []any{info.Model}
		if scope != "" {
			where += " AND scope = ?"
			args = append(args, scope)
		}
		if kind != "" {
			where += " AND kind = ?"
			args = append(args, kind)
		}
		var indexed bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vectors WHERE "+where+")", args...).Scan(&indexed); err != nil {
			return nil, info, err
		}
		if indexed {
			vectors, active, err := r.EmbedStrict(ctx, []string{q})
			if err != nil {
				return nil, active, err
			}
			return vectors[0], active, nil
		}
	}
	return r.local.EmbedOne(q), r.local.Info(), nil
}

// SearchScopes scans vectors restricted to scopes (empty = all scopes), optional
// kind, and model, returning top limit matches with cosine similarity >= minScore.
// With a *sql.DB and a model it serves decoded vectors from the in-memory
// cache; otherwise (or if the change-tracking table is missing) it streams
// rows from the database. Either way only the best limit hits are kept.
func SearchScopes(db DBTX, scopes []string, kind, model string, queryVec []float32, limit int, minScore float32) ([]VecHit, error) {
	if len(queryVec) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	qNorm := Normalize(queryVec)
	if sdb, ok := db.(*sql.DB); ok && sdb != nil && model != "" && cache.enabled() {
		if hits, ok, err := searchCached(sdb, scopes, kind, model, qNorm, limit, minScore); ok {
			return hits, err
		}
	}
	return searchScan(db, scopes, kind, model, qNorm, limit, minScore)
}

// searchCached answers from the cache; ok is false when the database has no
// change tracking (callers fall back to a scan).
func searchCached(db *sql.DB, scopes []string, kind, model string, qNorm []float32, limit int, minScore float32) (hits []VecHit, ok bool, err error) {
	q := `SELECT scope, ver FROM vectors_ver WHERE model = ?`
	args := []any{model}
	if len(scopes) == 1 {
		q += ` AND scope = ?`
		args = append(args, scopes[0])
	}
	var want map[string]bool
	if len(scopes) > 1 {
		want = make(map[string]bool, len(scopes))
		for _, s := range scopes {
			want[s] = true
		}
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, false, nil
	}
	type sv struct {
		scope string
		ver   int64
	}
	var vers []sv
	var x sv
	for rows.Next() {
		if err := rows.Scan(&x.scope, &x.ver); err != nil {
			rows.Close()
			return nil, true, err
		}
		if want == nil || want[x.scope] {
			vers = append(vers, x)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, true, err
	}
	rows.Close()

	dim := len(qNorm)
	top := topK{limit: limit}
	for _, x := range vers {
		k := cacheKey{db: db, model: model, scope: x.scope}
		e := cache.get(k, x.ver)
		if e == nil {
			if e, err = loadEntry(db, k, x.ver); err != nil {
				return nil, true, err
			}
			cache.put(e)
		}
		for i, v := range e.vecs {
			if len(v) != dim || (kind != "" && e.kinds[i] != kind) {
				continue
			}
			if score := Dot(qNorm, v); score >= minScore {
				top.offer(VecHit{DocID: e.ids[i], Scope: x.scope, Kind: e.kinds[i], Score: score})
			}
		}
	}
	return top.sorted(), true, nil
}

// searchScan streams matching rows from the database into a bounded top-k.
func searchScan(db DBTX, scopes []string, kind, model string, qNorm []float32, limit int, minScore float32) ([]VecHit, error) {
	dim := len(qNorm)
	conds := []string{"dim = ?"}
	args := []any{dim}
	if model != "" {
		conds = append(conds, "model = ?")
		args = append(args, model)
	}
	if kind != "" {
		conds = append(conds, "kind = ?")
		args = append(args, kind)
	}
	if len(scopes) == 1 {
		conds = append(conds, "scope = ?")
		args = append(args, scopes[0])
	} else if len(scopes) > 1 {
		ph := make([]string, len(scopes))
		for i, s := range scopes {
			ph[i] = "?"
			args = append(args, s)
		}
		conds = append(conds, "scope IN ("+strings.Join(ph, ",")+")")
	}
	rows, err := db.Query(`SELECT doc_id, scope, kind, vec FROM vectors WHERE `+strings.Join(conds, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	top := topK{limit: limit}
	// Scan into borrowed storage and reuse one vector for this query.
	// Only the strings and score of retained hits survive rows.Next.
	var docID, sc, kd string
	var blob sql.RawBytes
	v := make([]float32, dim)
	for rows.Next() {
		if err := rows.Scan(&docID, &sc, &kd, &blob); err != nil {
			return nil, err
		}
		if len(blob) != dim*4 {
			continue
		}
		decodeInto(v, blob)
		if score := Dot(qNorm, v); score >= minScore {
			top.offer(VecHit{DocID: docID, Scope: sc, Kind: kd, Score: score})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return top.sorted(), nil
}
