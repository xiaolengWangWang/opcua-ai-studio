package service

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func lockControllerTestSQLiteFile(t *testing.T, path string) func() {
	t.Helper()
	uriPath := filepath.ToSlash(path)
	if filepath.IsAbs(path) && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := (&url.URL{Scheme: "file", Path: uriPath}).String() + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		_ = conn.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			_ = conn.Close()
			_ = db.Close()
		})
	}
}

func TestConnectDoesNotHoldControllerLockWhileSQLiteSessionStartWaits(t *testing.T) {
	c := New(Options{RecordDir: t.TempDir()})
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	if c.rec == nil {
		t.Fatal("controller did not open the SQLite recorder")
	}
	release := lockControllerTestSQLiteFile(t, c.rec.Path())
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := DefaultConfig()
	cfg.Target = "opc.tcp://127.0.0.1:4840"
	connectDone := make(chan error, 1)
	go func() { connectDone <- c.Connect(ctx, cfg) }()

	stateSeen := make(chan Snapshot, 1)
	go func() {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			snapshot := c.Snapshot()
			if snapshot.State == "connecting" {
				stateSeen <- snapshot
				return
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				return
			}
		}
	}()

	select {
	case snapshot := <-stateSeen:
		if snapshot.State != "connecting" {
			t.Fatalf("snapshot state = %q, want connecting", snapshot.State)
		}
	case err := <-connectDone:
		release()
		t.Fatalf("Connect returned before the test observed the blocked session start: %v", err)
	case <-time.After(750 * time.Millisecond):
		release()
		cancel()
		select {
		case <-connectDone:
		case <-time.After(6 * time.Second):
		}
		t.Fatal("Snapshot could not observe connecting state while SQLite session creation was blocked")
	}

	release()
	cancel()
	select {
	case err := <-connectDone:
		if err == nil {
			t.Fatal("Connect unexpectedly succeeded after its context was canceled")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Connect did not finish after the SQLite lock was released")
	}
}

// Hold the recorder's enqueue mutex to deterministically simulate a full bounded queue.
func lockRecorderSendPathForTest(t *testing.T, c *Controller) func() {
	t.Helper()
	field := reflect.ValueOf(c.rec).Elem().FieldByName("sendMu")
	if !field.IsValid() || !field.CanAddr() {
		t.Fatal("recorder send mutex is unavailable to the backpressure test")
	}
	mutex := (*sync.Mutex)(unsafe.Pointer(field.UnsafeAddr()))
	mutex.Lock()
	var once sync.Once
	return func() { once.Do(mutex.Unlock) }
}

func TestDisconnectDoesNotHoldControllerLockWhileRecorderEnqueueBlocks(t *testing.T) {
	c := New(Options{RecordDir: t.TempDir()})
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	if c.rec == nil {
		t.Fatal("controller did not open the SQLite recorder")
	}

	c.mu.Lock()
	c.snap.State = "connected"
	c.mu.Unlock()
	releaseSendPath := lockRecorderSendPathForTest(t, c)
	defer releaseSendPath()

	disconnectDone := make(chan error, 1)
	go func() { disconnectDone <- c.Disconnect() }()
	stateSeen := make(chan struct{})
	go func() {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if c.Snapshot().State == "disconnected" {
				close(stateSeen)
				return
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				return
			}
		}
	}()
	select {
	case <-stateSeen:
	case <-time.After(750 * time.Millisecond):
		releaseSendPath()
		select {
		case <-disconnectDone:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("Snapshot remained blocked while Disconnect waited for recorder enqueue")
	}

	releaseSendPath()
	select {
	case err := <-disconnectDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Disconnect did not finish after recorder enqueue was released")
	}
}
