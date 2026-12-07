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

func init() {
		unifiedMigrations = append(unifiedMigrations, schemaMigration{
		version: 4,
		name:    "volume-archives-and-opcua-file-indexes",
		ddl: `
CREATE TABLE IF NOT EXISTS volume_archives (
    archive_uid TEXT PRIMARY KEY,
    volume_uid TEXT NOT NULL,
    product_id TEXT NOT NULL CHECK(product_id IN ('modbus','opcua','s7','serial')),
    relative_path TEXT NOT NULL UNIQUE,
    compression TEXT NOT NULL CHECK(compression IN ('GZIP','ZSTD','NONE')),
    archive_size_bytes INTEGER NOT NULL CHECK(archive_size_bytes >= 0),
    archive_sha256 TEXT NOT NULL DEFAULT '',
    manifest_sha256 TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK(status IN ('BUILDING','PENDING_CHECKPOINT','VERIFIED','FAILED','QUARANTINED')),
    created_at_ms INTEGER NOT NULL,
    verified_at_ms INTEGER,
    retention_until_ms INTEGER
) STRICT;

CREATE TABLE IF NOT EXISTS volume_archive_items (
    archive_uid TEXT NOT NULL REFERENCES volume_archives(archive_uid) ON DELETE RESTRICT,
    relative_path TEXT NOT NULL,
    item_kind TEXT NOT NULL CHECK(item_kind IN ('SQLITE','RAW_SEGMENT','PCAPNG','MANIFEST','CHECKSUMS')),
    file_uid TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL CHECK(size_bytes >= 0),
    sha256 TEXT NOT NULL CHECK(length(sha256) = 64),
    record_count INTEGER,
    PRIMARY KEY(archive_uid, relative_path)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_volume_archives_volume_status
    ON volume_archives(volume_uid, status, created_at_ms DESC);

CREATE TABLE IF NOT EXISTS opcua_capture_files (
    id INTEGER PRIMARY KEY,
    file_uid TEXT NOT NULL UNIQUE,
    volume_uid TEXT NOT NULL,
    format TEXT NOT NULL CHECK(format = 'UACAP_V1'),
    relative_path TEXT NOT NULL UNIQUE,
    file_seq INTEGER NOT NULL,
    first_ts_ns INTEGER,
    last_ts_ns INTEGER,
    record_count INTEGER NOT NULL DEFAULT 0 CHECK(record_count >= 0),
    size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
    sha256 TEXT CHECK(sha256 IS NULL OR length(sha256) = 64),
    status INTEGER NOT NULL DEFAULT 0 CHECK(status BETWEEN 0 AND 4),
    format_version INTEGER NOT NULL DEFAULT 1 CHECK(format_version > 0),
    durable_size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(durable_size_bytes >= 0),
    indexed_size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(indexed_size_bytes >= 0),
    next_record_seq INTEGER NOT NULL DEFAULT 1 CHECK(next_record_seq > 0),
    last_synced_at_ms INTEGER,
    sealed_at_ms INTEGER,
    CHECK(indexed_size_bytes <= durable_size_bytes),
    CHECK(durable_size_bytes <= size_bytes),
    UNIQUE(format, file_seq)
) STRICT;

CREATE TABLE IF NOT EXISTS opcua_pcap_files (
    id INTEGER PRIMARY KEY,
    file_uid TEXT NOT NULL UNIQUE,
    volume_uid TEXT NOT NULL,
    format TEXT NOT NULL DEFAULT 'PCAPNG' CHECK(format = 'PCAPNG'),
    relative_path TEXT NOT NULL UNIQUE,
    file_seq INTEGER NOT NULL UNIQUE,
    first_ts_ns INTEGER,
    last_ts_ns INTEGER,
    packet_count INTEGER NOT NULL DEFAULT 0 CHECK(packet_count >= 0),
    size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
    sha256 TEXT CHECK(sha256 IS NULL OR length(sha256) = 64),
    status INTEGER NOT NULL DEFAULT 0 CHECK(status BETWEEN 0 AND 4),
    durable_size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(durable_size_bytes >= 0),
    indexed_size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(indexed_size_bytes >= 0),
    last_synced_at_ns INTEGER,
    sealed_at_ns INTEGER,
    CHECK(indexed_size_bytes <= durable_size_bytes),
    CHECK(durable_size_bytes <= size_bytes)
) STRICT;

CREATE TABLE IF NOT EXISTS opcua_write_batches (
    batch_uid TEXT PRIMARY KEY,
    file_id INTEGER NOT NULL REFERENCES opcua_capture_files(id) ON DELETE RESTRICT,
    first_record_seq INTEGER NOT NULL CHECK(first_record_seq > 0),
    last_record_seq INTEGER NOT NULL CHECK(last_record_seq >= first_record_seq),
    expected_record_count INTEGER NOT NULL CHECK(expected_record_count > 0),
    indexed_record_count INTEGER NOT NULL CHECK(indexed_record_count >= 0 AND indexed_record_count <= expected_record_count),
    start_offset INTEGER NOT NULL CHECK(start_offset >= 0),
    end_offset INTEGER NOT NULL CHECK(end_offset > start_offset),
    payload_bytes INTEGER NOT NULL CHECK(payload_bytes >= 0),
    batch_sha256 TEXT NOT NULL CHECK(length(batch_sha256) = 64),
    file_synced_at_ms INTEGER NOT NULL,
    indexed_at_ms INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('COMMITTED','RECOVERED_COMPLETE','RECOVERED_PARTIAL','QUARANTINED')),
    UNIQUE(batch_uid, file_id),
    UNIQUE(file_id, first_record_seq, last_record_seq),
    CHECK(status NOT IN ('COMMITTED','RECOVERED_COMPLETE') OR indexed_record_count = expected_record_count),
    CHECK(last_record_seq - first_record_seq + 1 = expected_record_count)
) STRICT;

CREATE TRIGGER IF NOT EXISTS trg_opcua_batch_file_format
BEFORE INSERT ON opcua_write_batches
WHEN (SELECT format FROM opcua_capture_files WHERE id = NEW.file_id) != 'UACAP_V1'
BEGIN SELECT RAISE(ABORT, 'opcua batch requires UACAP_V1 file'); END;

CREATE INDEX IF NOT EXISTS idx_opcua_capture_volume_status
    ON opcua_capture_files(volume_uid, status, file_seq);
CREATE INDEX IF NOT EXISTS idx_opcua_pcap_volume_status
    ON opcua_pcap_files(volume_uid, status, file_seq);
CREATE INDEX IF NOT EXISTS idx_opcua_batch_file_seq
    ON opcua_write_batches(file_id, first_record_seq);
`,
			})
		unifiedMigrations = append(unifiedMigrations, schemaMigration{
			version: 5,
			name:    "session-event-counter-names",
			ddl: `
DROP TRIGGER IF EXISTS trg_events_session_cnt;
DROP VIEW IF EXISTS v_session_stats;
ALTER TABLE sessions RENAME COLUMN total_frames TO total_events;
ALTER TABLE sessions RENAME COLUMN error_frames TO error_events;

CREATE TRIGGER IF NOT EXISTS trg_events_session_cnt AFTER INSERT ON events BEGIN
    UPDATE sessions
    SET total_events = total_events + 1,
        error_events = error_events + CASE WHEN new.status != 'SUCCESS' THEN 1 ELSE 0 END
    WHERE id = new.session_id;
END;

CREATE VIEW IF NOT EXISTS v_session_stats AS
SELECT
    s.id AS session_id,
    s.session_uid,
    s.protocol,
    s.target,
    datetime(s.started_at / 1000, 'unixepoch', 'localtime') AS started_time,
    s.total_events,
    s.error_events,
    CASE WHEN s.total_events > 0
        THEN round(s.error_events * 100.0 / s.total_events, 2)
        ELSE 0.0
    END AS error_rate_pct,
    round(AVG(e.rtt_us), 2) AS avg_rtt_us,
    MAX(e.rtt_us) AS max_rtt_us
FROM sessions s
LEFT JOIN events e ON e.session_id = s.id AND e.direction = 'RX'
GROUP BY s.id;
`,
		})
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
