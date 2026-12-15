package library

import (
	"context"
	"testing"

	"github.com/hedeqiang/crewbase/internal/vecindex"
)

func TestLibrarySemanticPassagesLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	it, err := s.Add(ctx, AddRequest{
		Name:   "migration.md",
		Data:   []byte("# Infrastructure\n\n## Database Migration\n\nWe are migrating PostgreSQL clusters on Friday.\n"),
		Source: SourceUpload,
	})
	if err != nil {
		t.Fatal(err)
	}
	indexAll(s)

	total, _, err := vecindex.Stats(s.db)
	if err != nil || total == 0 {
		t.Fatalf("expected vectors to be indexed, total=%d err=%v", total, err)
	}

	// Fuzzy morphological query ("migrating" vs "migration" / "database") finds the doc
	hits, err := s.Search(ctx, Viewer{Team: "default"}, "postgres database migrating", 5)
	if err != nil || len(hits) == 0 || hits[0].ID != it.ID {
		t.Fatalf("hybrid search = %+v %v", hits, err)
	}

	// Delete removes all passage and head vectors
	if err := s.Delete(Viewer{Team: "default"}, it.ID); err != nil {
		t.Fatal(err)
	}
	total, _, err = vecindex.Stats(s.db)
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("expected vectors deleted on item Delete, got %d", total)
	}
}
