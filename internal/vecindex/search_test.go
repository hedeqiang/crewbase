package vecindex

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"sort"
	"testing"
)

func openTestDB(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "v.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := EnsureSchema(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func randVec(r *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	for i := range v {
		v[i] = float32(r.NormFloat64())
	}
	return Normalize(v)
}

func ids(hits []VecHit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.DocID
	}
	return out
}

func TestSearchCacheInvalidatedByEveryWriter(t *testing.T) {
	ResetCache()
	db := openTestDB(t)
	q := []float32{1, 0, 0, 0}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(Upsert(db, "a", "s1", "memory", "m1", "h", []float32{1, 0, 0, 0}))
	must(Upsert(db, "b", "s1", "memory", "m1", "h", []float32{0.5, 0.5, 0, 0}))
	search := func() []string {
		t.Helper()
		hits, err := SearchScopes(db, nil, "", "m1", q, 10, 0.1)
		must(err)
		return ids(hits)
	}
	if got := fmt.Sprint(search()); got != "[a b]" {
		t.Fatal(got)
	}
	_, loads0, _ := CacheStats()
	search()
	hits1, loads1, _ := CacheStats()
	if loads1 != loads0 || hits1 == 0 {
		t.Fatalf("second search must be served from cache: loads %d→%d hits %d", loads0, loads1, hits1)
	}

	// Upsert into a cached scope
	must(Upsert(db, "c", "s1", "memory", "m1", "h", []float32{0.9, 0.1, 0, 0}))
	if got := fmt.Sprint(search()); got != "[a c b]" {
		t.Fatal("after upsert:", got)
	}
	// Delete
	must(Delete(db, "a"))
	if got := fmt.Sprint(search()); got != "[c b]" {
		t.Fatal("after delete:", got)
	}
	// INSERT OR REPLACE moving a doc to another model (local → neural)
	must(Upsert(db, "c", "s1", "memory", "m2", "h", []float32{1, 0, 0, 0}))
	if got := fmt.Sprint(search()); got != "[b]" {
		t.Fatal("after model replace:", got)
	}
	// raw SQL from another package
	_, err := db.Exec(`DELETE FROM vectors WHERE doc_id = 'b'`)
	must(err)
	if got := fmt.Sprint(search()); got != "[]" {
		t.Fatal("after raw delete:", got)
	}
	// a write inside a transaction is visible once committed
	tx, err := db.Begin()
	must(err)
	must(Upsert(tx, "d", "s2", "message", "m1", "h", []float32{1, 0, 0, 0}))
	must(tx.Commit())
	if got := fmt.Sprint(search()); got != "[d]" {
		t.Fatal("after tx:", got)
	}
	hits, err := SearchScopes(db, []string{"s1", "s2"}, "message", "m1", q, 10, 0.1)
	must(err)
	if len(hits) != 1 || hits[0].Scope != "s2" || hits[0].Kind != "message" {
		t.Fatalf("%+v", hits)
	}
}

func TestSearchCachedMatchesScanAndBoundedTopK(t *testing.T) {
	ResetCache()
	db := openTestDB(t)
	r := rand.New(rand.NewPCG(1, 2))
	tx, _ := db.Begin()
	for i := range 600 {
		kind := "memory"
		if i%3 == 0 {
			kind = "message"
		}
		if err := Upsert(tx, fmt.Sprintf("d%03d", i), fmt.Sprintf("s%d", i%7), kind, "m", "h", randVec(r, 32)); err != nil {
			t.Fatal(err)
		}
	}
	// a vector of another dimension is ignored
	_ = Upsert(tx, "odd", "s1", "memory", "m", "h", randVec(r, 8))
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scopes []string
		kind   string
		limit  int
	}{{nil, "", 10}, {[]string{"s1"}, "", 5}, {[]string{"s2", "s3", "s9"}, "memory", 7}, {nil, "message", 1000}} {
		qv := randVec(r, 32)
		cached, err := SearchScopes(db, tc.scopes, tc.kind, "m", qv, tc.limit, -1)
		if err != nil {
			t.Fatal(err)
		}
		tx, _ := db.Begin() // a *sql.Tx bypasses the cache: the reference scan
		scanned, err := SearchScopes(tx, tc.scopes, tc.kind, "m", qv, tc.limit, -1)
		tx.Rollback()
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(ids(cached)) != fmt.Sprint(ids(scanned)) {
			t.Fatalf("%+v: cached %v != scanned %v", tc, ids(cached), ids(scanned))
		}
		if len(cached) > tc.limit || !sort.SliceIsSorted(cached, func(i, j int) bool { return cached[i].Score > cached[j].Score }) {
			t.Fatalf("not a sorted top-k: %v", cached)
		}
	}
}

func TestSearchCacheBudget(t *testing.T) {
	ResetCache()
	t.Cleanup(func() { SetCacheLimit(DefaultCacheBytes); ResetCache() })
	db := openTestDB(t)
	r := rand.New(rand.NewPCG(3, 4))
	for i := range 40 {
		if err := Upsert(db, fmt.Sprintf("d%d", i), fmt.Sprintf("s%d", i%4), "memory", "m", "h", randVec(r, 64)); err != nil {
			t.Fatal(err)
		}
	}
	SetCacheLimit(7000) // about two scopes of ten 64-dim vectors (~3.3 KB each)
	for range 3 {
		if _, err := SearchScopes(db, nil, "", "m", randVec(r, 64), 5, -1); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, used := CacheStats(); used > 7000 || used == 0 {
		t.Fatalf("cache used %d bytes, budget 7000", used)
	}
	SetCacheLimit(0)
	if _, _, used := CacheStats(); used != 0 {
		t.Fatal("disabling must evict", used)
	}
	if hits, err := SearchScopes(db, nil, "", "m", randVec(r, 64), 5, -1); err != nil || len(hits) != 5 {
		t.Fatal(hits, err)
	}
}

func TestEnsureSchemaBackfillsExistingVectors(t *testing.T) {
	ResetCache()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// a database written before change tracking existed
	if _, err := db.Exec(vectorSchema); err != nil {
		t.Fatal(err)
	}
	if err := Upsert(db, "x", "s", "memory", "m", "h", []float32{1, 0}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSchema(db); err != nil { // idempotent
		t.Fatal(err)
	}
	hits, err := SearchScopes(db, nil, "", "m", []float32{1, 0}, 5, 0)
	if err != nil || len(hits) != 1 || hits[0].DocID != "x" {
		t.Fatal(hits, err)
	}
}

// BenchmarkSearchScopes compares a repeated all-scope search over 20k
// 256-dim vectors in 100 scopes with the cache (default) and without it.
func BenchmarkSearchScopes(b *testing.B) {
	db := openTestDB(b)
	r := rand.New(rand.NewPCG(5, 6))
	tx, _ := db.Begin()
	for i := range 20000 {
		_ = Upsert(tx, fmt.Sprintf("d%05d", i), fmt.Sprintf("s%d", i%100), "memory", "m", "h", randVec(r, 256))
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	q := randVec(r, 256)
	for _, mode := range []struct {
		name  string
		limit int64
	}{{"scan", 0}, {"cached", DefaultCacheBytes}} {
		b.Run(mode.name, func(b *testing.B) {
			ResetCache()
			SetCacheLimit(mode.limit)
			defer SetCacheLimit(DefaultCacheBytes)
			// warm up: the first cached search loads the vectors once
			if _, err := SearchScopes(db, nil, "", "m", q, 20, 0); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := SearchScopes(db, nil, "", "m", q, 20, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
