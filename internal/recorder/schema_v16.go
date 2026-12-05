package recorder

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const unifiedSchemaVersion = 1600

type schemaMigration struct {
	version int
	name    string
	ddl     string
}

var unifiedMigrations = []schemaMigration{
	{
		version: 1,
		name:    "unified-event-model",
		ddl: `
CREATE TABLE IF NOT EXISTS volume_meta (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    volume_uid    TEXT    NOT NULL UNIQUE,
    schema_version INTEGER NOT NULL,
    created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS sessions (
    id           INTEGER PRIMARY KEY,
    session_uid  TEXT    NOT NULL UNIQUE,
    protocol     TEXT    NOT NULL CHECK (protocol IN ('modbus','s7','opcua','serial','tcp','udp','http')),
    target       TEXT    NOT NULL,
    config_json  TEXT    NOT NULL DEFAULT '{}',
    started_at   INTEGER NOT NULL,
    ended_at     INTEGER,
    total_frames INTEGER NOT NULL DEFAULT 0 CHECK (total_frames >= 0),
    error_frames INTEGER NOT NULL DEFAULT 0 CHECK (error_frames >= 0)
) STRICT;

CREATE TABLE IF NOT EXISTS events (
    id          INTEGER PRIMARY KEY,
    session_id  INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    request_id  TEXT    NOT NULL DEFAULT '',
    direction   TEXT    NOT NULL CHECK (direction IN ('TX','RX','SYS')),
    status      TEXT    NOT NULL DEFAULT 'SUCCESS',
    created_at  INTEGER NOT NULL,
    rtt_us      INTEGER CHECK (rtt_us >= 0),
    payload_len INTEGER NOT NULL DEFAULT 0 CHECK (payload_len >= 0),
    summary     TEXT    NOT NULL DEFAULT '',
    meta_json   TEXT    NOT NULL DEFAULT '{}'
) STRICT;

CREATE TABLE IF NOT EXISTS event_payloads (
    event_id  INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    raw_bytes BLOB    NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS series (
    id     INTEGER PRIMARY KEY,
    target TEXT NOT NULL,
    node   TEXT NOT NULL,
    UNIQUE (target, node)
) STRICT;

CREATE TABLE IF NOT EXISTS samples (
    id        INTEGER PRIMARY KEY,
    series_id INTEGER NOT NULL REFERENCES series(id) ON DELETE CASCADE,
    start_ms  INTEGER NOT NULL,
    end_ms    INTEGER NOT NULL,
    count     INTEGER NOT NULL CHECK (count > 0),
    codec     INTEGER NOT NULL DEFAULT 0,
    data      BLOB    NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_sessions_proto_start
    ON sessions(protocol, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_events_sess_id
    ON events(session_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_events_created_id
    ON events(created_at, id);
CREATE INDEX IF NOT EXISTS idx_events_sess_req
    ON events(session_id, request_id) WHERE request_id != '';
CREATE INDEX IF NOT EXISTS idx_events_sess_err
    ON events(session_id, id DESC) WHERE status != 'SUCCESS';
CREATE INDEX IF NOT EXISTS idx_events_sess_dir
    ON events(session_id, direction, id DESC);
CREATE INDEX IF NOT EXISTS idx_samples_series_end
    ON samples(series_id, end_ms);
`,
	},
	{
		version: 2,
		name:    "events-fts5",
		ddl: `
CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
    summary,
    content='events',
    content_rowid='id',
    tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS trg_events_fts_ai AFTER INSERT ON events BEGIN
    INSERT INTO events_fts(rowid, summary) VALUES (new.id, new.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_fts_ad AFTER DELETE ON events BEGIN
    INSERT INTO events_fts(events_fts, rowid, summary)
    VALUES ('delete', old.id, old.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_fts_au AFTER UPDATE OF summary ON events BEGIN
    INSERT INTO events_fts(events_fts, rowid, summary)
    VALUES ('delete', old.id, old.summary);
    INSERT INTO events_fts(rowid, summary) VALUES (new.id, new.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_session_cnt AFTER INSERT ON events BEGIN
    UPDATE sessions
    SET total_frames = total_frames + 1,
        error_frames = error_frames + CASE WHEN new.status != 'SUCCESS' THEN 1 ELSE 0 END
    WHERE id = new.session_id;
END;
`,
	},
	{
		version: 3,
		name:    "event-management-views",
		ddl: `
CREATE VIEW IF NOT EXISTS v_events_readable AS
SELECT
    e.id,
    s.session_uid,
    s.protocol,
    s.target,
    datetime(e.created_at / 1000, 'unixepoch', 'localtime')
        || '.' || printf('%03d', e.created_at % 1000) AS local_time,
    e.request_id,
    e.direction,
    e.status,
    e.rtt_us,
    e.payload_len,
    e.summary,
    e.meta_json,
    COALESCE(hex(p.raw_bytes), '') AS payload_hex
FROM events e
JOIN sessions s ON s.id = e.session_id
LEFT JOIN event_payloads p ON p.event_id = e.id;

CREATE VIEW IF NOT EXISTS v_session_stats AS
SELECT
    s.id AS session_id,
    s.session_uid,
    s.protocol,
    s.target,
    datetime(s.started_at / 1000, 'unixepoch', 'localtime') AS started_time,
    s.total_frames,
    s.error_frames,
    CASE WHEN s.total_frames > 0
        THEN round(s.error_frames * 100.0 / s.total_frames, 2)
        ELSE 0.0
    END AS error_rate_pct,
    round(AVG(e.rtt_us), 2) AS avg_rtt_us,
    MAX(e.rtt_us) AS max_rtt_us
FROM sessions s
LEFT JOIN events e
    ON e.session_id = s.id AND e.direction = 'RX'
GROUP BY s.id;

CREATE VIEW IF NOT EXISTS v_recent_errors AS
SELECT
    e.id,
    s.session_uid,
    s.protocol,
    s.target,
    datetime(e.created_at / 1000, 'unixepoch', 'localtime') AS local_time,
    e.status,
    e.rtt_us,
    e.summary
FROM events e
JOIN sessions s ON s.id = e.session_id
WHERE e.status != 'SUCCESS'
ORDER BY e.id DESC
LIMIT 500;
`,
	},
}

