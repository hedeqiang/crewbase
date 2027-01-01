package datasources

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	sqlPoolIdleTTL       = 10 * time.Minute // close a whole pool unused for this long
	sqlPoolSweepInterval = time.Minute
	sqlConnMaxIdleTime   = 5 * time.Minute
	sqlConnMaxLifetime   = 30 * time.Minute
)

// sqlOpenSpec is everything needed to open a *sql.DB for one data source, plus a
// fingerprint of the effective connection config (DSN incl. credentials, timeouts,
// read-only session parameters, SQLite file identity).
type sqlOpenSpec struct {
	driver DriverKind
	dsn    string
	chOpts *clickhouse.Options
	key    string
}

func buildSQLOpenSpec(ctx context.Context, conn ResolvedConn) (sqlOpenSpec, error) {
	cfg := conn.Config
	spec := sqlOpenSpec{driver: cfg.Driver}
	extra := ""
	switch cfg.Driver {
	case DriverMySQL:
		dsn, err := buildMySQLDSN(conn)
		if err != nil {
			return spec, err
		}
		spec.dsn = dsn
	case DriverPostgres:
		dsn, err := buildPostgresDSN(conn)
		if err != nil {
			return spec, err
		}
		spec.dsn = dsn
	case DriverClickHouse:
		opts, fp, err := buildClickHouseOptions(conn)
		if err != nil {
			return spec, err
		}
		spec.chOpts = opts
		spec.dsn = fp
	case DriverSQLite:
		dbPath, err := resolveSQLitePath(ctx, conn)
		if err != nil {
			return spec, err
		}
		spec.dsn = fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)", dbPath)
		// A rebuilt CSV cache or replaced file must not be served from a stale pool.
		if st, err := os.Stat(dbPath); err == nil {
			extra = fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
		}
	default:
		return spec, fmt.Errorf("unsupported SQL driver %q", cfg.Driver)
	}
	sum := sha256.Sum256([]byte(string(cfg.Driver) + "\x00" + spec.dsn + "\x00" + extra))
	spec.key = hex.EncodeToString(sum[:])
	return spec, nil
}

// resetPGSession runs before a pooled PostgreSQL connection is reused. RESET ALL
// restores every GUC to its connection-start value, so default_transaction_read_only,
// standard_conforming_strings, statement_timeout and search_path from the DSN apply
// again even if a previous query managed to change session state. A failed reset
// discards the connection instead of reusing it.
func resetPGSession(ctx context.Context, c *pgx.Conn) error {
	if _, err := c.PgConn().Exec(ctx, "RESET ALL").ReadAll(); err != nil {
		return driver.ErrBadConn
	}
	return nil
}

func (s sqlOpenSpec) open() (*sql.DB, error) {
	var db *sql.DB
	switch s.driver {
	case DriverMySQL:
		d, err := sql.Open("mysql", s.dsn)
		if err != nil {
			return nil, err
		}
		db = d
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	case DriverPostgres:
		pc, err := pgx.ParseConfig(s.dsn)
		if err != nil {
			return nil, err
		}
		db = sql.OpenDB(stdlib.GetConnector(*pc, stdlib.OptionResetSession(resetPGSession)))
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	case DriverClickHouse:
		db = clickhouse.OpenDB(s.chOpts)
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	case DriverSQLite:
		d, err := sql.Open("sqlite", s.dsn)
		if err != nil {
			return nil, err
		}
		db = d
		db.SetMaxOpenConns(2)
		db.SetMaxIdleConns(2)
	default:
		return nil, fmt.Errorf("unsupported SQL driver %q", s.driver)
	}
	db.SetConnMaxIdleTime(sqlConnMaxIdleTime)
	db.SetConnMaxLifetime(sqlConnMaxLifetime)
	return db, nil
}

type sqlPoolEntry struct {
	db       *sql.DB
	key      string
	refs     int
	lastUsed time.Time
	retired  bool
}

// sqlPoolCache keeps one *sql.DB per data source so queries reuse authenticated
// connections instead of paying a TCP/TLS/auth handshake each time. Pools are keyed
// by data source ID and replaced when the connection fingerprint changes, evicted
// after sqlPoolIdleTTL without use, invalidated on update/delete and closed on shutdown.
type sqlPoolCache struct {
	mu      sync.Mutex
	pools   map[string]*sqlPoolEntry
	idleTTL time.Duration
	now     func() time.Time
	stop    chan struct{}
	done    chan struct{}
	closed  bool
}

