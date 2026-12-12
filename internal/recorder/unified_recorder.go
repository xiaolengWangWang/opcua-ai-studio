package recorder

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"opcua-ai-studio/internal/device"
)

const (
	unifiedQueueCapacity = 4096
	unifiedBatchSize     = 100
	unifiedFlushInterval = 150 * time.Millisecond
	unifiedSystemSession = int64(0)
	unifiedSystemUID     = "00000000-0000-4000-8000-000000000000"
)

type unifiedSessionMeta struct {
	uid        string
	protocol   string
	target     string
	configJSON string
	startedAt  int64
	endedAt    sql.NullInt64
}

type unifiedItemKind uint8

const (
	unifiedPacket unifiedItemKind = iota
	unifiedLine
	unifiedConnection
	unifiedSamples
	unifiedEndSession
)

type unifiedItem struct {
	kind    unifiedItemKind
	session int64
	packet  device.Event
	line    *Line
	conn    *Connection
	block   *block
	endAt   int64
	ack     chan error
	outcomeUnknown bool // retained item; never automatically replay
}

// UnifiedRecorder writes all new v1.6 event volumes for Desktop, Web and CLI.
// Legacy Recorder remains available only for reading and regression tests.
type UnifiedRecorder struct {
	root string
	path string
	db   *sql.DB
	profile ReadProfile

	activeReadMu sync.RWMutex
	activeRead   *unifiedReadPool
	archiveCache *archiveReadCache

	writeMu     sync.Mutex
	leaseRelease func() error

	mu        sync.RWMutex
	closed    bool
	failed    bool
	writeErr  error
	failedBatch []unifiedItem
	recoveryMu sync.Mutex
	persistedFailed int
	pendingEvidencePath string
	pendingEvidenceEnd int
	evidenceSync func(string) error // optional fault injection, configured before use
	recoveryErr error
	sessions      map[int64]unifiedSessionMeta // keyed by the process-stable logical session key
	localSessions map[int64]int64              // logical key -> current-volume sessions.id
	running       map[int64]bool

	sendMu sync.Mutex
	ch     chan unifiedItem
	done   chan struct{}
	once   sync.Once
	closeErr error

	sampleMu sync.Mutex
	blocks   map[[2]string]*block

	Dropped        atomic.Int64
	Uncommitted    atomic.Int64
	OutcomeUnknown atomic.Int64
}

func OpenUnifiedDaily(dir string) (*UnifiedRecorder, error) {
	return OpenUnifiedDailyWithProfile(dir, ProfileDesktop)
}

// OpenUnifiedDailyWithProfile opens a new v1.6 recorder with the requested
// bounded read-pool profile. Existing legacy packets.sqlite3 files are untouched.
func OpenUnifiedDailyWithProfile(dir string, profile ReadProfile) (*UnifiedRecorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	u := &UnifiedRecorder{
		root:     filepath.Join(dir, "events.sqlite3"),
		profile:  profile,
		sessions:      make(map[int64]unifiedSessionMeta),
		localSessions: make(map[int64]int64),
		running:       make(map[int64]bool),
		blocks:   make(map[[2]string]*block),
		ch:       make(chan unifiedItem, unifiedQueueCapacity),
		done:     make(chan struct{}),
	}
	helper := &Recorder{root: u.root, daily: true}
	files, err := helper.Files()
	if err != nil {
		return nil, err
	}
	var release func() error
	if len(files) > 0 && helper.fileDay(files[len(files)-1]) == today() {
		u.path = files[len(files)-1]
		release, err = acquireSharedArchiveLease(u.path)
		if err==nil {
			// Check under the shared lease, after any exclusive archive
			// operation has finished, before opening the source for writes.
			_,statErr:=os.Lstat(u.path+".gz")
			if statErr==nil {
				if releaseErr:=release();releaseErr!=nil{return nil,releaseErr}
				u.path,release,err=helper.reserveFile()
			}else if !os.IsNotExist(statErr){
				return nil,errors.Join(statErr,release())
			}
		}
	} else {
		u.path, release, err = helper.reserveFile()
	}
	if err != nil {
		return nil, fmt.Errorf("reserve SQLite v1.6 volume: %w", err)
	}
	u.db, err = openUnifiedDatabase(u.path)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open SQLite v1.6 volume %s: %w", u.path, err), release())
	}
	u.leaseRelease = release
	if err := u.ensureSystemSession(); err != nil {
		return nil, errors.Join(err, u.db.Close(), u.leaseRelease())
	}
	u.activeRead, err = openUnifiedReadOnly(u.path, u.profile)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open SQLite v1.6 active read pool: %w", err), u.db.Close(), u.leaseRelease())
	}
	u.archiveCache = newArchiveReadCache(filepath.Join(filepath.Dir(u.root), "archive-cache"), u.profile, 3)
	go u.loop()
	return u, nil
}

