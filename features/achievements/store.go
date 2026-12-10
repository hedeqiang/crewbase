package achievements

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS metric_counters (
	scope      TEXT NOT NULL,
	metric_key TEXT NOT NULL,
	value      REAL NOT NULL DEFAULT 0,
	extra_json TEXT NOT NULL DEFAULT '{}',
	updated_at TEXT NOT NULL,
	PRIMARY KEY (scope, metric_key)
);

CREATE TABLE IF NOT EXISTS badge_progress (
	scope               TEXT NOT NULL,
	badge_id            TEXT NOT NULL,
	tier                INTEGER NOT NULL DEFAULT 0,
	progress            REAL NOT NULL DEFAULT 0,
	unlocked_tiers_json TEXT NOT NULL DEFAULT '{}',
	notified_tier       INTEGER NOT NULL DEFAULT 0,
	updated_at          TEXT NOT NULL,
	PRIMARY KEY (scope, badge_id)
);

CREATE TABLE IF NOT EXISTS scan_cursors (
	source    TEXT NOT NULL,
	cursor_id TEXT NOT NULL,
	last_seq  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (source, cursor_id)
);

CREATE TABLE IF NOT EXISTS user_prefs (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// TierUnlock records when and by which agent a specific tier was reached.
type TierUnlock struct {
	At    string `json:"at"`
	Agent string `json:"agent,omitempty"`
}

type counterRow struct {
	value     float64
	extra     map[string]any
	updatedAt string
	dirty     bool
}

type badgeRow struct {
	tier         int
	progress     float64
	unlocked     map[string]TierUnlock // "1".."5" → TierUnlock
	notifiedTier int
	updatedAt    string
	dirty        bool
}

type sqliteStore struct {
	db *sql.DB
}

func openStore(root string) (*sqliteStore, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("achievements mkdir: %w", err)
	}
	path := filepath.Join(root, "achievements.sqlite")
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-8000)&_pragma=temp_store(MEMORY)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("achievements open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("achievements schema: %w", err)
	}
	return &sqliteStore{db: db}, nil
}

func (st *sqliteStore) close() error {
	if st == nil || st.db == nil {
		return nil
	}
	return st.db.Close()
}

func (st *sqliteStore) loadAll() (
	counters map[string]map[string]*counterRow,
	badges map[string]map[string]*badgeRow,
	cursors map[string]int64,
	prefs map[string]string,
	err error,
) {
	counters = map[string]map[string]*counterRow{}
	badges = map[string]map[string]*badgeRow{}
	cursors = map[string]int64{}
	prefs = map[string]string{}

	rows, err := st.db.Query(`SELECT scope, metric_key, value, extra_json, updated_at FROM metric_counters`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var scope, key, extraJSON, updated string
		var val float64
		if err := rows.Scan(&scope, &key, &val, &extraJSON, &updated); err != nil {
			_ = rows.Close()
			return nil, nil, nil, nil, err
		}
		ex := map[string]any{}
		if extraJSON != "" && extraJSON != "{}" {
			_ = json.Unmarshal([]byte(extraJSON), &ex)
		}
		if counters[scope] == nil {
			counters[scope] = map[string]*counterRow{}
		}
		counters[scope][key] = &counterRow{value: val, extra: ex, updatedAt: updated}
	}
	_ = rows.Close()

	rows, err = st.db.Query(`SELECT scope, badge_id, tier, progress, unlocked_tiers_json, notified_tier, updated_at FROM badge_progress`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var scope, id, unlockedJSON, updated string
		var tier, notified int
		var progress float64
		if err := rows.Scan(&scope, &id, &tier, &progress, &unlockedJSON, &notified, &updated); err != nil {
			_ = rows.Close()
			return nil, nil, nil, nil, err
		}
		ul := map[string]TierUnlock{}
		if unlockedJSON != "" && unlockedJSON != "{}" {
			_ = json.Unmarshal([]byte(unlockedJSON), &ul)
		}
		if badges[scope] == nil {
			badges[scope] = map[string]*badgeRow{}
		}
		badges[scope][id] = &badgeRow{
			tier:         tier,
			progress:     progress,
			unlocked:     ul,
			notifiedTier: notified,
			updatedAt:    updated,
		}
	}
	_ = rows.Close()

	rows, err = st.db.Query(`SELECT source, cursor_id, last_seq FROM scan_cursors`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var src, cid string
		var seq int64
		if err := rows.Scan(&src, &cid, &seq); err != nil {
			_ = rows.Close()
			return nil, nil, nil, nil, err
		}
		cursors[src+":"+cid] = seq
	}
	_ = rows.Close()

	rows, err = st.db.Query(`SELECT key, value FROM user_prefs`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			_ = rows.Close()
			return nil, nil, nil, nil, err
		}
		prefs[k] = v
	}
	_ = rows.Close()
	return counters, badges, cursors, prefs, nil
}

type flushPayload struct {
	counters []struct {
		scope, key string
		val        float64
		extraJSON  string
		updatedAt  string
	}
	badges []struct {
		scope, id    string
		tier         int
		progress     float64
		unlockedJSON string
		notified     int
		updatedAt    string
	}
	cursors []struct {
		src, cid string
		seq      int64
	}
	prefs map[string]string
}

func (st *sqliteStore) flush(p flushPayload) error {
	if len(p.counters) == 0 && len(p.badges) == 0 && len(p.cursors) == 0 && len(p.prefs) == 0 {
		return nil
	}
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if len(p.counters) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO metric_counters(scope, metric_key, value, extra_json, updated_at) VALUES(?, ?, ?, ?, ?)
			ON CONFLICT(scope, metric_key) DO UPDATE SET value=excluded.value, extra_json=excluded.extra_json, updated_at=excluded.updated_at`)
		if err != nil {
			return err
		}
		for _, c := range p.counters {
			if _, err := stmt.Exec(c.scope, c.key, c.val, c.extraJSON, c.updatedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if len(p.badges) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO badge_progress(scope, badge_id, tier, progress, unlocked_tiers_json, notified_tier, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(scope, badge_id) DO UPDATE SET tier=excluded.tier, progress=excluded.progress, unlocked_tiers_json=excluded.unlocked_tiers_json, notified_tier=excluded.notified_tier, updated_at=excluded.updated_at`)
		if err != nil {
			return err
		}
		for _, b := range p.badges {
			if _, err := stmt.Exec(b.scope, b.id, b.tier, b.progress, b.unlockedJSON, b.notified, b.updatedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if len(p.cursors) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO scan_cursors(source, cursor_id, last_seq) VALUES(?, ?, ?)
			ON CONFLICT(source, cursor_id) DO UPDATE SET last_seq=excluded.last_seq`)
		if err != nil {
			return err
		}
		for _, c := range p.cursors {
			if _, err := stmt.Exec(c.src, c.cid, c.seq); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if len(p.prefs) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO user_prefs(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
		if err != nil {
			return err
		}
		for k, v := range p.prefs {
			if _, err := stmt.Exec(k, v); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	tx = nil
	return nil
}

func nowISO(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
