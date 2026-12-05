// Package recorder 是 Packet Recorder 的 SQLite 一侧：把每次连接（会话）和全部收发记录存进本机数据库，
// 供事后查看（设计文档 14.3）。表里的 status、protocol 取值与 device.Status、device.Protocol 一致。
package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"opcua-ai-studio/internal/device"
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id         INTEGER PRIMARY KEY,
	started_at INTEGER NOT NULL, -- Unix 毫秒
	ended_at   INTEGER,          -- 断开时间；NULL 表示没有正常断开
	protocol   TEXT    NOT NULL, -- MODBUS_TCP、RTU_OVER_TCP、ASCII_OVER_TCP、MODBUS_RTU、MODBUS_ASCII
	target     TEXT    NOT NULL, -- IP:端口，或串口和参数
	window     INTEGER NOT NULL  -- 主窗口编号
);
CREATE TABLE IF NOT EXISTS packets (
	id         INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	time       INTEGER NOT NULL, -- Unix 微秒
	request_id INTEGER NOT NULL, -- 同一请求的 TX 行和结果行相同
	direction  TEXT    NOT NULL, -- TX / RX
	protocol   TEXT    NOT NULL,
	slave      INTEGER NOT NULL,
	tx_id      INTEGER NOT NULL, -- 仅 Modbus TCP
	function   INTEGER NOT NULL,
	address    INTEGER NOT NULL,
	count      INTEGER NOT NULL,
	raw        BLOB,             -- 超时等没有收到字节的结果行为空
	raw_codec  INTEGER NOT NULL DEFAULT 0,
	status     TEXT    NOT NULL, -- SENT、SUCCESS、TIMEOUT、EXCEPTION、CRC_ERROR、LATE_RESPONSE ……
	rtt_us     INTEGER NOT NULL, -- 仅结果行
	connection_id TEXT NOT NULL DEFAULT '',
	operation TEXT NOT NULL DEFAULT '',
	metadata TEXT NOT NULL DEFAULT '',
	error      TEXT
);
CREATE TABLE IF NOT EXISTS events (
	id         INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	time       INTEGER NOT NULL, -- Unix 毫秒
	kind       TEXT    NOT NULL, -- CONNECT_FAIL、READ_FAIL、READ_OK、DISCONNECT、RECONNECT
	detail     TEXT    NOT NULL, -- 一行结论
	window     INTEGER NOT NULL DEFAULT 0,  -- 读取窗口编号，与连接有关的为 0
	analysis   TEXT    NOT NULL DEFAULT '', -- 原因分析和原始报文的逐字段解析
	tx         BLOB,                        -- 出错请求的原始报文
	data_codec INTEGER NOT NULL DEFAULT 0,
	rx         BLOB                         -- 收到的原始响应，超时为空
);
CREATE INDEX IF NOT EXISTS sessions_recent ON sessions(started_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS packets_session ON packets(session_id, id);
CREATE INDEX IF NOT EXISTS packets_time ON packets(time);
CREATE INDEX IF NOT EXISTS events_session ON events(session_id, id);
CREATE TABLE IF NOT EXISTS logs (
	id         INTEGER PRIMARY KEY,
	time       INTEGER NOT NULL,           -- Unix 毫秒
	session_id INTEGER NOT NULL DEFAULT 0, -- 0 表示当时没有连接
	text       TEXT    NOT NULL            -- 运行日志的一行
);
CREATE INDEX IF NOT EXISTS logs_session ON logs(session_id, id);
CREATE TABLE IF NOT EXISTS connections (
	id         INTEGER PRIMARY KEY,
	time       INTEGER NOT NULL,           -- 开始连接，Unix 毫秒
	session_id INTEGER NOT NULL DEFAULT 0,
	target     TEXT    NOT NULL,
	info       BLOB    NOT NULL,           -- JSON：安全、账号、结果、服务器信息
	info_codec INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS connections_time ON connections(time);
CREATE TABLE IF NOT EXISTS series (
	id     INTEGER PRIMARY KEY,
	target TEXT NOT NULL,
	node   TEXT NOT NULL,
	UNIQUE (target, node)
);
CREATE TABLE IF NOT EXISTS samples (
	series_id INTEGER NOT NULL REFERENCES series(id),
	start_ms  INTEGER NOT NULL,           -- 第一个样本，Unix 毫秒
	end_ms    INTEGER NOT NULL,           -- 最后一个样本
	count     INTEGER NOT NULL,
	codec     INTEGER NOT NULL DEFAULT 0,
	data      BLOB    NOT NULL            -- 时间间隔与数值，压缩，见 history.go
);
CREATE INDEX IF NOT EXISTS samples_series ON samples(series_id, end_ms);
`

// item is one queued write: a packet, or else a log line, a connection or
// a block of samples.
type item struct {
	session int64
	p       device.Event
	line    *Line
	conn    *Connection
	block   *block
}

func (it item) packet() bool { return it.line == nil && it.conn == nil && it.block == nil }

// ErrClosed indicates a synchronous write attempted after recording stopped.
var ErrClosed = errors.New("报文记录已关闭")

// Recorder 写入是异步的：Record 只把记录放进缓冲，后台每 200 ms 或满 500 条批量写一次事务，
// 磁盘再慢也不拖慢通信。缓冲满时丢弃并计数（Dropped）。
type Recorder struct {
	db        *sql.DB
	dbMu      sync.RWMutex // protects database rotation and synchronous queries/writes
	root      string
	path      string
	daily     bool                    // 按天分文件，见 OpenDaily
	leaseRelease func() error         // shared cross-process lease for the active SQLite volume
	sessions  map[int64]sessionRecord // metadata for queued packets across file boundaries
	mu        sync.RWMutex            // 保护 closed，Close 之后的 Record 直接丢弃
	closed    bool
	ch        chan item
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	writeErr       error        // protected by mu; asynchronous writer failure
	failed         bool         // once set, new records are rejected and accepted records are retained
	failedBatch    []item       // accepted but not confirmed committed; protected by mu
	Uncommitted    atomic.Int64 // known rolled-back records retained in memory
	OutcomeUnknown atomic.Int64 // records whose COMMIT result could not be confirmed
	Dropped        atomic.Int64 // queue-full or post-failure rejected records
	running   sync.Map     // 本进程里开始了、还没结束的会话 ID
	sampleMu  sync.Mutex
	blocks    map[[2]string]*block // trend samples per target and node, not yet written
}

// DefaultPath 返回本机数据库位置：macOS 为 ~/Library/Application Support/OPCUAAIStudio/packets.db，
// Windows 为 %AppData%\OPCUAAIStudio\packets.db。写满后使用同目录下的编号文件。
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "OPCUAAIStudio")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, "packets.db"), nil
}

// Open 打开（不存在时创建）数据库。WAL 模式，多个进程可以同时写。
func Open(path string) (*Recorder, error) { return open(path, false, 10000) }

// OpenDaily 在 dir 下按天记录：packets-YYYYMMDD-001.sqlite3，单个文件写满 50 MB 换下一个编号，
// 过了零点换新日期的文件。表结构与 Open 相同，桌面版历史报文用“打开文件…”按路径只读查看这些文件。
func OpenDaily(dir string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return open(filepath.Join(dir, "packets.sqlite3"), true, 10000)
}

func open(path string, daily bool, buffer int) (*Recorder, error) {
	r := &Recorder{root: path, path: path, daily: daily, sessions: make(map[int64]sessionRecord), ch: make(chan item, buffer), done: make(chan struct{})}
	for attempt := 0; attempt < 3; attempt++ {
		files, err := r.Files()
		if err != nil { return nil, err }
		exists := len(files) > 0
		r.path = r.root
		if exists { r.path = files[len(files)-1] }
		var release func() error
		if daily && (!exists || r.fileDay(r.path) != today()) {
			r.path, release, err = r.reserveFile()
			if err != nil { return nil, fmt.Errorf("创建报文数据库失败：%w", err) }
			exists = true
		} else {
			release, err = acquireSharedArchiveLease(r.path)
			if err != nil { return nil, fmt.Errorf("锁定报文数据库 %s 失败：%w", r.path, err) }
		}
		if exists {
			if _, err := os.Stat(r.path); err != nil {
				_ = release()
				if errors.Is(err, os.ErrNotExist) { continue }
				return nil, fmt.Errorf("检查报文数据库 %s 失败：%w", r.path, err)
			}
		}
		r.db, err = openDatabase(r.path)
		if errors.Is(err, errSizeLimit) || isFull(err) {
			if releaseErr := release(); releaseErr != nil {
				return nil, fmt.Errorf("释放超限报文数据库租约失败：%w", releaseErr)
			}
			release = nil
			r.path, release, err = r.reserveFile()
			if err == nil {
				r.db, err = openDatabase(r.path)
			}
		}
		if err != nil {
			if r.db != nil {
				err = errors.Join(err, r.db.Close())
			}
			if release != nil {
				err = errors.Join(err, release())
			}
			return nil, fmt.Errorf("打开报文数据库 %s 失败：%w", r.path, err)
		}
		r.leaseRelease = release
		go r.loop()
		return r, nil
	}
	return nil, fmt.Errorf("报文数据库在并发归档期间持续变化，无法安全打开：%s", path)
}

var errSizeLimit = errors.New("报文数据库超过 50 MB 页数上限")

func openDatabase(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, err
	}
	// max_page_count is connection-local; keep the configured connection alive.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// The main .lease is shared for the lifetime of each recorder. A separate
	// exclusive init lease serializes WAL/schema initialization only, so other
	// windows can still write concurrently once the database is ready.
	releaseInit, err := acquireDatabaseInitLease(path)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	released := false
	release := func() error {
		if released {
			return nil
		}
		released = true
		return releaseInit()
	}
	fail := func(cause error) (*sql.DB, error) {
		return nil, errors.Join(
			fmt.Errorf("打开报文数据库 %s 失败：%w", path, cause),
			db.Close(),
			release(),
		)
	}

	// WAL mode persists in the database. Read it first and only change it
	// when necessary; putting journal_mode=WAL in every connection DSN makes
	// simultaneous first opens contend for SQLite's schema lock.
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return fail(err)
	}
	if !strings.EqualFold(mode, "wal") {
		if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
			return fail(err)
		}
		if !strings.EqualFold(mode, "wal") {
			return fail(fmt.Errorf("SQLite WAL 模式未启用，当前模式 %q", mode))
		}
	}

	var size, pages, allowed, actual int64
	err = db.QueryRow("PRAGMA page_size").Scan(&size)
	if err == nil && size <= 0 {
		err = fmt.Errorf("SQLite page_size 无效：%d", size)
	}
	if err == nil {
		err = db.QueryRow("PRAGMA page_count").Scan(&pages)
	}
	if err == nil {
		allowed = MaxFileBytes / size
		if pages > allowed {
			err = errSizeLimit
		} else {
			// Set the cap before CREATE INDEX or migrations can grow an old file.
			err = db.QueryRow(fmt.Sprintf("PRAGMA max_page_count = %d", allowed)).Scan(&actual)
			if err == nil && actual > allowed {
				err = errSizeLimit
			}
		}
	}
	if err == nil {
		var ready bool
		ready, err = schemaReady(db)
		if err == nil && !ready {
			_, err = db.Exec(schema)
		}
	}
	if err == nil {
		err = migrate(db)
	}
	if err == nil {
		_, err = db.Exec("PRAGMA journal_size_limit = 0")
	}
	if err != nil {
		return fail(err)
	}
	if err := release(); err != nil {
		return nil, errors.Join(fmt.Errorf("释放报文数据库初始化租约失败：%w", err), db.Close())
	}
	return db, nil
}

var requiredSchemaObjects = []struct{ kind, name string }{
	{"table", "sessions"},
	{"table", "packets"},
	{"table", "events"},
	{"table", "logs"},
	{"table", "connections"},
	{"table", "series"},
	{"table", "samples"},
	{"index", "sessions_recent"},
	{"index", "packets_session"},
	{"index", "packets_time"},
	{"index", "events_session"},
	{"index", "logs_session"},
	{"index", "connections_time"},
	{"index", "samples_series"},
}

// schemaReady avoids issuing CREATE TABLE/INDEX on every process open. It
// also repairs a database left partially initialized by an interrupted first
// launch.
func schemaReady(db *sql.DB) (bool, error) {
	rows, err := db.Query("SELECT type, name FROM sqlite_master WHERE type IN ('table', 'index')")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := make(map[string]bool, len(requiredSchemaObjects))
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			return false, err
		}
		found[kind+":"+name] = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, object := range requiredSchemaObjects {
		if !found[object.kind+":"+object.name] {
			return false, nil
		}
	}
	return true, nil
}

// migrate 串行升级旧库的日志、连接标识和压缩标记列，失败时整次回滚。
var migrationColumns = []struct{ table, name, def string }{
	{"events", "window", "INTEGER NOT NULL DEFAULT 0"},
	{"events", "analysis", "TEXT NOT NULL DEFAULT ''"},
	{"events", "tx", "BLOB"},
	{"events", "rx", "BLOB"},
	{"events", "data_codec", "INTEGER NOT NULL DEFAULT 0"},
	{"packets", "connection_id", "TEXT NOT NULL DEFAULT ''"},
	{"packets", "raw_codec", "INTEGER NOT NULL DEFAULT 0"},
	{"packets", "operation", "TEXT NOT NULL DEFAULT ''"},
	{"packets", "metadata", "TEXT NOT NULL DEFAULT ''"},
	{"packets", "metadata_codec", "INTEGER NOT NULL DEFAULT 0"},
}

func migrationNeeded(query func(string, ...any) (*sql.Rows, error)) (bool, error) {
	have := make(map[string]map[string]bool)
	for _, column := range migrationColumns {
		if have[column.table] == nil {
			columns, err := queryColumns(query, column.table)
			if err != nil {
				return false, err
			}
			have[column.table] = columns
		}
		if !have[column.table][column.name] {
			return true, nil
		}
	}
	return false, nil
}

func migrate(db *sql.DB) error {
	// Most launches already have the current schema. Avoid BEGIN IMMEDIATE
	// unless a column is actually missing; otherwise every second window would
	// briefly request a write lock while the first window is recording.
	needed, err := migrationNeeded(db.Query)
	if err != nil || !needed {
		return err
	}
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
		}
	}()
	query := func(statement string, args ...any) (*sql.Rows, error) {
		return conn.QueryContext(ctx, statement, args...)
	}
	// Re-check after acquiring the write lock: another process may have
	// completed the migration while this process was waiting.
	needed, err = migrationNeeded(query)
	if err != nil {
		return err
	}
	if needed {
		have := make(map[string]map[string]bool)
		for _, column := range migrationColumns {
			if have[column.table] == nil {
				columns, err := queryColumns(query, column.table)
				if err != nil {
					return err
				}
				have[column.table] = columns
			}
			if !have[column.table][column.name] {
				if _, err := conn.ExecContext(ctx, "ALTER TABLE "+column.table+" ADD COLUMN "+column.name+" "+column.def); err != nil {
					return err
				}
				have[column.table][column.name] = true
			}
		}
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	if err == nil {
		committed = true
	}
	return err
}

func databaseColumns(db *sql.DB, table string) (map[string]bool, error) {
	return queryColumns(db.Query, table)
}

func queryColumns(query func(string, ...any) (*sql.Rows, error), table string) (map[string]bool, error) {
	rows, err := query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		have[name] = true
	}
	return have, rows.Err()
}

// A bulk request keeps every target and result, unless more than queuedBusy
// writes wait: then its first keptPoints, so a slow disk bounds the memory held.
const (
	queuedBusy = 50
	keptPoints = 100
)

// Record 记录一条收发。不阻塞，可以在收发回调里直接调用。
func (r *Recorder) Record(session int64, p device.Event) {
	if len(r.ch) > queuedBusy && max(len(p.Targets), len(p.Results)) > keptPoints {
		p.Total = max(p.Total, len(p.Targets))
		p.Targets = p.Targets[:min(len(p.Targets), keptPoints)]
		p.Results = p.Results[:min(len(p.Results), keptPoints)]
	}
	r.enqueue(item{session: session, p: p.Clone()}) // the caller may reuse buffers and nested results
}

func (r *Recorder) loop() {
	defer close(r.done)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	var batch []item
	flush := func() {
		if len(batch) == 0 {
			return
		}
		committed := 0
		err := retryWrite(func() error {
			committed = 0
			var writeErr error
			committed, writeErr = r.insert(batch)
			return writeErr
		}, func(err error) bool {
			// A recursively split batch may have committed its prefix. Never
			// replay the original batch in that case, even for SQLITE_BUSY.
			return committed == 0 && isBusy(err)
		}, time.Sleep)
		if err != nil {
			committed = min(committed, len(batch))
			r.retainPending(batch[committed:], err)
			clear(batch)
			batch = batch[:0]
			return
		}
		clear(batch)
		batch = batch[:0]
	}

	for {
		select {
		case it, ok := <-r.ch:
			if !ok {
				blocks := r.takeBlocks(true)
				if r.isFailed() {
					r.retainPending(blocks, nil)
				} else {
					batch = append(batch, blocks...)
					flush()
				}
				return
			}
			if r.isFailed() {
				r.retainPending([]item{it}, nil)
				continue
			}
			batch = append(batch, it)
			if len(batch) >= 500 {
				flush()
			}
		case <-tick.C:
			blocks := r.takeBlocks(false)
			if r.isFailed() {
				r.retainPending(blocks, nil)
				continue
			}
			batch = append(batch, blocks...)
			flush()
		}
	}
}

// retainPending preserves accepted records after a permanent write failure.
// Only the first failing batch carries the error; later drained records are
// known not to have been submitted to SQLite.
func (r *Recorder) retainPending(items []item, cause error) {
	if len(items) == 0 {
		return
	}
	r.mu.Lock()
	if cause != nil {
		r.failed = true
		if r.writeErr == nil {
			r.writeErr = fmt.Errorf("报文写入失败：%w", cause)
		}
	}
	r.failedBatch = append(r.failedBatch, items...)
	r.mu.Unlock()
	if errors.Is(cause, errCommitOutcomeUnknown) {
		r.OutcomeUnknown.Add(int64(len(items)))
	} else {
		r.Uncommitted.Add(int64(len(items)))
	}
}

func (r *Recorder) isFailed() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.failed
}

func (r *Recorder) insert(batch []item) (int, error) {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	return r.insertLocked(batch)
}

func (r *Recorder) insertLocked(batch []item) (int, error) {
	err := r.writeLocked(func() error {
		// Rebuild on every retry: rotation requires each session in the new file.
		seen := make(map[int64]struct{})
		for _, it := range batch {
			if _, ok := seen[it.session]; ok || !it.packet() {
				continue
			}
			if err := r.ensureSessionLocked(it.session); err != nil {
				return err
			}
			seen[it.session] = struct{}{}
		}
		return r.insertBatch(batch)
	})
	// Split oversized transactions only when SQLite reports the size limit.
	// Return the committed prefix so a later failure never marks it uncommitted
	// or causes it to be replayed.
	if !errors.Is(err, errCommitOutcomeUnknown) && isFull(err) && len(batch) > 1 {
		middle := len(batch) / 2
		left, leftErr := r.insertLocked(batch[:middle])
		if leftErr != nil {
			return left, leftErr
		}
		right, rightErr := r.insertLocked(batch[middle:])
		return left + right, rightErr
	}
	if err != nil {
		return 0, err
	}
	return len(batch), nil
}

func (r *Recorder) insertBatch(batch []item) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT INTO packets (session_id, time, request_id, direction, protocol, slave, tx_id, function,
		address, count, raw, status, rtt_us, error, connection_id, raw_codec, operation, metadata, metadata_codec) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	series := map[[2]string]int64{}
	for _, it := range batch {
		if !it.packet() {
			if err := insertExtra(tx, it, series); err != nil {
				return err
			}
			continue
		}
		p := it.p
		raw, codec, err := encodeData(p.Raw)
		if err != nil {
			return err
		}
		meta, err := storePacketMetadata(p)
		if err != nil {
			return err
		}
		// A bulk request's targets and results are kept in full, compressed.
		packed, metaCodec, err := encodeData([]byte(meta))
		if err != nil {
			return err
		}
		var metaValue any = meta
		if metaCodec != codecPlain {
			metaValue = packed
		}
		legacy := device.LegacyFields{}
		if p.Legacy != nil {
			legacy = *p.Legacy
		}
		if _, err := st.Exec(it.session, p.Time.UnixMicro(), p.RequestID, string(p.Dir), string(p.Protocol), legacy.Slave, legacy.TxID,
			legacy.Function, legacy.Address, legacy.Count, raw, string(p.Status), p.RTT.Microseconds(), p.Error, p.ConnectionID, codec, p.Operation, metaValue, metaCodec); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %v", errCommitOutcomeUnknown, err)
	}
	return nil
}

// Close 写完缓冲里剩下的记录后关闭数据库。
// Health exposes asynchronous saving failures without blocking communication.
func (r *Recorder) Health() (int64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.Dropped.Load(), r.writeErr
}

// PendingStats reports accepted records that were not confirmed committed.
// The first value is known uncommitted; the second has an uncertain COMMIT result.
func (r *Recorder) PendingStats() (uncommitted, outcomeUnknown int64) {
	return r.Uncommitted.Load(), r.OutcomeUnknown.Load()
}

func (r *Recorder) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		close(r.ch)
		r.mu.Unlock()
		<-r.done
		r.dbMu.Lock()
		defer r.dbMu.Unlock()
		dbErr := r.db.Close()
		if r.leaseRelease != nil {
			dbErr = errors.Join(dbErr, r.leaseRelease())
			r.leaseRelease = nil
		}
		if r.writeErr != nil {
			failure := fmt.Errorf("%w（%d 条未提交，%d 条提交结果待核对）", r.writeErr, r.Uncommitted.Load(), r.OutcomeUnknown.Load())
			r.closeErr = errors.Join(failure, dbErr)
		} else { r.closeErr = dbErr }
	})
	return r.closeErr
}

// Check synchronous writes after taking dbMu. Queued packets deliberately do
// not use this guard: Close must flush them after marking the recorder closed.
func (r *Recorder) checkOpen() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return ErrClosed
	}
	return nil
}

// StartSession 在连接建立时调用，返回会话 ID。
func (r *Recorder) StartSession(mode device.Protocol, target string, window int) (int64, error) {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return 0, err
	}
	id, err := nextSessionID()
	if err != nil {
		return 0, err
	}
	s := sessionRecord{start: time.Now().UnixMilli(), protocol: string(mode), target: target, window: window}
	err = r.writeLocked(func() error { return s.insert(r.db, id) })
	if err != nil {
		return 0, err
	}
	if err == nil {
		r.sessions[id] = s
		r.running.Store(id, true)
	}
	return id, err
}

// EndSession 在断开时调用。
func (r *Recorder) EndSession(id int64) error {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	r.running.Delete(id)
	end := time.Now().UnixMilli()
	err := r.writeLocked(func() error {
		if err := r.ensureSessionLocked(id); err != nil {
			return err
		}
		_, err := r.db.Exec(`UPDATE sessions SET ended_at = ? WHERE id = ?`, end, id)
		return err
	})
	if err == nil {
		s := r.sessions[id]
		s.end = sql.NullInt64{Int64: end, Valid: true}
		r.sessions[id] = s
	}
	return err
}

// Running 表示会话是本进程里正在进行的连接。没有结束时间、又不在进行中的会话，是程序异常退出留下的。
func (r *Recorder) Running(id int64) bool {
	_, ok := r.running.Load(id)
	return ok
}

// 日志的种类。
const (
	EventConnectFail = "CONNECT_FAIL" // 连接或重连失败
	EventReadFail    = "READ_FAIL"    // 读取窗口开始出错（同一种错误连续出现只记第一次）
	EventReadOK      = "READ_OK"      // 读取窗口恢复正常
	EventDisconnect  = "DISCONNECT"   // 连接中途断开
	EventReconnect   = "RECONNECT"    // 重连成功
	EventConnect     = "CONNECT"      // 连接建立，TCP 记两端地址
)

// Event 是一条日志：连接失败、读取失败与恢复、断开、重连，带原因分析和出错时抓到的原始报文。
type Event struct {
	Time     time.Time
	Kind     string
	Window   int    // 读取窗口编号，与连接有关的为 0
	Detail   string // 一行结论
	Analysis string // 原因分析和原始报文的逐字段解析
	TX, RX   []byte // 出错请求和收到的响应，没有时为空
}

// Log 写一条日志。写得很少（同一种错误连续出现只记一次），直接同步写入。Time 为零值时取当前时间。
func (r *Recorder) Log(session int64, e Event) error {
	stored, err := storeEvent(e)
	if err != nil {
		return err
	}
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	return r.writeLocked(func() error {
		if err := r.ensureSessionLocked(session); err != nil {
			return err
		}
		_, err := r.db.Exec(`INSERT INTO events (session_id, time, kind, detail, window, analysis, tx, rx, data_codec) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			session, e.Time.UnixMilli(), e.Kind, stored.text(stored.detail, eventDetail), e.Window, stored.text(stored.analysis, eventAnalysis), stored.tx, stored.rx, stored.codec)
		return err
	})
}

