package recorder

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func openUnifiedTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(t.TempDir(), "unified.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if err := migrateUnifiedSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestUnifiedSchemaMigrationsAreIdempotent(t *testing.T) {
	db := openUnifiedTestDB(t)
	var before string
	if err := db.QueryRow("SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := migrateUnifiedSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := db.QueryRow("SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before == "" || before != after {
		t.Fatalf("volume UID changed across idempotent migration: %q -> %q", before, after)
	}
	var migrations int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&migrations); err != nil {
		t.Fatal(err)
	}
	if migrations != len(unifiedMigrations) {
		t.Fatalf("applied migrations = %d, want %d", migrations, len(unifiedMigrations))
	}
}

func TestUnifiedSchemaStrictTablesAndForeignKeys(t *testing.T) {
	db := openUnifiedTestDB(t)
	for _, table := range []string{"schema_migrations", "volume_meta", "sessions", "events", "event_payloads", "series", "samples", "volume_archives", "volume_archive_items", "opcua_capture_files", "opcua_pcap_files", "opcua_write_batches"} {
		var strict int
		if err := db.QueryRow("SELECT strict FROM pragma_table_list WHERE name = ?", table).Scan(&strict); err != nil {
			t.Fatalf("read STRICT status for %s: %v", table, err)
		}
		if strict != 1 {
			t.Errorf("%s is not a STRICT table", table)
		}
	}
	if _, err := db.Exec("INSERT INTO sessions(session_uid, protocol, target, started_at) VALUES('session-1', 'opcua', 'opc.tcp://localhost:4840', 1000)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(session_id, direction, status, created_at, summary) VALUES(1, 'RX', 'TIMEOUT', 2000, 'heartbeat timeout')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO event_payloads(event_id, raw_bytes) VALUES(1, x'010203')"); err != nil {
		t.Fatal(err)
	}
	var total, failed int
	if err := db.QueryRow("SELECT total_events, error_events FROM sessions WHERE id = 1").Scan(&total, &failed); err != nil {
		t.Fatal(err)
	}
	if total != 1 || failed != 1 {
		t.Fatalf("session counters = %d/%d, want 1/1", total, failed)
	}
	var payloadHex string
	if err := db.QueryRow("SELECT payload_hex FROM v_events_readable WHERE id = 1").Scan(&payloadHex); err != nil {
		t.Fatal(err)
	}
	if payloadHex != "010203" {
		t.Fatalf("payload_hex = %q, want 010203", payloadHex)
	}
	var fkErrors int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&fkErrors); err != nil {
		t.Fatal(err)
	}
	if fkErrors != 0 {
		t.Fatalf("foreign key violations = %d", fkErrors)
	}
}

func TestUnifiedSchemaFTSAndManagementViews(t *testing.T) {
	db := openUnifiedTestDB(t)
	if _, err := db.Exec("INSERT INTO sessions(session_uid, protocol, target, started_at) VALUES('session-fts', 'opcua', 'local', 1000)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(session_id, direction, status, created_at, rtt_us, summary) VALUES(1, 'RX', 'TIMEOUT', 2000, 82, 'server heartbeat timeout')"); err != nil {
		t.Fatal(err)
	}
	var matches int
	if err := db.QueryRow("SELECT COUNT(*) FROM events_fts WHERE events_fts MATCH 'heartbeat'").Scan(&matches); err != nil {
		t.Fatal(err)
	}
	if matches != 1 {
		t.Fatalf("FTS matches = %d, want 1", matches)
	}
	var total, failed, average int
	if err := db.QueryRow("SELECT total_events, error_events, CAST(avg_rtt_us AS INTEGER) FROM v_session_stats WHERE session_id = 1").Scan(&total, &failed, &average); err != nil {
		t.Fatal(err)
	}
	if total != 1 || failed != 1 || average != 82 {
		t.Fatalf("session stats = %d/%d/%d, want 1/1/82", total, failed, average)
	}
	var recent int
	if err := db.QueryRow("SELECT COUNT(*) FROM v_recent_errors WHERE session_uid = 'session-fts'").Scan(&recent); err != nil {
		t.Fatal(err)
	}
	if recent != 1 {
		t.Fatalf("recent errors = %d, want 1", recent)
	}
}


func TestMigrationRenamesSessionFrameCountersWithoutDataLoss(t *testing.T) {
	db := openUnifiedTestDB(t)
	if _, err := db.Exec("INSERT INTO sessions(session_uid, protocol, target, started_at) VALUES('legacy-counter-session', 'opcua', 'opc.tcp://localhost:4840', 1000)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(session_id, direction, status, created_at, summary) VALUES(1, 'RX', 'TIMEOUT', 2000, 'legacy timeout')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TRIGGER IF EXISTS trg_events_session_cnt; DROP VIEW IF EXISTS v_session_stats; ALTER TABLE sessions RENAME COLUMN total_events TO total_frames; ALTER TABLE sessions RENAME COLUMN error_events TO error_frames; DELETE FROM schema_migrations WHERE version=5"); err != nil {
		t.Fatal(err)
	}
	if err := migrateUnifiedSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	var total, failed int
	if err := db.QueryRow("SELECT total_events, error_events FROM sessions WHERE session_uid='legacy-counter-session'").Scan(&total, &failed); err != nil {
		t.Fatal(err)
	}
	if total != 1 || failed != 1 {
		t.Fatalf("migrated counters = %d/%d, want 1/1", total, failed)
	}
	var viewTotal, viewFailed int
	if err := db.QueryRow("SELECT total_events, error_events FROM v_session_stats WHERE session_id=1").Scan(&viewTotal, &viewFailed); err != nil {
		t.Fatal(err)
	}
	if viewTotal != 1 || viewFailed != 1 {
		t.Fatalf("migrated view counters = %d/%d, want 1/1", viewTotal, viewFailed)
	}
}
