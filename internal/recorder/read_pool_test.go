package recorder

import (
	"database/sql"
	"runtime"
	"testing"
	"time"
)

func TestReadProfileLimits(t *testing.T) {
	cpus := max(1, runtime.NumCPU())

	desktopOpen, desktopIdle, desktopTimeout := ProfileDesktop.limits()
	if desktopOpen != min(4, cpus) || desktopIdle != min(2, desktopOpen) || desktopTimeout != 5*time.Minute {
		t.Fatalf("desktop read limits = (%d,%d,%s)", desktopOpen, desktopIdle, desktopTimeout)
	}

	webOpen, webIdle, webTimeout := ProfileWebServer.limits()
	if webOpen != min(8, cpus) || webIdle != min(4, webOpen) || webTimeout != 3*time.Minute {
		t.Fatalf("web read limits = (%d,%d,%s)", webOpen, webIdle, webTimeout)
	}
}

func TestActiveReadPoolIsReadOnlyAndReused(t *testing.T) {
	r, err := OpenUnifiedDailyWithProfile(t.TempDir(), ProfileWebServer)
	if err != nil {
		t.Fatal(err)
	}
	r.activeReadMu.RLock()
	pool := r.activeRead
	r.activeReadMu.RUnlock()
	if pool == nil || pool.db == nil {
		t.Fatal("active read pool was not initialized")
	}
	db := pool.db
	wantOpen, _, _ := ProfileWebServer.limits()
	if got := db.Stats().MaxOpenConnections; got != wantOpen {
		t.Fatalf("web read pool max connections = %d, want %d", got, wantOpen)
	}

	var queryOnly int
	if err := db.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatal(err)
	}
	if queryOnly != 1 {
		t.Fatalf("query_only = %d, want 1", queryOnly)
	}
	if _, err := db.Exec("CREATE TABLE forbidden_write(id INTEGER)"); err == nil {
		t.Fatal("read-only pool accepted a schema write")
	}

	var first, second *sql.DB
	if err := r.allFiles(func(_ string, got *sql.DB) error {
		first = got
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.allFiles(func(_ string, got *sql.DB) error {
		second = got
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if first == nil || first != second || first != db {
		t.Fatal("active volume reads did not reuse the bounded read pool")
	}

	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err == nil {
		t.Fatal("active read pool remained open after recorder close")
	}
}
