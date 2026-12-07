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
	"strings"
	"sync"
	"time"
)

var ErrArchiveCacheClosed = errors.New("SQLite archive cache is closed")

type archiveCacheEntry struct {
	volumeID      string
	pool          *unifiedReadPool
	cachePath     string
	archiveRelease func() error
	refs          int
	loading       bool
	ready         chan struct{}
	lastUsed      time.Time
}

type archiveReadCache struct {
	mu      sync.Mutex
	entries map[string]*archiveCacheEntry
	max     int
	dir     string
	profile ReadProfile
	notify  chan struct{}
	closed  bool
}

func newArchiveReadCache(dir string, profile ReadProfile, maxEntries int) *archiveReadCache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &archiveReadCache{
		entries: make(map[string]*archiveCacheEntry),
		max:     maxEntries,
		dir:     dir,
		profile: profile,
		notify:  make(chan struct{}),
	}
}

func (c *archiveReadCache) signalLocked() {
	close(c.notify)
	c.notify = make(chan struct{})
}

func (c *archiveReadCache) Open(ctx context.Context, archivePath string) (*sql.DB, func() error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absolute, err := filepath.Abs(archivePath)
	if err != nil {
		return nil, nil, err
	}
	manifest, err := findArchiveManifest(absolute)
	if err != nil {
		return nil, nil, err
	}
	if manifest.SourceBytes <= 0 || manifest.SourceBytes > MaxFileBytes {
		return nil, nil, fmt.Errorf("archive source size %d is outside the v1.6 volume limit", manifest.SourceBytes)
	}
	if len(manifest.SHA256) != sha256.Size*2 {
		return nil, nil, errors.New("archive manifest has an invalid SHA-256 value")
	}
	if _, err := hex.DecodeString(manifest.SHA256); err != nil {
		return nil, nil, fmt.Errorf("archive manifest SHA-256: %w", err)
	}
	if _, err := os.Stat(absolute); err != nil {
		return nil, nil, err
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		archiveRelease, err := acquireSharedArchiveLease(absolute)
		if err != nil {
			return nil, nil, err
		}

		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			_ = archiveRelease()
			return nil, nil, ErrArchiveCacheClosed
		}
		if current := c.entries[manifest.VolumeID]; current != nil {
			if current.loading {
				ready := current.ready
				c.mu.Unlock()
				_ = archiveRelease()
				select {
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				case <-ready:
					continue
				}
			}
			current.refs++
			current.lastUsed = time.Now()
			db := current.pool.db
			c.mu.Unlock()
			_ = archiveRelease()
			return db, c.releaseHandle(current), nil
		}

		if len(c.entries) >= c.max {
			victim := c.oldestUnusedLocked()
			if victim != nil {
				delete(c.entries, victim.volumeID)
				c.signalLocked()
				c.mu.Unlock()
				closeErr := closeArchiveCacheEntry(victim)
				_ = archiveRelease()
				if closeErr != nil {
					return nil, nil, closeErr
				}
				continue
			}
			notify := c.notify
			c.mu.Unlock()
			_ = archiveRelease()
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-notify:
				continue
			}
		}

		placeholder := &archiveCacheEntry{
			volumeID:       manifest.VolumeID,
			archiveRelease: archiveRelease,
			loading:        true,
			ready:          make(chan struct{}),
			lastUsed:       time.Now(),
		}
		c.entries[manifest.VolumeID] = placeholder
		c.mu.Unlock()

		pool, cachePath, loadErr := c.decompress(ctx, absolute, manifest)
		c.mu.Lock()
		if loadErr != nil || c.closed {
			delete(c.entries, manifest.VolumeID)
			close(placeholder.ready)
			c.signalLocked()
			c.mu.Unlock()
			if pool != nil {
				_ = pool.Close()
			}
			if cachePath != "" {
				_ = os.Remove(cachePath)
			}
			_ = archiveRelease()
			if loadErr != nil {
				return nil, nil, loadErr
			}
			return nil, nil, ErrArchiveCacheClosed
		}
		placeholder.pool = pool
		placeholder.cachePath = cachePath
		placeholder.loading = false
		placeholder.refs = 1
		placeholder.lastUsed = time.Now()
		close(placeholder.ready)
		c.signalLocked()
		db := pool.db
		c.mu.Unlock()
		return db, c.releaseHandle(placeholder), nil
	}
}

func (c *archiveReadCache) oldestUnusedLocked() *archiveCacheEntry {
	var oldest *archiveCacheEntry
	for _, entry := range c.entries {
		if entry.loading || entry.refs != 0 {
			continue
		}
		if oldest == nil || entry.lastUsed.Before(oldest.lastUsed) {
			oldest = entry
		}
	}
	return oldest
}