func openUnifiedDatabase(path string) (*sql.DB, error) {
	release, err := acquireDatabaseInitLease(path)
	if err != nil {
		return nil, err
	}
	db, err := initUnifiedDatabase(path)
	releaseErr := release()
	if err != nil {
		return nil, errors.Join(err, releaseErr)
	}
	if releaseErr != nil {
		return nil, errors.Join(releaseErr, db.Close())
	}
	return db, nil
}

func initUnifiedDatabase(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping SQLite writer: %w", err)
	}
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("read SQLite journal mode: %w", err)
	}
	if !strings.EqualFold(journal, "wal") {
		if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("enable SQLite WAL: %w", err)
		}
	}
	if !strings.EqualFold(journal, "wal") {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite journal mode is %q, want WAL", journal)
	}
	if err := migrateUnifiedSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	var pageSize, pageCount int64
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount); err != nil {
		_ = db.Close()
		return nil, err
	}
	if pageSize <= 0 {
		_ = db.Close()
		return nil, errors.New("SQLite returned an invalid page size")
	}
	maxPages := MaxFileBytes / pageSize
	if pageCount > maxPages {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite v1.6 volume exceeds %d-byte page limit", MaxFileBytes)
	}
	var actual int64
	if err := db.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count = %d", maxPages)).Scan(&actual); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set SQLite volume page limit: %w", err)
	}
	if actual > maxPages {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite page limit %d exceeds configured %d", actual, maxPages)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA journal_size_limit = 0"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set SQLite WAL size limit: %w", err)
	}
	return db, nil
}

func (u *UnifiedRecorder) ensureSystemSession() error {
	meta := unifiedSessionMeta{
		uid:        unifiedSystemUID,
		protocol:   "opcua",
		target:     "local",
		configJSON: `{"system":true}`,
		startedAt:  time.Now().UTC().UnixMilli(),
	}
	if err := insertUnifiedSession(u.db, unifiedSystemSession, meta); err != nil {
		return fmt.Errorf("create system session: %w", err)
	}
	u.mu.Lock()
	u.sessions[unifiedSystemSession] = meta
	u.localSessions[unifiedSystemSession] = unifiedSystemSession
	u.mu.Unlock()
	return nil
}

