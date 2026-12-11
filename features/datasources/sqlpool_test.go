package datasources

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newSQLiteFixture(t *testing.T) (*Service, DataSourceView, string) {
	t.Helper()
	root := t.TempDir()
	dbFile := filepath.Join(root, "pool.sqlite")
	raw, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, phone TEXT); INSERT INTO items VALUES (1, '13812345678'), (2, '13900000000');`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	svc, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "Pool", Driver: DriverSQLite, URL: dbFile, AutoMaskPII: true}})
	if err != nil {
		t.Fatal(err)
	}
	return svc, ds, dbFile
}

func poolDB(t *testing.T, svc *Service, id string) *sql.DB {
	t.Helper()
	svc.pools.mu.Lock()
	defer svc.pools.mu.Unlock()
	e := svc.pools.pools[id]
	if e == nil {
		t.Fatalf("no pool for %s", id)
	}
	return e.db
}

func isClosed(db *sql.DB) bool {
	err := db.Ping()
	return err != nil && strings.Contains(err.Error(), "database is closed")
}

func TestSQLPoolReuseAndInvalidation(t *testing.T) {
	svc, ds, _ := newSQLiteFixture(t)
	ctx := context.Background()
	q := QueryRequest{Query: "SELECT id, phone FROM items ORDER BY id"}

	res, err := svc.ExecuteQuery(ctx, ds.ID, q, "test", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows[0][1] != "138****5678" {
		t.Fatalf("masking through pooled query failed: %v", res.Rows)
	}
	first := poolDB(t, svc, ds.ID)
	for i := 0; i < 5; i++ {
		if _, err := svc.ExecuteQuery(ctx, ds.ID, q, "test", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if poolDB(t, svc, ds.ID) != first || svc.pools.size() != 1 {
		t.Fatal("expected repeated queries to reuse one pooled *sql.DB")
	}
	if st := first.Stats(); st.OpenConnections > 2 || st.MaxOpenConnections != 2 {
		t.Fatalf("unexpected pool stats: %+v", st)
	}

	// Schema sync shares the pool.
	if _, err := svc.SyncSchema(ctx, ds.ID); err != nil {
		t.Fatal(err)
	}
	if poolDB(t, svc, ds.ID) != first {
		t.Fatal("schema sync should reuse the cached pool")
	}

	// Updating the data source drops (and closes) the pool.
	if _, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: ds.DataSourceConfig}); err != nil {
		t.Fatal(err)
	}
	if svc.pools.size() != 0 || !isClosed(first) {
		t.Fatal("expected update to invalidate and close the pool")
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, q, "test", "", "", ""); err != nil {
		t.Fatal(err)
	}
	second := poolDB(t, svc, ds.ID)
	if second == first {
		t.Fatal("expected a fresh pool after update")
	}

	// Deleting closes it as well.
	if err := svc.Delete(ds.ID); err != nil {
		t.Fatal(err)
	}
	if svc.pools.size() != 0 || !isClosed(second) {
		t.Fatal("expected delete to close the pool")
	}
}

func TestSQLPoolConfigChangeAndShutdown(t *testing.T) {
	svc, ds, dbFile := newSQLiteFixture(t)
	ctx := context.Background()
	conn := svc.resolveConn(ctx, ds.DataSourceConfig, "")

	db1, rel1, err := svc.pools.acquire(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	// The connection fingerprint changes (here: the SQLite file was replaced) while a
	// query holds the old pool: the old pool is retired but stays usable until released.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(dbFile, future, future); err != nil {
		t.Fatal(err)
	}
	conn2 := conn
	db2, rel2, err := svc.pools.acquire(ctx, conn2)
	if err != nil {
		t.Fatal(err)
	}
	if db1 == db2 {
		t.Fatal("expected a new pool for a changed connection fingerprint")
	}
	if isClosed(db1) {
		t.Fatal("retired pool must stay open while in use")
	}
	rel1()
	rel1() // idempotent
	if !isClosed(db1) {
		t.Fatal("retired pool must close on last release")
	}
	rel2()

	// Invalidate while in use: closes after release.
	db3, rel3, err := svc.pools.acquire(ctx, conn2)
	if err != nil {
		t.Fatal(err)
	}
	svc.pools.invalidate(ds.ID)
	if err := db3.PingContext(ctx); err != nil {
		t.Fatalf("in-use pool closed early: %v", err)
	}
	rel3()
	if !isClosed(db3) {
		t.Fatal("invalidated pool must close on release")
	}

	// Shutdown closes everything and rejects further use.
	db4, rel4, err := svc.pools.acquire(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	rel4()
	svc.Close()
	if !isClosed(db4) {
		t.Fatal("Close must close idle pools")
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT 1"}, "test", "", "", ""); err == nil {
		t.Fatal("expected queries after Close to fail")
	}
	svc.Close() // idempotent
}

func TestSQLPoolIdleEviction(t *testing.T) {
	svc, ds, _ := newSQLiteFixture(t)
	ctx := context.Background()
	now := time.Now()
	svc.pools.now = func() time.Time { return now }
	conn := svc.resolveConn(ctx, ds.DataSourceConfig, "")

	db, rel, err := svc.pools.acquire(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(sqlPoolIdleTTL * 2)
	svc.pools.sweep()
	if svc.pools.size() != 1 || isClosed(db) {
		t.Fatal("in-use pool must not be evicted")
	}
	rel()
	now = now.Add(sqlPoolIdleTTL - time.Second)
	svc.pools.sweep()
	if svc.pools.size() != 1 {
		t.Fatal("pool evicted before idle TTL")
	}
	now = now.Add(2 * time.Second)
	svc.pools.sweep()
	if svc.pools.size() != 0 || !isClosed(db) {
		t.Fatal("expected idle pool to be evicted and closed")
	}
}

func TestSQLPoolRespectsContext(t *testing.T) {
	svc, ds, _ := newSQLiteFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := svc.pools.acquire(ctx, svc.resolveConn(ctx, ds.DataSourceConfig, "")); err == nil {
		t.Fatal("expected canceled context to fail acquire")
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT 1"}, "test", "", "", ""); err == nil {
		t.Fatal("expected canceled context to fail the query")
	}
	// Unsaved configs (no ID) get a private DB closed on release.
	conn := svc.resolveConn(context.Background(), DataSourceConfig{Driver: DriverSQLite, URL: ds.URL}, "")
	db, rel, err := svc.pools.acquire(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if svc.pools.size() != 0 {
		t.Fatal("unsaved config must not be cached")
	}
	rel()
	if !isClosed(db) {
		t.Fatal("private DB must be closed on release")
	}
}

func TestPostgresDSNPinsReadOnlyAndStandardStrings(t *testing.T) {
	dsn, err := buildPostgresDSN(ResolvedConn{Config: DataSourceConfig{Host: "db", Username: "ro"}, Password: "pw", Timeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("default_transaction_read_only") != "on" || q.Get("standard_conforming_strings") != "on" || q.Get("statement_timeout") != "15000" {
		t.Fatalf("unexpected PG session params: %v", q)
	}
	a, _ := buildSQLOpenSpec(context.Background(), ResolvedConn{Config: DataSourceConfig{ID: "x", Driver: DriverPostgres, Host: "db", Username: "ro"}, Password: "a", Timeout: time.Second})
	b, _ := buildSQLOpenSpec(context.Background(), ResolvedConn{Config: DataSourceConfig{ID: "x", Driver: DriverPostgres, Host: "db", Username: "ro"}, Password: "b", Timeout: time.Second})
	if len(a.key) != 64 || a.key == b.key {
		t.Fatalf("pool key must change with credentials and not embed them: %q %q", a.key, b.key)
	}
}
