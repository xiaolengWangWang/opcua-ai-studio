package recorder

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestRetryWriteRetriesKnownBusyErrors(t *testing.T) {
	busy := errors.New("sqlite busy")
	attempts := 0
	var waits []time.Duration
	err := retryWrite(func() error {
		attempts++
		if attempts < 3 {
			return busy
		}
		return nil
	}, func(err error) bool {
		return errors.Is(err, busy)
	}, func(d time.Duration) {
		waits = append(waits, d)
	})
	if err != nil {
		t.Fatalf("retryWrite() error = %v", err)
	}
	if attempts != 3 {
		t.Fatalf("write attempts = %d, want 3", attempts)
	}
	if !slices.Equal(waits, []time.Duration{25 * time.Millisecond, 50 * time.Millisecond}) {
		t.Fatalf("retry delays = %v", waits)
	}
}

func TestRetryWriteDoesNotReplayUnknownCommit(t *testing.T) {
	attempts := 0
	err := retryWrite(func() error {
		attempts++
		return fmt.Errorf("commit failed: %w", errCommitOutcomeUnknown)
	}, func(error) bool { return true }, func(time.Duration) {})
	if !errors.Is(err, errCommitOutcomeUnknown) {
		t.Fatalf("retryWrite() error = %v, want commit outcome unknown", err)
	}
	if attempts != 1 {
		t.Fatalf("write attempts = %d, want 1", attempts)
	}
}

func TestRecorderRetainsFailedBatchAndRejectsNewWrites(t *testing.T) {
	r, err := Open(t.TempDir() + "/packets.db")
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(device.ProtocolOPCUA, "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec("DROP TABLE packets"); err != nil {
		t.Fatal(err)
	}

	first := device.Event{Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA, Dir: device.DirTX, Status: device.StatusSent, Raw: []byte{1, 2, 3}}
	second := device.Event{Time: time.Now(), RequestID: 2, Protocol: device.ProtocolOPCUA, Dir: device.DirTX, Status: device.StatusSent, Raw: []byte{4, 5, 6}}
	r.Record(id, first)
	r.Record(id, second)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		uncommitted, unknown := r.PendingStats()
		if uncommitted == 2 && unknown == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	uncommitted, unknown := r.PendingStats()
	if uncommitted != 2 || unknown != 0 {
		t.Fatalf("pending stats = (%d, %d), want (2, 0); health=%v", uncommitted, unknown, func() error { _, e := r.Health(); return e }())
	}

	r.Record(id, device.Event{Time: time.Now(), RequestID: 3, Protocol: device.ProtocolOPCUA, Dir: device.DirTX, Status: device.StatusSent})
	dropped, writeErr := r.Health()
	if dropped != 1 || writeErr == nil {
		t.Fatalf("after permanent failure: dropped=%d, writeErr=%v; want dropped=1 and an error", dropped, writeErr)
	}
	if err := r.Close(); err == nil {
		t.Fatal("Close() must return the asynchronous write error")
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.failedBatch) != 2 {
		t.Fatalf("retained pending items = %d, want 2", len(r.failedBatch))
	}
	if string(r.failedBatch[0].p.Raw) != string(first.Raw) || string(r.failedBatch[1].p.Raw) != string(second.Raw) {
		t.Fatal("failed batch payloads were changed or discarded")
	}
}
