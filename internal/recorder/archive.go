package recorder

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

var (
	ErrActiveVolumeArchive = errors.New("cannot archive the active SQLite volume")
	ErrArchiveNotV16       = errors.New("archive source is not a SQLite v1.6 volume")
)

type ArchiveEntry struct {
	VolumeID     string `json:"volume_id"`
	SourcePath   string `json:"source_path"`
	ArchivePath  string `json:"archive_path"`
	ManifestPath string `json:"manifest_path"`
	SHA256       string `json:"sha256"`
	SourceBytes  int64  `json:"source_bytes"`
	ArchiveBytes int64  `json:"archive_bytes"`
	CreatedAtUTC string `json:"created_at_utc"`
}

type archiveManifest struct {
	FormatVersion int          `json:"format_version"`
	Archive       ArchiveEntry `json:"archive"`
}

// ArchiveVolume checkpoints and verifies a closed v1.6 volume, then publishes
// a gzip archive and per-volume manifest. The source database is deliberately
// retained; source deletion belongs to the later verified-retention stage.
func (u *UnifiedRecorder) ArchiveVolume(ctx context.Context, sourcePath string) (ArchiveEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if sourcePath == "" {
		return ArchiveEntry{}, errors.New("archive source path is required")
	}
	absolute, err := filepath.Abs(sourcePath)
	if err != nil {
		return ArchiveEntry{}, err
	}
	rootDir, err := filepath.Abs(filepath.Dir(u.root))
	if err != nil {
		return ArchiveEntry{}, err
	}
	if filepath.Clean(filepath.Dir(absolute)) != filepath.Clean(rootDir) {
		return ArchiveEntry{}, errors.New("archive source must be a volume in the recorder directory")
	}

	u.writeMu.Lock()
	activePath := u.path
	u.writeMu.Unlock()
	activeAbsolute, err := filepath.Abs(activePath)
	if err != nil {
		return ArchiveEntry{}, err
	}
	u.mu.RLock()
	closed := u.closed
	u.mu.RUnlock()
	if filepath.Clean(absolute) == filepath.Clean(activeAbsolute) && !closed {
		return ArchiveEntry{}, ErrActiveVolumeArchive
	}

	files, err := u.Files()
	if err != nil {
		return ArchiveEntry{}, err
	}
	known := false
	for _, path := range files {
		got, absErr := filepath.Abs(path)
		if absErr == nil && filepath.Clean(got) == filepath.Clean(absolute) {
			known = true
			break
		}
	}
	if !known {
		return ArchiveEntry{}, fmt.Errorf("archive source is not a known SQLite volume: %s", filepath.Base(absolute))
	}

	release, ok, err := tryExclusiveArchiveLease(absolute)
	if err != nil {
		return ArchiveEntry{}, err
	}
	if !ok {
		return ArchiveEntry{}, errArchiveLeaseUnavailable
	}
	defer release()

	volumeID, err := checkpointV16Volume(ctx, absolute)
	if err != nil {
		return ArchiveEntry{}, err
	}
	if err := ctx.Err(); err != nil {
		return ArchiveEntry{}, err
	}
	if err := ensureNoExternalEvidenceFiles(ctx, absolute, volumeID); err != nil {
		return ArchiveEntry{}, err
	}

	source, err := os.Open(absolute)
	if err != nil {
		return ArchiveEntry{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return ArchiveEntry{}, err
	}
	if info.Size() <= 0 || info.Size() > MaxFileBytes {
		return ArchiveEntry{}, fmt.Errorf("SQLite v1.6 source size %d is outside the %d-byte volume limit", info.Size(), MaxFileBytes)
	}
	hash := sha256.New()
	archivePath := absolute + ".gz"
	if _, err := os.Stat(archivePath); err == nil {
		return ArchiveEntry{}, fmt.Errorf("archive already exists: %s", archivePath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return ArchiveEntry{}, err
	}

	tmp, err := os.CreateTemp(rootDir, ".sqlite-archive-*.tmp")
	if err != nil {
		return ArchiveEntry{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return ArchiveEntry{}, err
	}
	gz, err := gzip.NewWriterLevel(tmp, gzip.DefaultCompression)
	if err != nil {
		_ = tmp.Close()
		return ArchiveEntry{}, err
	}
	if _, err := copyContext(gz, io.TeeReader(source, hash), ctx); err != nil {
		_ = gz.Close()
		_ = tmp.Close()
		return ArchiveEntry{}, err
	}
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		return ArchiveEntry{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return ArchiveEntry{}, err
	}
	if err := tmp.Close(); err != nil {
		return ArchiveEntry{}, err
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	if err := verifyGzipSHA256(tmpPath, sum); err != nil {
		return ArchiveEntry{}, err
	}
	if err := ctx.Err(); err != nil {
		return ArchiveEntry{}, err
	}
	if err := os.Rename(tmpPath, archivePath); err != nil {
		return ArchiveEntry{}, err
	}
	if err := syncArchiveDirectory(rootDir); err != nil {
		_ = os.Remove(archivePath)
		return ArchiveEntry{}, err
	}
	archiveInfo, err := os.Stat(archivePath)
	if err != nil {
		_ = os.Remove(archivePath)
		return ArchiveEntry{}, err
	}

	entry := ArchiveEntry{
		VolumeID:     volumeID,
		SourcePath:   absolute,
		ArchivePath:  archivePath,
		SHA256:       sum,
		SourceBytes:  info.Size(),
		ArchiveBytes: archiveInfo.Size(),
		CreatedAtUTC: time.Now().UTC().Format(time.RFC3339Nano),
	}
	manifestDir := filepath.Join(rootDir, "archives")
	if err := os.MkdirAll(manifestDir, 0o700); err != nil {
		_ = os.Remove(archivePath)
		return ArchiveEntry{}, err
	}
	entry.ManifestPath = filepath.Join(manifestDir, volumeID+".json")
	if err := writeArchiveManifest(entry.ManifestPath, entry); err != nil {
		_ = os.Remove(archivePath)
		return ArchiveEntry{}, err
	}
	return entry, nil
}

func ensureNoExternalEvidenceFiles(ctx context.Context, databasePath, volumeUID string) error {
	db, err := sql.Open(driverName, readOnlyDSN(databasePath))
	if err != nil {
		return err
	}
	defer db.Close()
	for _, table := range []string{"opcua_capture_files", "opcua_pcap_files"} {
		var exists int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			continue
		}
		var count int64
		query := "SELECT COUNT(*) FROM " + table + " WHERE volume_uid=?"
		if err := db.QueryRowContext(ctx, query, volumeUID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("refusing SQLite-only archive: Volume %s has %d registered records in %s; raw segments/PCAPNG must be packaged and verified with index.sqlite", volumeUID, count, table)
		}
	}
	return nil
}

func checkpointV16Volume(ctx context.Context, path string) (string, error) {
	db, err := sql.Open(driverName, fileURI(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return "", err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return "", fmt.Errorf("ping archive source: %w", err)
	}
	var version int
	var volumeID string
	if err := db.QueryRowContext(ctx, "SELECT schema_version, volume_uid FROM volume_meta WHERE id = 1").Scan(&version, &volumeID); err != nil {
		return "", errors.Join(ErrArchiveNotV16, err)
	}
	if version != unifiedSchemaVersion || volumeID == "" {
		return "", ErrArchiveNotV16
	}
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return "", err
	}
	if journal != "wal" {
		return "", fmt.Errorf("archive source journal mode is %q, want wal", journal)
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return "", fmt.Errorf("checkpoint SQLite volume: %w", err)
	}
	if busy != 0 || checkpointed < logFrames {
		return "", fmt.Errorf("WAL checkpoint incomplete: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointed)
	}
	if err := verifySQLiteIntegrity(ctx, db); err != nil {
		return "", err
	}
	if err := db.Close(); err != nil {
		return "", fmt.Errorf("close checkpointed SQLite volume: %w", err)
	}
	if walInfo, err := os.Stat(path + "-wal"); err == nil && walInfo.Size() > 0 {
		return "", fmt.Errorf("WAL remains after TRUNCATE checkpoint: %d bytes", walInfo.Size())
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return volumeID, nil
}

func verifySQLiteIntegrity(ctx context.Context, db *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return fmt.Errorf("SQLite integrity_check: %w", err)
	}
	if integrity != "ok" {
		return fmt.Errorf("SQLite integrity_check failed: %s", integrity)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("SQLite foreign_key_check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowID sql.NullInt64
		var foreignKeyID int
		if err := rows.Scan(&table, &rowID, &parent, &foreignKeyID); err != nil {
			return fmt.Errorf("read SQLite foreign_key_check result: %w", err)
		}
		return fmt.Errorf("SQLite foreign-key violation: table=%s rowid=%v parent=%s fkid=%d", table, rowID, parent, foreignKeyID)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("SQLite foreign_key_check rows: %w", err)
	}
	return nil
}

func copyContext(dst io.Writer, src io.Reader, ctx context.Context) (int64, error) {
	buffer := make([]byte, 64*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buffer)
		if n > 0 {
			written, writeErr := dst.Write(buffer[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if errors.Is(readErr, io.EOF) {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

func verifyGzipSHA256(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, gz)
	closeErr := gz.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return fmt.Errorf("verify gzip archive stream: %w", err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != expected {
		return fmt.Errorf("archive SHA-256 mismatch: got %s want %s", got, expected)
	}
	return nil
}

func writeArchiveManifest(path string, entry ArchiveEntry) error {
	manifest := archiveManifest{FormatVersion: 1, Archive: entry}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".archive-manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("archive manifest already exists: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if err := syncArchiveDirectory(dir); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func syncArchiveDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