// migrateUnifiedSchema applies ordered, transactional migrations to a new v1.6
// volume. It deliberately does not migrate legacy packets.db files in place.
func migrateUnifiedSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("SQLite database is nil")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire SQLite migration connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin SQLite schema migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at INTEGER NOT NULL
) STRICT;`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, migration := range unifiedMigrations {
		var applied int
		err := conn.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM schema_migrations WHERE version = ?",
			migration.version,
		).Scan(&applied)
		if err != nil {
			return fmt.Errorf("read migration %d (%s): %w", migration.version, migration.name, err)
		}
		if applied != 0 {
			continue
		}
		if _, err := conn.ExecContext(ctx, migration.ddl); err != nil {
			return fmt.Errorf("apply migration %d (%s): %w", migration.version, migration.name, err)
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)",
			migration.version, time.Now().UTC().UnixMilli(),
		); err != nil {
			return fmt.Errorf("record migration %d (%s): %w", migration.version, migration.name, err)
		}
	}

	var volumeUID string
	err = conn.QueryRowContext(ctx, "SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&volumeUID)
	if errors.Is(err, sql.ErrNoRows) {
		volumeUID, err = newVolumeUID()
		if err != nil {
			return fmt.Errorf("generate SQLite volume UID: %w", err)
		}
		_, err = conn.ExecContext(ctx,
			"INSERT INTO volume_meta(id, volume_uid, schema_version, created_at) VALUES (1, ?, ?, ?)",
			volumeUID, unifiedSchemaVersion, time.Now().UTC().UnixMilli(),
		)
	}
	if err != nil {
		return fmt.Errorf("initialize SQLite volume metadata: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit SQLite schema migration: %w", err)
	}
	committed = true
	return nil
}

func newVolumeUID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		id[0:4], id[4:6], id[6:8], id[8:10], id[10:16],
	), nil
}
