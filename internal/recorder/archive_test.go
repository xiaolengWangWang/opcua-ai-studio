package recorder

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

func TestArchiveVolumePublishesVerifiedGzipAndManifest(t *testing.T) {
	r, source, _ := createTwoV16Volumes(t)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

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

func TestArchiveVolumeRejectsUnknownSchemaWithoutModifyingSource(t *testing.T) {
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