func (c *archiveReadCache) releaseHandle(entry *archiveCacheEntry) func() error {
	var once sync.Once
	return func() error {
		once.Do(func() {
			c.mu.Lock()
			if entry.refs > 0 {
				entry.refs--
			}
			entry.lastUsed = time.Now()
			c.signalLocked()
			c.mu.Unlock()
		})
		return nil
	}
}

func (c *archiveReadCache) decompress(ctx context.Context, archivePath string, manifest ArchiveEntry) (*unifiedReadPool, string, error) {
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, "", err
	}
	tmp, err := os.CreateTemp(c.dir, "v16-"+manifest.VolumeID+"-*.sqlite3")
	if err != nil {
		return nil, "", err
	}
	cachePath := tmp.Name()
	removeOnError := true
	defer func() {
		if removeOnError {
			_ = os.Remove(cachePath)
		}
	}()

	archive, err := os.Open(archivePath)
	if err != nil {
		_ = tmp.Close()
		return nil, "", err
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		_ = archive.Close()
		_ = tmp.Close()
		return nil, "", err
	}
	hash := sha256.New()
	written, copyErr := copyContext(tmp, io.LimitReader(io.TeeReader(gz, hash), manifest.SourceBytes+1), ctx)
	gzipErr := gz.Close()
	archiveErr := archive.Close()
	if err := errors.Join(copyErr, gzipErr, archiveErr); err != nil {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("decompress SQLite archive: %w", err)
	}
	if written != manifest.SourceBytes {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("archive size mismatch: got %d bytes want %d", written, manifest.SourceBytes)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != manifest.SHA256 {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("archive SHA-256 mismatch: got %s want %s", got, manifest.SHA256)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, "", err
	}
	if err := tmp.Close(); err != nil {
		return nil, "", err
	}
	pool, err := openUnifiedReadOnly(cachePath, c.profile)
	if err != nil {
		return nil, "", err
	}
	var actualVolumeID string
	if err := pool.db.QueryRow("SELECT volume_uid FROM volume_meta WHERE id = 1").Scan(&actualVolumeID); err != nil {
		_ = pool.Close()
		return nil, "", err
	}
	if actualVolumeID != manifest.VolumeID {
		_ = pool.Close()
		return nil, "", fmt.Errorf("archive volume ID mismatch: got %s want %s", actualVolumeID, manifest.VolumeID)
	}
	if err := verifySQLiteIntegrity(ctx, pool.db); err != nil {
		_ = pool.Close()
		return nil, "", err
	}
	removeOnError = false
	return pool, cachePath, nil
}

func (c *archiveReadCache) Close() error {
	c.mu.Lock()
	c.closed = true
	c.signalLocked()
	c.mu.Unlock()

	for {
		c.mu.Lock()
		busy := false
		for _, entry := range c.entries {
			if entry.loading || entry.refs != 0 {
				busy = true
				break
			}
		}
		if busy {
			notify := c.notify
			c.mu.Unlock()
			<-notify
			continue
		}
		entries := make([]*archiveCacheEntry, 0, len(c.entries))
		for _, entry := range c.entries {
			entries = append(entries, entry)
		}
		c.entries = make(map[string]*archiveCacheEntry)
		c.signalLocked()
		c.mu.Unlock()

		var err error
		for _, entry := range entries {
			err = errors.Join(err, closeArchiveCacheEntry(entry))
		}
		return err
	}
}

func closeArchiveCacheEntry(entry *archiveCacheEntry) error {
	if entry == nil {
		return nil
	}
	var err error
	if entry.pool != nil {
		err = errors.Join(err, entry.pool.Close())
	}
	if entry.cachePath != "" {
		if removeErr := os.Remove(entry.cachePath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	if entry.archiveRelease != nil {
		err = errors.Join(err, entry.archiveRelease())
	}
	return err
}

func findArchiveManifest(archivePath string) (ArchiveEntry, error) {
	absolute, err := filepath.Abs(archivePath)
	if err != nil {
		return ArchiveEntry{}, err
	}
	dir := filepath.Join(filepath.Dir(absolute), "archives")
	files, err := os.ReadDir(dir)
	if err != nil {
		return ArchiveEntry{}, err
	}
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(strings.ToLower(file.Name()), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return ArchiveEntry{}, err
		}
		var manifest archiveManifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			return ArchiveEntry{}, fmt.Errorf("decode archive manifest %s: %w", file.Name(), err)
		}
		got, err := filepath.Abs(manifest.Archive.ArchivePath)
		if err != nil {
			return ArchiveEntry{}, err
		}
		if manifest.FormatVersion == 1 && filepath.Clean(got) == filepath.Clean(absolute) {
			return manifest.Archive, nil
		}
	}
	return ArchiveEntry{}, os.ErrNotExist
}