func insertUnifiedSession(db *sql.DB, id int64, meta unifiedSessionMeta) error {
	_, err := db.Exec(`INSERT OR IGNORE INTO sessions
		(id, session_uid, protocol, target, config_json, started_at, ended_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, meta.uid, meta.protocol, meta.target, meta.configJSON, meta.startedAt, nullInt64(meta.endedAt))
	return err
}

// insertUnifiedSessionAuto creates a volume-local row and returns its primary key.
func insertUnifiedSessionAuto(db *sql.DB, meta unifiedSessionMeta) (int64, error) {
	result, err := db.Exec(`INSERT INTO sessions
		(session_uid, protocol, target, config_json, started_at, ended_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		meta.uid, meta.protocol, meta.target, meta.configJSON, meta.startedAt, nullInt64(meta.endedAt))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func nullInt64(n sql.NullInt64) any {
	if n.Valid {
		return n.Int64
	}
	return nil
}

func unifiedProtocol(p device.Protocol) string {
	switch p {
	case device.ProtocolOPCUA:
		return "opcua"
	case device.ProtocolModbusTCP, device.ProtocolRTUOverTCP, device.ProtocolASCIIOverTCP,
		device.ProtocolModbusRTU, device.ProtocolModbusASCII:
		return "modbus"
	default:
		return "opcua"
	}
}

func (u *UnifiedRecorder) Path() string {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	return u.path
}

func (u *UnifiedRecorder) Files() ([]string, error) {
	return (&Recorder{root: u.root, daily: true}).Files()
}

// OpenArchiveReadOnly opens a verified compressed volume through the bounded
// decompression cache. Call the returned release function after all queries;
// callers must not close the shared *sql.DB themselves.
func (u *UnifiedRecorder) OpenArchiveReadOnly(ctx context.Context, archivePath string) (*sql.DB, func() error, error) {
	if u.archiveCache == nil {
		return nil, nil, errors.New("SQLite archive cache is unavailable")
	}
	return u.archiveCache.Open(ctx, archivePath)
}

func (u *UnifiedRecorder) StartSession(protocol device.Protocol, target string, window int) (int64, error) {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	if err := u.checkOpen(); err != nil {
		return 0, err
	}
	id, err := nextSessionID()
	if err != nil {
		return 0, err
	}
	uid, err := newVolumeUID()
	if err != nil {
		return 0, err
	}
	config, err := json.Marshal(map[string]any{"window": window, "session_key": id})
	if err != nil {
		return 0, err
	}
	meta := unifiedSessionMeta{
		uid: uid, protocol: unifiedProtocol(protocol), target: target,
		configJSON: string(config), startedAt: time.Now().UTC().UnixMilli(),
	}
	if err := u.rotateIfNeededLocked(nil); err != nil {
		return 0, err
	}
	localID, err := insertUnifiedSessionAuto(u.db, meta)
	if err != nil {
		return 0, err
	}
	u.mu.Lock()
	u.sessions[id] = meta
	u.localSessions[id] = localID
	u.running[id] = true
	u.mu.Unlock()
	return id, nil
}

func (u *UnifiedRecorder) EndSession(id int64) error {
	if id == 0 {
		return nil
	}
	ack := make(chan error, 1)
	if err := u.enqueueWait(unifiedItem{kind: unifiedEndSession, session: id, endAt: time.Now().UTC().UnixMilli(), ack: ack}); err != nil {
		return err
	}
	return <-ack
}

func (u *UnifiedRecorder) Running(id int64) bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.running[id]
}

func (u *UnifiedRecorder) Record(session int64, p device.Event) {
	if p.Time.IsZero() {
		p.Time = time.Now()
	}
	u.enqueue(unifiedItem{kind: unifiedPacket, session: session, packet: p.Clone()})
}

func (u *UnifiedRecorder) Line(session int64, at time.Time, text string) {
	if at.IsZero() {
		at = time.Now()
	}
	line := Line{Time: at, Session: session, Text: text}
	u.enqueue(unifiedItem{kind: unifiedLine, session: session, line: &line})
}

func (u *UnifiedRecorder) Connect(c Connection) {
	if c.Time.IsZero() {
		c.Time = time.Now()
	}
	u.enqueue(unifiedItem{kind: unifiedConnection, session: c.Session, conn: &c})
}

func (u *UnifiedRecorder) Sample(target string, values map[string]Sample) {
	if len(values) == 0 {
		return
	}
	// Use the same sendMu -> sampleMu lock order as Close. Keep sendMu while
	// transferring completed blocks so Close cannot close the queue between
	// removing a block from memory and enqueueing it.
	u.sendMu.Lock()
	defer u.sendMu.Unlock()

	u.sampleMu.Lock()
	u.mu.RLock()
	unavailable := u.closed || u.failed
	u.mu.RUnlock()
	if unavailable {
		u.sampleMu.Unlock()
		u.Dropped.Add(int64(len(values)))
		return
	}
	var ready []*block
	if u.blocks == nil {
		u.blocks = make(map[[2]string]*block)
	}
	for node, sample := range values {
		key := [2]string{target, node}
		b := u.blocks[key]
		if b == nil {
			b = &block{target: target, node: node}
			u.blocks[key] = b
		}
		b.samples = append(b.samples, sample)
		if len(b.samples) >= blockSamples {
			ready = append(ready, b)
			delete(u.blocks, key)
		}
	}
	u.sampleMu.Unlock()
	for _, b := range ready {
		u.ch <- unifiedItem{kind: unifiedSamples, block: b}
	}
}

// enqueue applies backpressure when the bounded queue is full. A healthy
// writer therefore slows producers instead of silently rejecting records.
// Records submitted after close or a permanent writer failure are counted as
// dropped and surfaced through Health/Close.
func (u *UnifiedRecorder) enqueue(it unifiedItem) {
	u.sendMu.Lock()
	defer u.sendMu.Unlock()
	u.mu.RLock()
	unavailable := u.closed || u.failed
	u.mu.RUnlock()
	if unavailable {
		u.Dropped.Add(1)
		return
	}
	u.ch <- it
}

func (u *UnifiedRecorder) enqueueWait(it unifiedItem) error {
	u.sendMu.Lock()
	u.mu.RLock()
	unavailable := u.closed || u.failed
	u.mu.RUnlock()
	if unavailable {
		u.sendMu.Unlock()
		return ErrClosed
	}
	u.ch <- it
	u.sendMu.Unlock()
	return nil
}

func (u *UnifiedRecorder) checkOpen() error {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.closed {
		return ErrClosed
	}
	if u.failed {
		if u.writeErr != nil {
			return u.writeErr
		}
		return errors.New("SQLite v1.6 writer is failed")
	}
	return nil
}

func (u *UnifiedRecorder) takeBlocks(all bool) []unifiedItem {
	u.sampleMu.Lock()
	defer u.sampleMu.Unlock()
	var out []unifiedItem
	for key, b := range u.blocks {
		if all || len(b.samples) > 0 && time.Since(b.samples[0].Time) >= blockAge {
			out = append(out, unifiedItem{kind: unifiedSamples, block: b})
			delete(u.blocks, key)
		}
	}
	return out
}

func (u *UnifiedRecorder) loop() {
	defer close(u.done)
	ticker := time.NewTicker(unifiedFlushInterval)
	defer ticker.Stop()
	batch := make([]unifiedItem, 0, unifiedBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		err := retryWrite(func() error { return u.writeBatch(batch) }, isBusy, time.Sleep)
		if err != nil {
			u.retainFailed(batch, err)
			u.checkpointFailedEvidence()
			for _, it := range batch {
				if it.ack != nil {
					it.ack <- err
				}
			}
		} else {
			for _, it := range batch {
				if it.ack != nil {
					it.ack <- nil
				}
				if it.kind == unifiedEndSession {
					u.mu.Lock()
					delete(u.running, it.session)
					meta := u.sessions[it.session]
					meta.endedAt = sql.NullInt64{Int64: it.endAt, Valid: true}
					u.sessions[it.session] = meta
					u.mu.Unlock()
				}
			}
		}
		clear(batch)
		batch = batch[:0]
	}
	retainAfterFailure := func(items []unifiedItem) {
		if len(items) == 0 {
			return
		}
		u.mu.RLock()
		cause := u.writeErr
		u.mu.RUnlock()
		u.retainFailed(items, nil)
		for _, it := range items {
			if it.ack != nil {
				if cause == nil {
					cause = errors.New("SQLite v1.6 writer is unavailable")
				}
				it.ack <- cause
			}
		}
	}
	for {
		select {
		case it, ok := <-u.ch:
			if !ok {
				blocks := u.takeBlocks(true)
				if u.isFailed() {
					retainAfterFailure(blocks)
				} else {
					batch = append(batch, blocks...)
					flush()
				}
				return
			}
			if u.isFailed() {
				retainAfterFailure([]unifiedItem{it})
				continue
			}
			batch = append(batch, it)
			if len(batch) >= unifiedBatchSize || it.ack != nil {
				flush()
			}
		case <-ticker.C:
			blocks := u.takeBlocks(false)
			if u.isFailed() {
				retainAfterFailure(blocks)
				u.checkpointFailedEvidence()
				continue
			}
			batch = append(batch, blocks...)
			flush()
		}
	}
}

func (u *UnifiedRecorder) isFailed() bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.failed
}

