package recorder

import (
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// 没有 cgo 时（Linux Web 版静态编译、交叉编译）用纯 Go 的 modernc.org/sqlite，库文件格式与桌面版相同。
const driverName = "sqlite"

// Reject multi-statement _pragma DSN values before any connection opens.
func init() {
	sqlite.StrictPragmas(true)
}

// Both recorders enable WAL separately under the database initialization lease.
func writeDSN(path string) string {
	return fileURI(path) + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
}

// readDSN 是只读连接，查询历史文件时不影响正在写的连接。
func readDSN(path string) string {
	return fileURI(path) + "?mode=ro&_pragma=busy_timeout(5000)"
}

// readOnlyDSN is used by the unified recorder's strictly read-only pools.
// Legacy readDSN intentionally stays writable for VACUUM INTO snapshot export.
func readOnlyDSN(path string) string {
	return fileURI(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
}

// isFull 表示文件已到 max_page_count 上限，需要换下一个文件。
func isFull(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_FULL
}

func isBusy(err error) bool {
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	code := e.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}
