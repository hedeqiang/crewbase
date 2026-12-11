package datasources

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Transport limits of the pooled ClickHouse HTTP clients. Query duration is
// bounded by the caller's context (conn.Timeout), not by these.
const (
	chDialTimeout         = 10 * time.Second
	chTLSHandshakeTimeout = 10 * time.Second
	chIdleConnTimeout     = 90 * time.Second
	chMaxIdleConnsPerHost = 4
)

type chClientEntry struct {
	client *http.Client
	key    string
}

// chClientCache keeps one *http.Client per ClickHouse data source so queries
// reuse keep-alive connections (and their TLS sessions) instead of building a
// new transport each time. Entries are keyed by data source ID and replaced
// when the transport-relevant config (TLS mode) changes, mirroring
// sqlPoolCache; invalidate / closeAll drop their idle connections. Idle
// connections expire on their own after chIdleConnTimeout.
type chClientCache struct {
	mu      sync.Mutex
	clients map[string]*chClientEntry
	closed  bool
}

func newCHClientCache() *chClientCache {
	return &chClientCache{clients: map[string]*chClientEntry{}}
}

func chClientKey(conn ResolvedConn) string {
	return strings.ToLower(strings.TrimSpace(conn.Config.TLSMode))
}

func newCHClient(conn ResolvedConn) *http.Client {
	dialer := &net.Dialer{Timeout: chDialTimeout, KeepAlive: 30 * time.Second}
	return &http.Client{Transport: &http.Transport{
		DialContext:           dialer.DialContext,
		TLSClientConfig:       makeHTTPClient(conn.Timeout, conn.Config.TLSMode),
		TLSHandshakeTimeout:   chTLSHandshakeTimeout,
		IdleConnTimeout:       chIdleConnTimeout,
		MaxIdleConnsPerHost:   chMaxIdleConnsPerHost,
		ExpectContinueTimeout: time.Second,
	}}
}

// acquire returns the client for conn and a release func to call when the
// request is done. A nil cache, a closed one, or a config without ID
// (unsaved test connection) yields a private client whose idle connections
// release closes.
func (c *chClientCache) acquire(conn ResolvedConn) (*http.Client, func()) {
	id := conn.Config.ID
	if c == nil || id == "" {
		cl := newCHClient(conn)
		return cl, cl.CloseIdleConnections
	}
	key := chClientKey(conn)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		cl := newCHClient(conn)
		return cl, cl.CloseIdleConnections
	}
	var stale *http.Client
	e := c.clients[id]
	if e != nil && e.key != key {
		stale, e = e.client, nil
	}
	if e == nil {
		e = &chClientEntry{client: newCHClient(conn), key: key}
		c.clients[id] = e
	}
	c.mu.Unlock()
	if stale != nil {
		stale.CloseIdleConnections()
	}
	return e.client, func() {}
}

// invalidate drops the client of a data source (after update/delete).
func (c *chClientCache) invalidate(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	e := c.clients[id]
	delete(c.clients, id)
	c.mu.Unlock()
	if e != nil {
		e.client.CloseIdleConnections()
	}
}

// closeAll drops every client; later acquires get private clients.
func (c *chClientCache) closeAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	all := c.clients
	c.clients = map[string]*chClientEntry{}
	c.mu.Unlock()
	for _, e := range all {
		e.client.CloseIdleConnections()
	}
}

func (c *chClientCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.clients)
}
