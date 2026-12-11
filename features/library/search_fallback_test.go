package library

import (
	"context"
	"testing"
	"time"
)

func TestNeedsSubstringScan(t *testing.T) {
	for q, want := range map[string]bool{
		"营收":         true,  // two Han characters: no index can match inside a run
		"第三季度":       false, // trigram expresses it
		"海外 营收增长":    true,  // one short CJK term
		"migration":  false,
		"no-match-x": false,
		"ab":         false, // short Latin words are whole unicode61 tokens
	} {
		if got := needsSubstringScan(q); got != want {
			t.Errorf("needsSubstringScan(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestSearchFallbacks(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	mustAdd := func(r AddRequest) Item {
		t.Helper()
		r.Source = SourceAgent
		it, err := s.Add(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	doc := mustAdd(AddRequest{Name: "plan.md", Data: []byte("The database migration happens on Friday.\n")})
	cn := mustAdd(AddRequest{Name: "报告.md", Data: []byte("今年营收增长很快。\n")})
	titled := mustAdd(AddRequest{Name: "营收表.md", Data: []byte("数字见附件\n")})
	indexAll(s)

	ids := func(hits []Hit) map[int64]bool {
		m := map[int64]bool{}
		for _, h := range hits {
			m[h.ID] = true
		}
		return m
	}
	// part of a word: found through the trigram index, no LIKE scan
	hits, err := s.Search(ctx, Viewer{}, "migrat", 10)
	if err != nil || !ids(hits)[doc.ID] {
		t.Fatalf("substring of a word: %+v %v", hits, err)
	}
	// a two-character CJK word: only the substring scan can find it, the
	// title match comes first
	hits, err = s.Search(ctx, Viewer{}, "营收", 10)
	if err != nil || len(hits) < 2 || hits[0].ID != titled.ID || !ids(hits)[cn.ID] {
		t.Fatalf("short CJK: %+v %v", hits, err)
	}
	// nothing matches: empty, without error
	hits, err = s.Search(ctx, Viewer{}, "zebrafish", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("no match: %+v %v", hits, err)
	}
	// a cancelled context reaches the queries
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Search(cctx, Viewer{}, "migration", 10); err == nil {
		t.Fatal("search ignored a cancelled context")
	}
}

func TestSearchDoesNotQueueBehindWriter(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, AddRequest{Name: "plan.md", Data: []byte("We launch in Berlin first.\n"), Source: SourceAgent}); err != nil {
		t.Fatal(err)
	}
	indexAll(s)
	// the indexer holds the single writer connection in a long transaction
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO texts(id, body) VALUES (999999, 'pending write')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		hits, err := s.Search(ctx, Viewer{}, "Berlin", 10)
		if err == nil && len(hits) != 1 {
			t.Errorf("hits = %+v", hits)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("search waited for the writer")
	}
}