func (u *UnifiedRecorder) retainFailed(batch []unifiedItem, cause error) {
	u.mu.Lock()
	u.failed = true
	if u.writeErr == nil {
		u.writeErr = fmt.Errorf("SQLite v1.6 write failed: %w", cause)
	}
	unknown := errors.Is(cause, errCommitOutcomeUnknown)
	for _, it := range batch {
		it.outcomeUnknown = unknown
		u.failedBatch = append(u.failedBatch, it)
	}
	u.mu.Unlock()
	if errors.Is(cause, errCommitOutcomeUnknown) {
		u.OutcomeUnknown.Add(int64(len(batch)))
	} else {
		u.Uncommitted.Add(int64(len(batch)))
	}
}

func (u *UnifiedRecorder) Health() (int64, error) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.Dropped.Load(), errors.Join(u.writeErr, u.recoveryErr)
}

func (u *UnifiedRecorder) PendingStats() (int64, int64) {
	return u.Uncommitted.Load(), u.OutcomeUnknown.Load()
}

func (u *UnifiedRecorder) Close() error {
	u.once.Do(func() {
		u.sendMu.Lock()
		u.sampleMu.Lock()
		u.mu.Lock()
		u.closed = true
		close(u.ch)
		u.mu.Unlock()
		u.sampleMu.Unlock()
		u.sendMu.Unlock()

		<-u.done
		recoveryErr := u.flushFailedEvidence()
		u.writeMu.Lock()
		u.activeReadMu.Lock()
		readErr := u.activeRead.Close()
		u.activeRead = nil
		u.activeReadMu.Unlock()
		var archiveErr error
		if u.archiveCache != nil {
			archiveErr = u.archiveCache.Close()
		}
		dbErr := errors.Join(readErr, archiveErr, u.db.Close())
		if u.leaseRelease != nil {
			dbErr = errors.Join(dbErr, u.leaseRelease())
			u.leaseRelease = nil
		}
		u.writeMu.Unlock()

		u.mu.RLock()
		writeErr := errors.Join(u.writeErr, u.recoveryErr)
		u.mu.RUnlock()
		if writeErr != nil {
			writeErr = fmt.Errorf("%w (%d uncommitted, %d outcome unknown)", writeErr, u.Uncommitted.Load(), u.OutcomeUnknown.Load())
		}
		u.closeErr = errors.Join(writeErr, dbErr, recoveryErr)
	})
	return u.closeErr
}

func (u *UnifiedRecorder) writeBatch(batch []unifiedItem) error {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	if err := u.rotateIfNeededLocked(batch); err != nil {
		return err
	}
	err := u.writeBatchTx(batch)
	if isFull(err) {
		if rotateErr := u.rotateLocked(batch); rotateErr != nil {
			return errors.Join(err, rotateErr)
		}
		err = u.writeBatchTx(batch)
	}
	return err
}

