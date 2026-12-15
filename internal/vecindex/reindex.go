package vecindex

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"time"
)

// Document is one independently searchable piece of memory or library text.
type Document struct {
	ID, Scope, Kind, Text string
	Attempts              int
}

const batchSize = 32

// Stage indexes a write immediately and returns work to enqueue after commit.
func (r *Resolver) Stage(ctx context.Context, tx *sql.Tx, doc Document) *Document {
	if strings.TrimSpace(doc.Text) == "" {
		return nil
	}
	hash := ContentHash(doc.Text)
	info := r.ActiveInfo(ctx)
	if HasHash(tx, doc.ID, info.Model, hash) {
		return nil
	}
	if info.Mode == "local" || !HasHash(tx, doc.ID, LocalModelID, hash) {
		if err := Upsert(tx, doc.ID, doc.Scope, doc.Kind, LocalModelID, hash, r.local.EmbedOne(doc.Text)); err != nil {
			return nil
		}
	}
	if info.Mode == "neural" {
		return &doc
	}
	return nil
}

// Queue is bounded. A full queue never holds up a foreground write.
type Queue chan Document

func (q Queue) Enqueue(doc Document) {
	select {
	case q <- doc:
	default:
	}
}

// Batches drops obsolete work, including delayed retries for deleted or edited text.
func (q Queue) Batches(ctx context.Context, db *sql.DB) iter.Seq[[]Document] {
	return func(yield func([]Document) bool) {
		for {
			var first Document
			select {
			case <-ctx.Done():
				return
			case first = <-q:
			}
			batch := []Document{first}
			for range min(len(q), batchSize-1) {
				batch = append(batch, <-q)
			}
			seen := make(map[string]bool, len(batch))
			batch = slices.DeleteFunc(batch, func(doc Document) bool {
				if seen[doc.ID] || !HasHash(db, doc.ID, LocalModelID, ContentHash(doc.Text)) {
					return true
				}
				seen[doc.ID] = true
				return false
			})
			if len(batch) > 0 && !yield(batch) {
				return
			}
		}
	}
}

// EmbedError distinguishes a failed model request from a failed database write.
type EmbedError struct {
	Model string
	Err   error
}

func (e *EmbedError) Error() string { return fmt.Sprintf("embed with %s: %v", e.Model, e.Err) }
func (e *EmbedError) Unwrap() error { return e.Err }

// Reindex commits complete batches from the requested engine.
func (r *Resolver) Reindex(ctx context.Context, db *sql.DB, writer sync.Locker, docs []Document) error {
	for batch := range slices.Chunk(docs, batchSize) {
		if err := r.indexBatch(ctx, db, writer, batch, false); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (r *Resolver) IndexPending(ctx context.Context, db *sql.DB, writer sync.Locker, batch []Document) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.indexBatch(ctx, db, writer, batch, true)
}

func (r *Resolver) indexBatch(ctx context.Context, db *sql.DB, writer sync.Locker, batch []Document, pending bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	texts := make([]string, len(batch))
	for i, doc := range batch {
		texts[i] = doc.Text
	}
	vecs, info, err := r.EmbedStrict(ctx, texts)
	if err != nil {
		return &EmbedError{info.Model, err}
	}
	writer.Lock()
	defer writer.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, doc := range batch {
		hash := ContentHash(doc.Text)
		// A queued document may have changed during the network call.
		if pending && !HasHash(tx, doc.ID, LocalModelID, hash) {
			continue
		}
		if err := Upsert(tx, doc.ID, doc.Scope, doc.Kind, info.Model, hash, vecs[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}