// Events 按时间正序返回会话的日志。
func (r *Recorder) Events(session int64) ([]Event, error) {
	r.dbMu.RLock()
	defer r.dbMu.RUnlock()
	columns, err := databaseColumns(r.db, "events")
	if err != nil {
		return nil, err
	}
	codecColumn := "0"
	if columns["data_codec"] {
		codecColumn = "data_codec"
	}
	optional := func(name, fallback string) string {
		if columns[name] {
			return name
		}
		return fallback
	}
	rows, err := r.db.Query(`SELECT time, kind, detail, `+optional("window", "0")+`, `+optional("analysis", "''")+`, `+optional("tx", "NULL")+`, `+optional("rx", "NULL")+`, `+codecColumn+` FROM events WHERE session_id = ? ORDER BY id`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var t int64
		var stored storedEvent
		var detail, analysis []byte
		if err := rows.Scan(&t, &e.Kind, &detail, &e.Window, &analysis, &stored.tx, &stored.rx, &stored.codec); err != nil {
			return nil, err
		}
		stored.detail, stored.analysis = detail, analysis
		if err := restoreEvent(&e, stored); err != nil {
			return nil, fmt.Errorf("读取会话 %d 的日志：%w", session, err)
		}
		e.Time = time.UnixMilli(t)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Session 是一次连接的概况。
type Session struct {
	ID          int64
	Start, End  time.Time // End 为零值表示进行中或没有正常断开
	Protocol    device.Protocol
	Target      string
	Window      int
	Packets     int
	Errors      int // 状态不是 SENT / SUCCESS 的记录数
	Disconnects int // 连接中途断开的次数
	Faults      int // 连接失败、读取出错的次数（同一种错误连续出现算一次）
}

// Sessions 按时间倒序返回最近的会话。
func (r *Recorder) Sessions(limit int) ([]Session, error) {
	r.dbMu.RLock()
	defer r.dbMu.RUnlock()
	// LIMIT first keeps summary work proportional to the selected sessions,
	// instead of scanning every archived packet before selecting recent ones.
	rows, err := r.db.Query(`WITH recent AS (
		SELECT id, started_at, ended_at, protocol, target, window FROM sessions
		ORDER BY started_at DESC, id DESC LIMIT ?
	)
		SELECT s.id, s.started_at, s.ended_at, s.protocol, s.target, s.window,
		(SELECT COUNT(*) FROM packets p WHERE p.session_id = s.id),
		(SELECT COUNT(*) FROM packets p WHERE p.session_id = s.id AND p.status NOT IN ('SENT', 'SUCCESS')),
		(SELECT COUNT(*) FROM events e WHERE e.session_id = s.id AND e.kind = 'DISCONNECT'),
		(SELECT COUNT(*) FROM events e WHERE e.session_id = s.id AND e.kind IN ('CONNECT_FAIL', 'READ_FAIL'))
		FROM recent s ORDER BY s.started_at DESC, s.id DESC`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		var start int64
		var end sql.NullInt64
		if err := rows.Scan(&s.ID, &start, &end, &s.Protocol, &s.Target, &s.Window, &s.Packets, &s.Errors, &s.Disconnects, &s.Faults); err != nil {
			return nil, err
		}
		s.Start = time.UnixMilli(start)
		if end.Valid {
			s.End = time.UnixMilli(end.Int64)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Packets 返回会话最后 limit 条收发记录，按时间正序。
func (r *Recorder) Packets(session int64, limit int) ([]device.Event, error) {
	r.dbMu.RLock()
	defer r.dbMu.RUnlock()
	columns, err := databaseColumns(r.db, "packets")
	if err != nil {
		return nil, err
	}
	connectionColumn := "''"
	if columns["connection_id"] {
		connectionColumn = "connection_id"
	}
	codecColumn := "0"
	if columns["raw_codec"] {
		codecColumn = "raw_codec"
	}
	operationColumn, metadataColumn, metadataCodecColumn := "''", "''", "0"
	if columns["operation"] {
		operationColumn = "operation"
	}
	if columns["metadata"] {
		metadataColumn = "metadata"
	}
	if columns["metadata_codec"] {
		metadataCodecColumn = "metadata_codec"
	}
	rows, err := r.db.Query(`SELECT time, request_id, direction, protocol, slave, tx_id, function, address, count, raw,
		status, rtt_us, error, `+connectionColumn+`, `+codecColumn+`, `+operationColumn+`, `+metadataColumn+`, `+metadataCodecColumn+` FROM packets WHERE session_id = ? ORDER BY id DESC LIMIT ?`, session, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []device.Event
	for rows.Next() {
		var p device.Event
		var t, rtt int64
		var legacy device.LegacyFields
		var codec, metadataCodec int
		var metadata []byte
		var e sql.NullString
		if err := rows.Scan(&t, &p.RequestID, &p.Dir, &p.Protocol, &legacy.Slave, &legacy.TxID, &legacy.Function, &legacy.Address, &legacy.Count, &p.Raw,
			&p.Status, &rtt, &e, &p.ConnectionID, &codec, &p.Operation, &metadata, &metadataCodec); err != nil {
			return nil, err
		}
		if p.Raw, err = decodeData(p.Raw, codec); err != nil {
			return nil, fmt.Errorf("读取会话 %d 的报文：%w", session, err)
		}
		if metadata, err = decodeData(metadata, metadataCodec); err != nil {
			return nil, fmt.Errorf("读取会话 %d 的报文：%w", session, err)
		}
		p.Time, p.RTT = time.UnixMicro(t), time.Duration(rtt)*time.Microsecond
		if e.Valid {
			p.Error = e.String
		}
		if err := restorePacketMetadata(&p, string(metadata), legacy); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// Prune 删除 before 之前的收发记录，以及已经没有记录、也早于 before 的会话。
func (r *Recorder) Prune(before time.Time) error {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if _, err := r.db.Exec(`DELETE FROM packets WHERE time < ?`, before.UnixMicro()); err != nil {
		return err
	}
	if _, err := r.db.Exec(`DELETE FROM events WHERE time < ?`, before.UnixMilli()); err != nil {
		return err
	}
	_, err := r.db.Exec(`DELETE FROM sessions WHERE COALESCE(ended_at, started_at) < ?
		AND NOT EXISTS (SELECT 1 FROM packets WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM events WHERE session_id = sessions.id)`, before.UnixMilli())
	return err
}
