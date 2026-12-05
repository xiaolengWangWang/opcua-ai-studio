package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneSkipsLeasedArchive(t *testing.T) {
	fakeDay(t, time.Date(2026, 12, 5, 12, 0, 0, 0, time.Local))
	dir := t.TempDir()
	archive := filepath.Join(dir, "packets-20261204-001.sqlite3")
	if err := os.WriteFile(archive, make([]byte, 128), 0o600); err != nil {
		t.Fatal(err)
	}

	r, err := OpenDaily(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	oldLimit := MaxTotalBytes
	MaxTotalBytes = 1
	t.Cleanup(func() { MaxTotalBytes = oldLimit })

	release, err := holdTestSharedLease(archive + ".lease")
	if err != nil {
		t.Fatal(err)
	}
	released := false
	t.Cleanup(func() {
		if !released {
			_ = release()
		}
	})

	r.dbMu.Lock()
	r.pruneFilesLocked()
	r.dbMu.Unlock()
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("pruning removed an archive protected by a shared lease: %v", err)
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}
	released = true

	r.dbMu.Lock()
	r.pruneFilesLocked()
	r.dbMu.Unlock()
	if _, err := os.Stat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive should be pruned after the shared lease is released; stat err = %v", err)
	}
}
