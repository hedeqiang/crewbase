package datasources

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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

	// TLS mode, target host, auth type, username, or rotated Vault password
	// changes must immediately replace the pooled client.
	for _, tc := range []struct {
		name   string
		mutate func(*ResolvedConn)
	}{
		{"TLSMode", func(c *ResolvedConn) { c.Config.TLSMode = "skip-verify" }},
		{"URL", func(c *ResolvedConn) { c.Config.URL = srv.URL + "/alt" }},
		{"AuthType", func(c *ResolvedConn) { c.Config.AuthType = "bearer" }},
		{"Username", func(c *ResolvedConn) { c.Config.Username = "analyst" }},
		{"Password", func(c *ResolvedConn) { c.Password = "rotated-secret" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev, _ := cache.acquire(conn)
			changed := conn
			tc.mutate(&changed)
			next, _ := cache.acquire(changed)
			if next == prev {
				t.Fatalf("client kept across %s change", tc.name)
			}
			// Key must be a hashed digest and never embed plaintext secrets.
			k := esClientKey(changed)
			if len(k) != 64 || (changed.Password != "" && strings.Contains(k, changed.Password)) {
				t.Fatalf("unexpected cache key: %q", k)
			}
		})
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

// B-48: IPv6 ES hosts must be bracketed with net.JoinHostPort.
func TestESBaseURLIPv6(t *testing.T) {
	got, err := esBaseURL(DataSourceConfig{Host: "::1", Port: 9200})
	if err != nil || got != "http://[::1]:9200" {
		t.Fatalf("esBaseURL(::1) = %q, %v", got, err)
	}
	got2, err := esBaseURL(DataSourceConfig{Host: "[::1]", Port: 9201, TLSMode: "require"})
	if err != nil || got2 != "https://[::1]:9201" {
		t.Fatalf("esBaseURL([::1]) = %q, %v", got2, err)
	}
}
