package memory

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hedeqiang/crewbase/internal/vecindex"
)

func TestEmbeddingRetryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Store{embedQueue: make(vecindex.Queue, 1)}
		doc := vecindex.Document{ID: "note"}
		for i, delay := range []time.Duration{5, 10, 20, 40} {
			s.retryEmbed(t.Context(), []vecindex.Document{doc}, "model", context.DeadlineExceeded)
			start := time.Now()
			doc = <-s.embedQueue
			if doc.Attempts != i+1 || time.Since(start) != delay*time.Second {
				t.Fatalf("retry %d after %v", doc.Attempts, time.Since(start))
			}
		}
		s.retryEmbed(t.Context(), []vecindex.Document{doc}, "model", context.DeadlineExceeded)
		time.Sleep(10 * time.Minute)
		if len(s.embedQueue) != 0 {
			t.Fatal("exhausted job was requeued")
		}
	})
}
