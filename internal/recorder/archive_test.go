package recorder

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func createTwoV16Volumes(t *testing.T) (*UnifiedRecorder, string, string) {
	t.Helper()
	advance := fakeDay(t, time.Date(2026, 12, 5, 23, 59, 0, 0, time.Local))
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://archive-test:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirTX, Status: device.StatusSent, Raw: []byte{1, 2, 3},
	})
	time.Sleep(250 * time.Millisecond)
	first := r.Path()

	advance(2 * time.Minute)
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 2, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusSuccess, RTT: 82 * time.Microsecond,
		Raw: []byte{4, 5, 6},
	})
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}
	second := r.Path()
	if first == second {
		t.Fatal("expected two distinct daily volumes")
	}
	return r, first, second
}

func TestArchiveVolumeRefusesSQLiteOnlyArchiveWhenEvidenceFilesExist(t *testing.T) {
	r, source, _ := createTwoV16Volumes(t)
	root := filepath.Dir(source)
	rawPath := filepath.Join(root, "raw", "protocol", "capture.uacap")
	if err := os.MkdirAll(filepath.Dir(rawPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawPath, []byte{1}, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open(driverName, writeDSN(source))
	if err != nil {
		t.Fatal(err)
	}
	var volumeUID string
	if err := db.QueryRow("SELECT volume_uid FROM volume_meta WHERE id=1").Scan(&volumeUID); err != nil {
		db.Close()
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO opcua_capture_files
		(file_uid, volume_uid, format, relative_path, file_seq, record_count, size_bytes,
		 sha256, status, format_version, durable_size_bytes, indexed_size_bytes)
		VALUES ('capture-file-1', ?, 'UACAP_V1', 'raw/protocol/capture.uacap', 1, 0, ?,
		 ?, 3, 1, ?, ?)`, volumeUID, info.Size(),
		strings.Repeat("a", 64), info.Size(), info.Size())
	closeErr := db.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ArchiveVolume(context.Background(), source); err == nil ||
		!strings.Contains(err.Error(), "refusing SQLite-only archive") {
		t.Fatalf("archive must refuse to omit external evidence files, got %v", err)
	}
	if _, err := os.Stat(source + ".gz"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsafe SQLite-only archive was published: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveVolumePublishesVerifiedGzipAndManifest(t *testing.T) {
	r, source, _ := createTwoV16Volumes(t)
	entry, err := r.ArchiveVolume(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if entry.VolumeID == "" || entry.SHA256 == "" || entry.SourceBytes == 0 || entry.ArchiveBytes == 0 {
		t.Fatalf("incomplete archive entry: %+v", entry)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source volume must be retained until retention is implemented: %v", err)
	}
	if _, err := os.Stat(entry.ArchivePath); err != nil {
		t.Fatal(err)
	}
	if err := verifyGzipSHA256(entry.ArchivePath, entry.SHA256); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(entry.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest archiveManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.FormatVersion != 1 || manifest.Archive.VolumeID != entry.VolumeID ||
		manifest.Archive.SHA256 != entry.SHA256 || filepath.Base(manifest.Archive.ArchivePath) != filepath.Base(entry.ArchivePath) {
		t.Fatalf("archive manifest does not match published archive: %+v", manifest)
	}

	db1, release1, err := r.OpenArchiveReadOnly(context.Background(), entry.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	var restoredVolumeID string
	if err := db1.QueryRow("SELECT volume_uid FROM volume_meta WHERE id=1").Scan(&restoredVolumeID); err != nil {
		t.Fatal(err)
	}
	if restoredVolumeID != entry.VolumeID {
		t.Fatalf("restored volume ID = %s, want %s", restoredVolumeID, entry.VolumeID)
	}
	var queryOnly int
	if err := db1.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("archive reader query_only = %d, err=%v", queryOnly, err)
	}
	if _, err := db1.Exec("CREATE TABLE archive_write_forbidden(id INTEGER)"); err == nil {
		t.Fatal("archive reader accepted a write")
	}
	db2, release2, err := r.OpenArchiveReadOnly(context.Background(), entry.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	if db1 != db2 {
		t.Fatal("same archive did not reuse the cached read pool")
	}
	if err := release2(); err != nil {
		t.Fatal(err)
	}
	if err := release1(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveVolumeRejectsActiveVolumeAndBusyLease(t *testing.T) {
	r, source, _ := createTwoV16Volumes(t)
	if _, err := r.ArchiveVolume(context.Background(), r.Path()); !errors.Is(err, ErrActiveVolumeArchive) {
		t.Fatalf("active volume archive error = %v", err)
	}

	release, err := acquireSharedArchiveLease(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ArchiveVolume(context.Background(), source); !errors.Is(err, errArchiveLeaseUnavailable) {
		t.Fatalf("busy archive lease error = %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ArchiveVolume(context.Background(), source); err != nil {
		t.Fatalf("archive after releasing readers and closing writer: %v", err)
	}
}

func TestArchiveVolumeRejectsUnknownPathWithoutModifyingSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events-20261205-000.sqlite3")
	if err := os.WriteFile(path, []byte("not a SQLite v1.6 database"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// The recorder intentionally archives only files discovered in its own
	// volume directory, so a foreign path is rejected before it is opened.
	if _, err := r.ArchiveVolume(context.Background(), path); err == nil {
		t.Fatal("unknown source path should be rejected")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "not a SQLite v1.6 database" {
		t.Fatalf("unknown source was modified: %q, %v", data, err)
	}
}

func createThreeV16Volumes(t *testing.T) (*UnifiedRecorder, []string) {
	t.Helper()
	advance := fakeDay(t, time.Date(2026, 12, 5, 23, 59, 0, 0, time.Local))
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://archive-cache-test:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, 2)
	for i := 1; i <= 3; i++ {
		r.Record(session, device.Event{
			Time: time.Now().Add(time.Duration(i) * time.Millisecond), RequestID: uint64(i),
			Protocol: device.ProtocolOPCUA, Dir: device.DirRX, Status: device.StatusSuccess,
			Detail: "archive cache volume event",
		})
		if i < 3 {
			time.Sleep(250 * time.Millisecond)
			paths = append(paths, r.Path())
			if i == 2 {
				// The third write must roll into a third day so both archived
				// source volumes are inactive while the recorder remains open.
				advance(24 * time.Hour)
			} else {
				advance(2 * time.Minute)
			}
		} else if err := r.EndSession(session); err != nil {
			t.Fatal(err)
		}
	}
	return r, paths
}

func TestArchiveCacheWaitsForReadersAndEvictsLRU(t *testing.T) {
	r, sources := createThreeV16Volumes(t)
	if len(sources) != 2 {
		t.Fatalf("source volumes = %d, want 2", len(sources))
	}
	first, err := r.ArchiveVolume(context.Background(), sources[0])
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.ArchiveVolume(context.Background(), sources[1])
	if err != nil {
		t.Fatal(err)
	}
	r.archiveCache.max = 1

	db1, release1, err := r.OpenArchiveReadOnly(context.Background(), first.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := r.OpenArchiveReadOnly(ctx, second.ArchivePath); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cache should wait while the only entry has an active reader, got %v", err)
	}
	if err := release1(); err != nil {
		t.Fatal(err)
	}

	db2, release2, err := r.OpenArchiveReadOnly(context.Background(), second.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	if db2 == db1 {
		t.Fatal("different archive volumes unexpectedly share a database pool")
	}
	if err := db1.Ping(); err == nil {
		t.Fatal("least-recently-used archive pool was not closed after eviction")
	}
	if err := release2(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}