func (u *UnifiedRecorder) writeBatchTx(batch []unifiedItem) error {
	tx, err := u.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A batch commonly contains thousands of events for one logical session.
	// Resolve its active-volume sessions.id once per transaction instead of
	// issuing the same SELECT for every event.
	localSessions := make(map[int64]int64, 4)
	for i := 0; i < len(batch); i++ {
		it := batch[i]
		localID, ok := localSessions[it.session]
		if !ok {
			localID, err = u.ensureSessionTx(tx, it.session)
			if err != nil {
				return err
			}
			localSessions[it.session] = localID
		}
		switch it.kind {
		case unifiedPacket:
			// Never move events across a log, sample or session boundary.
			end := i + 1
			rawSize := len(it.packet.Raw)
			for end < len(batch) && end-i < 80 && batch[end].kind == unifiedPacket &&
				batch[end].session == it.session && rawSize+len(batch[end].packet.Raw) <= 4<<20 {
				rawSize += len(batch[end].packet.Raw)
				end++
			}
			if err := insertUnifiedPackets(tx, batch[i:end], localID); err != nil {
				return err
			}
			i = end - 1
		case unifiedLine:
			if err := insertUnifiedSystemEvent(tx, localID, it.line.Time, "SUCCESS", it.line.Text, map[string]any{"sys_kind": "log"}); err != nil {
				return err
			}
		case unifiedConnection:
			status := "SUCCESS"
			summary := "连接成功"
			if !it.conn.OK {
				status, summary = "CONNECTION_ERROR", "连接失败"
			}
			meta := map[string]any{"sys_kind": "connection", "connection": it.conn}
			if err := insertUnifiedSystemEvent(tx, localID, it.conn.Time, status, summary, meta); err != nil {
				return err
			}
		case unifiedSamples:
			if err := insertUnifiedSamples(tx, it.block); err != nil {
				return err
			}
		case unifiedEndSession:
			if _, err := tx.Exec("UPDATE sessions SET ended_at = ? WHERE id = ?", it.endAt, localID); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %v", errCommitOutcomeUnknown, err)
	}
	return nil
}

// ensureSessionTx resolves the process-stable logical key to the active
// volume's local sessions.id. Rotation establishes this mapping before writes.
func (u *UnifiedRecorder) ensureSessionTx(tx *sql.Tx, logicalID int64) (int64, error) {
	u.mu.RLock()
	localID, ok := u.localSessions[logicalID]
	u.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("logical session %d has no mapping in the active SQLite v1.6 volume", logicalID)
	}
	var exists int
	if err := tx.QueryRow("SELECT 1 FROM sessions WHERE id = ?", localID).Scan(&exists); err != nil {
		return 0, fmt.Errorf("resolve local session %d for logical session %d: %w", localID, logicalID, err)
	}
	return localID, nil
}

// The active volume is single-writer. Read its high-water mark inside this
// transaction, after any rotation or intervening system events. Bind both
// tables to the same explicit IDs, even for repeated request IDs and empty
// payloads. Each statement has at most 800 parameters.
func insertUnifiedPackets(tx *sql.Tx, items []unifiedItem, session int64) error {
	var base int64
	if err := tx.QueryRow("SELECT COALESCE(MAX(id), 0) FROM events").Scan(&base); err != nil {
		return err
	}
	if base > math.MaxInt64-int64(len(items)) {
		return errors.New("SQLite event ID space exhausted")
	}
	events := make([]any, 0, len(items)*10)
	payloads := make([]any, 0, len(items)*2)
	for i := range items {
		p := &items[i].packet
		eventID := base + int64(i) + 1
		meta, err := json.Marshal(map[string]any{
			"family": p.Family, "connection_id": p.ConnectionID, "operation": p.Operation,
			"detail": p.Detail, "error": p.Error, "legacy": p.Legacy,
			"targets": p.Targets, "results": p.Results, "total": p.Total,
		})
		if err != nil {
			return err
		}
		status := string(p.Status)
		if p.Dir == device.DirTX && p.Status == device.StatusSent {
			status = "SUCCESS"
		}
		var rtt any
		if p.Dir == device.DirRX {
			rtt = p.RTT.Microseconds()
		}
		summary := p.Detail
		if summary == "" {
			summary = p.Operation
		}
		if summary == "" {
			summary = p.Error
		}
		events = append(events, eventID, session, strconv.FormatUint(p.RequestID, 10), string(p.Dir),
			status, p.Time.UTC().UnixMilli(), rtt, len(p.Raw), summary, string(meta))
		if len(p.Raw) > 0 {
			payloads = append(payloads, eventID, p.Raw)
		}
	}
	const row = "(?,?,?,?,?,?,?,?,?,?)"
	_, err := tx.Exec(`INSERT INTO events
		(id, session_id, request_id, direction, status, created_at, rtt_us, payload_len, summary, meta_json)
		VALUES `+row+strings.Repeat(","+row, len(items)-1), events...)
	if err != nil || len(payloads) == 0 {
		return err
	}
	_, err = tx.Exec("INSERT INTO event_payloads(event_id, raw_bytes) VALUES (?,?)"+
		strings.Repeat(",(?,?)", len(payloads)/2-1), payloads...)
	return err
}