func newSQLPoolCache() *sqlPoolCache {
	return &sqlPoolCache{pools: map[string]*sqlPoolEntry{}, idleTTL: sqlPoolIdleTTL, now: time.Now}
}

var errPoolClosed = errors.New("data source connection pool is closed")

// acquire returns a DB for conn and a release func that must be called when the
// caller is done with it. A nil cache, or a config without ID (unsaved test
// connection), yields a private DB that release closes.
func (c *sqlPoolCache) acquire(ctx context.Context, conn ResolvedConn) (*sql.DB, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	spec, err := buildSQLOpenSpec(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	id := conn.Config.ID
	if c == nil || id == "" {
		db, err := spec.open()
		if err != nil {
			return nil, nil, err
		}
		return db, func() { _ = db.Close() }, nil
	}

	var stale *sql.DB
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, nil, errPoolClosed
	}
	e := c.pools[id]
	if e != nil && e.key != spec.key {
		stale = c.retireLocked(id, e)
		e = nil
	}
	if e == nil {
		db, err := spec.open()
		if err != nil {
			c.mu.Unlock()
			closeDB(stale)
			return nil, nil, err
		}
		e = &sqlPoolEntry{db: db, key: spec.key}
		c.pools[id] = e
		c.startJanitorLocked()
	}
	e.refs++
	e.lastUsed = c.now()
	c.mu.Unlock()
	closeDB(stale)

	var once sync.Once
	return e.db, func() { once.Do(func() { c.release(e) }) }, nil
}

func (c *sqlPoolCache) release(e *sqlPoolEntry) {
	c.mu.Lock()
	e.refs--
	e.lastUsed = c.now()
	var toClose *sql.DB
	if e.retired && e.refs == 0 {
		toClose = e.db
	}
	c.mu.Unlock()
	closeDB(toClose)
}

// retireLocked removes e from the cache; it returns the DB to close now if idle,
// otherwise the last release closes it.
func (c *sqlPoolCache) retireLocked(id string, e *sqlPoolEntry) *sql.DB {
	if c.pools[id] == e {
		delete(c.pools, id)
	}
	if e.retired {
		return nil
	}
	e.retired = true
	if e.refs == 0 {
		return e.db
	}
	return nil
}

// invalidate drops the pool for a data source (after update/delete).
func (c *sqlPoolCache) invalidate(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	var stale *sql.DB
	if e := c.pools[id]; e != nil {
		stale = c.retireLocked(id, e)
	}
	c.mu.Unlock()
	closeDB(stale)
}

// sweep closes pools that have been idle for at least idleTTL.
func (c *sqlPoolCache) sweep() {
	c.mu.Lock()
	now := c.now()
	var stale []*sql.DB
	for id, e := range c.pools {
		if e.refs == 0 && now.Sub(e.lastUsed) >= c.idleTTL {
			if db := c.retireLocked(id, e); db != nil {
				stale = append(stale, db)
			}
		}
	}
	c.mu.Unlock()
	for _, db := range stale {
		closeDB(db)
	}
}

func (c *sqlPoolCache) startJanitorLocked() {
	if c.stop != nil {
		return
	}
	c.stop = make(chan struct{})
	c.done = make(chan struct{})
	go func(stop, done chan struct{}) {
		defer close(done)
		t := time.NewTicker(sqlPoolSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				c.sweep()
			}
		}
	}(c.stop, c.done)
}

// closeAll closes every pool and stops the janitor; later acquires fail.
func (c *sqlPoolCache) closeAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	var stale []*sql.DB
	for id, e := range c.pools {
		if db := c.retireLocked(id, e); db != nil {
			stale = append(stale, db)
		}
	}
	stop, done := c.stop, c.done
	c.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
	for _, db := range stale {
		closeDB(db)
	}
}

func (c *sqlPoolCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pools)
}

func closeDB(db *sql.DB) {
	if db != nil {
		_ = db.Close()
	}
}
