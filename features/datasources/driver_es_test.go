package datasources

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func newESFixture(t *testing.T, delay time.Duration) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, &conns
}

func TestESClientReusedPerDatasource(t *testing.T) {
	srv, conns := newESFixture(t, 0)
	cache := newESClientCache()
	t.Cleanup(cache.closeAll)
	conn := ResolvedConn{Config: DataSourceConfig{ID: "ds_es", Driver: DriverElasticsearch, URL: srv.URL}, Timeout: 5 * time.Second}

	first, release := cache.acquire(conn)
	release()
	for i := range 3 {
		if _, _, err := esDo(context.Background(), cache, conn, http.MethodPost, "/orders/_search", []byte(`{}`)); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("expected one keep-alive TCP connection, got %d", n)
	}
	if again, _ := cache.acquire(conn); again != first {
		t.Fatal("client not reused for the same data source")
	}
	if cache.size() != 1 {
		t.Fatalf("cache size %d, want 1", cache.size())
	}

	// TLS mode change replaces the pooled client.
	changed := conn
	changed.Config.TLSMode = "skip-verify"
	if c, _ := cache.acquire(changed); c == first {
		t.Fatal("client kept across TLSMode change")
	}

	// Invalidate drops the entry.
	cache.invalidate("ds_es")
	if cache.size() != 0 {
		t.Fatalf("cache size after invalidate %d", cache.size())
	}

	// Unsaved connections (no ID) never enter the cache.
	unsaved := conn
	unsaved.Config.ID = ""
	if _, _, err := esDo(context.Background(), cache, unsaved, http.MethodPost, "/orders/_search", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if cache.size() != 0 {
		t.Fatalf("unsaved connection cached: %d", cache.size())
	}
}

func TestESRequestTimeout(t *testing.T) {
	srv, _ := newESFixture(t, 2*time.Second)
	cache := newESClientCache()
	t.Cleanup(cache.closeAll)
	conn := ResolvedConn{Config: DataSourceConfig{ID: "ds_es_slow", Driver: DriverElasticsearch, URL: srv.URL}, Timeout: 100 * time.Millisecond}
	start := time.Now()
	if _, _, err := esDo(context.Background(), cache, conn, http.MethodGet, "/", nil); err == nil {
		t.Fatal("expected a timeout")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("request not bounded by conn.Timeout: %v", d)
	}
}