func insertUnifiedSystemEvent(tx *sql.Tx, session int64, at time.Time, status, summary string, meta map[string]any) error {
	if at.IsZero() {
		at = time.Now()
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO events
		(session_id, request_id, direction, status, created_at, rtt_us, payload_len, summary, meta_json)
		VALUES (?, '', 'SYS', ?, ?, NULL, 0, ?, ?)`,
		session, status, at.UTC().UnixMilli(), summary, string(data))
	return err
}

func insertUnifiedSamples(tx *sql.Tx, b *block) error {
	if b == nil || len(b.samples) == 0 {
		return nil
	}
	var id int64
	if _, err := tx.Exec("INSERT OR IGNORE INTO series(target, node) VALUES (?, ?)", b.target, b.node); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT id FROM series WHERE target = ? AND node = ?", b.target, b.node).Scan(&id); err != nil {
		return err
	}
	samples := append([]Sample(nil), b.samples...)
	sortSamples(samples)
	data, codec, err := encodeData(encodeSamples(samples))
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO samples(series_id, start_ms, end_ms, count, codec, data)
		VALUES (?, ?, ?, ?, ?, ?)`,
		id, samples[0].Time.UTC().UnixMilli(), samples[len(samples)-1].Time.UTC().UnixMilli(), len(samples), codec, data)
	return err
}

func sortSamples(samples []Sample) {
	for i := 1; i < len(samples); i++ {
		for j := i; j > 0 && samples[j].Time.Before(samples[j-1].Time); j-- {
			samples[j], samples[j-1] = samples[j-1], samples[j]
		}
	}
}

func (u *UnifiedRecorder) rotateIfNeededLocked(batch []unifiedItem) error {
	helper := &Recorder{root: u.root, daily: true}
	if helper.fileDay(u.path) != today() {
		return u.rotateLocked(batch)
	}
	var pageSize, pageCount int64
	if err := u.db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		return err
	}
	if err := u.db.QueryRow("PRAGMA page_count").Scan(&pageCount); err != nil {
		return err
	}
	if pageSize > 0 && pageSize*pageCount >= MaxFileBytes {
		return u.rotateLocked(batch)
	}
	return nil
}

func (u *UnifiedRecorder) rotateLocked(batch []unifiedItem) error {
	helper := &Recorder{root: u.root, daily: true}
	path, nextRelease, err := helper.reserveFile()
	if err != nil {
		return fmt.Errorf("reserve next SQLite v1.6 volume: %w", err)
	}
	next, err := openUnifiedDatabase(path)
	if err != nil {
		return errors.Join(err, nextRelease())
	}
	nextRead, err := openUnifiedReadOnly(path, u.profile)
	if err != nil {
		return errors.Join(fmt.Errorf("open next SQLite v1.6 read pool: %w", err), next.Close(), nextRelease())
	}

	needed := map[int64]bool{unifiedSystemSession: true}
	u.mu.RLock()
	for id := range u.running {
		needed[id] = true
	}
	for id, meta := range u.sessions {
		if meta.endedAt.Valid {
			continue
		}
		if u.running[id] {
			needed[id] = true
		}
	}
	u.mu.RUnlock()
	for _, it := range batch {
		needed[it.session] = true
	}
	nextLocalSessions := make(map[int64]int64, len(needed))
	for id := range needed {
		u.mu.RLock()
		meta, ok := u.sessions[id]
		u.mu.RUnlock()
		if !ok && id == unifiedSystemSession {
			meta = unifiedSessionMeta{uid: unifiedSystemUID, protocol: "opcua", target: "local", configJSON: `{"system":true}`, startedAt: time.Now().UTC().UnixMilli()}
			ok = true
		}
		if !ok {
			return errors.Join(fmt.Errorf("session %d metadata missing during volume rotation", id), nextRead.Close(), next.Close(), nextRelease())
		}
		if id == unifiedSystemSession {
			if err := insertUnifiedSession(next, unifiedSystemSession, meta); err != nil {
				return errors.Join(fmt.Errorf("copy system session to next volume: %w", err), nextRead.Close(), next.Close(), nextRelease())
			}
			nextLocalSessions[id] = unifiedSystemSession
			continue
		}
		localID, err := insertUnifiedSessionAuto(next, meta)
		if err != nil {
			return errors.Join(fmt.Errorf("copy session %d to next volume: %w", id, err), nextRead.Close(), next.Close(), nextRelease())
		}
		nextLocalSessions[id] = localID
	}
	old, oldRelease := u.db, u.leaseRelease
	u.activeReadMu.Lock()
	oldRead := u.activeRead
	u.activeRead = nextRead
	u.db, u.path, u.leaseRelease = next, path, nextRelease
	u.mu.Lock()
	u.localSessions = nextLocalSessions
	u.mu.Unlock()
	readErr := oldRead.Close()
	u.activeReadMu.Unlock()
	closeErr := old.Close()
	var releaseErr error
	if oldRelease != nil {
		releaseErr = oldRelease()
	}
	if readErr != nil || closeErr != nil || releaseErr != nil {
		u.mu.Lock()
		u.writeErr = errors.Join(u.writeErr, fmt.Errorf("old SQLite volume close after rotation: %w", errors.Join(readErr, closeErr, releaseErr)))
		u.mu.Unlock()
	}
	return nil
}

