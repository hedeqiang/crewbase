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

func newCHFixture(t *testing.T, delay time.Duration) (*httptest.Server, *atomic.Int32) {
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
		_, _ = w.Write([]byte(`{"meta":[{"name":"x","type":"UInt8"}],"data":[[1]],"rows":1}`))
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

func TestClickHouseClientReusedPerDatasource(t *testing.T) {
	srv, conns := newCHFixture(t, 0)
	cache := newCHClientCache()
	t.Cleanup(cache.closeAll)
	conn := ResolvedConn{Config: DataSourceConfig{ID: "ds_ch", Driver: DriverClickHouse, URL: srv.URL}, Timeout: 5 * time.Second}

	first, release := cache.acquire(conn)
	release()
	for i := range 3 {
		if _, err := chDoJSON(context.Background(), cache, conn, "SELECT 1"); err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("expected one keep-alive connection, got %d", n)
	}
	if again, _ := cache.acquire(conn); again != first {
		t.Fatal("client not reused for the same data source")
	}
	if cache.size() != 1 {
		t.Fatalf("cache size %d", cache.size())
	}

	// a TLS mode change replaces the client
	changed := conn
	changed.Config.TLSMode = "skip-verify"
	if c, _ := cache.acquire(changed); c == first {
		t.Fatal("client kept across a TLS mode change")
	}

	// invalidate (update/delete) drops it
	cache.invalidate("ds_ch")
	if cache.size() != 0 {
		t.Fatalf("cache size after invalidate %d", cache.size())
	}

	// unsaved connections (no ID) never enter the cache
	unsaved := conn
	unsaved.Config.ID = ""
	if _, err := chDoJSON(context.Background(), cache, unsaved, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if cache.size() != 0 {
		t.Fatalf("unsaved connection cached: %d", cache.size())
	}
}

func TestClickHouseRequestTimeout(t *testing.T) {
	srv, _ := newCHFixture(t, 2*time.Second)
	cache := newCHClientCache()
	t.Cleanup(cache.closeAll)
	conn := ResolvedConn{Config: DataSourceConfig{ID: "ds_slow", Driver: DriverClickHouse, URL: srv.URL}, Timeout: 100 * time.Millisecond}
	start := time.Now()
	if _, err := chDoJSON(context.Background(), cache, conn, "SELECT sleep(2)"); err == nil {
		t.Fatal("expected a timeout")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("request not bounded by conn.Timeout: %v", d)
	}
}