func (u *UnifiedRecorder) readFiles() ([]string, error) {
	files, err := u.Files()
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	return files, nil
}

func (u *UnifiedRecorder) withReadOnlyFile(path string, visit func(*sql.DB) error) error {
	u.activeReadMu.RLock()
	if path == u.path && u.activeRead != nil && u.activeRead.db != nil {
		err := visit(u.activeRead.db)
		u.activeReadMu.RUnlock()
		return err
	}
	u.activeReadMu.RUnlock()

	return u.withIndependentReadOnlyFile(path, visit)
}

func (u *UnifiedRecorder) withIndependentReadOnlyFile(path string, visit func(*sql.DB) error) error {
	pool, err := openUnifiedReadOnly(path, u.profile)
	if err != nil {
		return err
	}
	err = visit(pool.db)
	return errors.Join(err, pool.Close())
}

func (u *UnifiedRecorder) allFiles(visit func(string, *sql.DB) error) error {
	return u.visitVolumeFiles(u.withReadOnlyFile, visit)
}

func (u *UnifiedRecorder) visitVolumeFiles(open func(string, func(*sql.DB) error) error, visit func(string, *sql.DB) error) error {
	files, err := u.readFiles()
	if err != nil {
		return err
	}
	for _, path := range files {
		err := open(path, func(db *sql.DB) error {
			return visit(path, db)
		})
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read SQLite v1.6 volume %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}

func (u *UnifiedRecorder) Lines(session int64, limit int) ([]Line, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []Line
	err := u.allFiles(func(_ string, db *sql.DB) error {
		query := `SELECT e.created_at,
			COALESCE(CAST(json_extract(s.config_json, '$.session_key') AS INTEGER), 0),
			e.summary
			FROM events e JOIN sessions s ON s.id = e.session_id
			WHERE e.direction = 'SYS'
			AND json_extract(e.meta_json, '$.sys_kind') = 'log'`
		args := []any{}
		if session != 0 {
			query += " AND COALESCE(CAST(json_extract(s.config_json, '$.session_key') AS INTEGER), 0) = ?"
			args = append(args, session)
		}
		query += " ORDER BY e.created_at DESC, e.id DESC LIMIT ?"
		args = append(args, limit)
		rows, err := db.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line Line
			var at int64
			if err := rows.Scan(&at, &line.Session, &line.Text); err != nil {
				return err
			}
			line.Time = time.UnixMilli(at)
			out = append(out, line)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	sortLinesNewest(out)
	if len(out) > limit {
		out = out[:limit]
	}
	reverseLines(out)
	return out, nil
}

func sortLinesNewest(lines []Line) {
	for i := 1; i < len(lines); i++ {
		for j := i; j > 0 && lines[j].Time.After(lines[j-1].Time); j-- {
			lines[j], lines[j-1] = lines[j-1], lines[j]
		}
	}
}

func reverseLines(lines []Line) {
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
}

func (u *UnifiedRecorder) Connections(limit int) ([]Connection, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []Connection
	err := u.allFiles(func(path string, db *sql.DB) error {
		rows, err := db.Query(`SELECT e.created_at, e.session_id, e.meta_json, s.ended_at
			FROM events e JOIN sessions s ON s.id = e.session_id
			WHERE e.direction = 'SYS' AND json_extract(e.meta_json, '$.sys_kind') = 'connection'
			ORDER BY e.created_at DESC, e.id DESC LIMIT ?`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Connection
			var at int64
			var meta string
			var ended sql.NullInt64
			if err := rows.Scan(&at, &c.Session, &meta, &ended); err != nil {
				return err
			}
			var envelope struct {
				Connection Connection `json:"connection"`
			}
			if err := json.Unmarshal([]byte(meta), &envelope); err != nil {
				return err
			}
			c = envelope.Connection
			c.Time = time.UnixMilli(at)
			c.File = path
			if ended.Valid {
				c.End = time.UnixMilli(ended.Int64)
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	sortConnectionsNewest(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func sortConnectionsNewest(connections []Connection) {
	for i := 1; i < len(connections); i++ {
		for j := i; j > 0 && connections[j].Time.After(connections[j-1].Time); j-- {
			connections[j], connections[j-1] = connections[j-1], connections[j]
		}
	}
}

func (u *UnifiedRecorder) SessionPackets(session int64, limit int) ([]device.Event, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []device.Event
	err := u.allFiles(func(_ string, db *sql.DB) error {
		rows, err := db.Query(`SELECT e.id, e.created_at, e.request_id, e.direction, e.status, e.rtt_us,
			e.payload_len, e.summary, e.meta_json, p.raw_bytes, s.protocol
			FROM events e JOIN sessions s ON s.id = e.session_id
			LEFT JOIN event_payloads p ON p.event_id = e.id
			WHERE CAST(json_extract(s.config_json, '$.session_key') AS INTEGER) = ?
			AND e.direction IN ('TX','RX')
			ORDER BY e.created_at DESC, e.id DESC LIMIT ?`, session, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var event device.Event
			var eventID, at int64
			var requestID, direction, status, summary, meta, protocol string
			var rtt sql.NullInt64
			var payload []byte
			var payloadLen int
			if err := rows.Scan(&eventID, &at, &requestID, &direction, &status, &rtt, &payloadLen, &summary, &meta, &payload, &protocol); err != nil {
				return err
			}
			if err := restoreUnifiedPacket(&event, at, requestID, direction, status, rtt, summary, meta, payload, protocol); err != nil {
				return err
			}
			_ = eventID
			_ = payloadLen
			out = append(out, event)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	sortPacketsNewest(out)
	if len(out) > limit {
		out = out[:limit]
	}
	reversePackets(out)
	return out, nil
}

func restoreUnifiedPacket(event *device.Event, at int64, requestID, direction, status string, rtt sql.NullInt64, summary, meta string, payload []byte, protocol string) error {
	id, err := strconv.ParseUint(requestID, 10, 64)
	if err != nil && requestID != "" {
		return fmt.Errorf("invalid request ID %q: %w", requestID, err)
	}
	event.Time = time.UnixMilli(at)
	event.RequestID = id
	event.Dir = device.Direction(direction)
	event.Status = device.Status(status)
	if event.Dir == device.DirTX && status == "SUCCESS" {
		event.Status = device.StatusSent
	}
	switch protocol {
	case "opcua":
		event.Protocol = device.ProtocolOPCUA
	case "modbus":
		event.Protocol = device.ProtocolModbusTCP
	default:
		event.Protocol = device.Protocol(protocol)
	}
	if rtt.Valid {
		event.RTT = time.Duration(rtt.Int64) * time.Microsecond
	}
	event.Raw = append([]byte(nil), payload...)
	var details struct {
		Family       string               `json:"family"`
		ConnectionID string               `json:"connection_id"`
		Operation    string               `json:"operation"`
		Detail       string               `json:"detail"`
		Error        string               `json:"error"`
		Legacy       *device.LegacyFields `json:"legacy"`
		Targets      []device.Address     `json:"targets"`
		Results      []device.EventResult `json:"results"`
		Total        int                  `json:"total"`
	}
	if meta != "" {
		if err := json.Unmarshal([]byte(meta), &details); err != nil {
			return fmt.Errorf("decode event metadata: %w", err)
		}
	}
	event.Family, event.ConnectionID, event.Operation = details.Family, details.ConnectionID, details.Operation
	event.Detail, event.Error, event.Legacy = details.Detail, details.Error, details.Legacy
	event.Targets, event.Results, event.Total = details.Targets, details.Results, details.Total
	if event.Detail == "" {
		event.Detail = summary
	}
	return nil
}

func sortPacketsNewest(packets []device.Event) {
	for i := 1; i < len(packets); i++ {
		for j := i; j > 0 && packets[j].Time.After(packets[j-1].Time); j-- {
			packets[j], packets[j-1] = packets[j-1], packets[j]
		}
	}
}

func reversePackets(packets []device.Event) {
	for i, j := 0, len(packets)-1; i < j; i, j = i+1, j-1 {
		packets[i], packets[j] = packets[j], packets[i]
	}
}

func (u *UnifiedRecorder) History(target string, nodes []string, since time.Time) (map[string][]Sample, error) {
	out := map[string][]Sample{}
	if len(nodes) == 0 {
		return out, nil
	}
	err := u.allFiles(func(_ string, db *sql.DB) error {
		for start := 0; start < len(nodes); start += 500 {
			end := min(start+500, len(nodes))
			chunk := nodes[start:end]
			args := []any{target, since.UTC().UnixMilli()}
			for _, node := range chunk {
				args = append(args, node)
			}
			query := `SELECT s.node, x.start_ms, x.count, x.codec, x.data
				FROM samples x JOIN series s ON s.id = x.series_id
				WHERE s.target = ? AND x.end_ms >= ? AND s.node IN (` + strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + ")"
			rows, err := db.Query(query, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var node string
				var startMS int64
				var count, codec int
				var data []byte
				if err := rows.Scan(&node, &startMS, &count, &codec, &data); err != nil {
					rows.Close()
					return err
				}
				data, err = decodeData(data, codec)
				if err != nil {
					rows.Close()
					return err
				}
				samples, err := decodeSamples(data, startMS, count)
				if err != nil {
					rows.Close()
					return err
				}
				out[node] = append(out[node], samples...)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		want[node] = true
	}
	u.sampleMu.Lock()
	for key, b := range u.blocks {
		if key[0] == target && want[key[1]] {
			out[key[1]] = append(out[key[1]], b.samples...)
		}
	}
	u.sampleMu.Unlock()
	for node, samples := range out {
		sortSamples(samples)
		out[node] = samples[:0]
		for _, sample := range samples {
			if !sample.Time.Before(since) {
				out[node] = append(out[node], sample)
			}
		}
	}
	return out, nil
}
