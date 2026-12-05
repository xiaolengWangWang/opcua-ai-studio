package recorder

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestWriteFailureRetainsAcceptedBatch(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://test:4840", 1)
	if err != nil {
		t.Fatal(err)
	}

	r.dbMu.Lock()
	_, err = r.db.Exec("DROP TABLE packets")
	r.dbMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	r.Record(id, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirTX, Status: device.StatusSent, Raw: []byte{1, 2, 3},
	})
	closeErr := r.Close()
	if closeErr == nil {
		t.Fatal("Close must report the failed write")
	}
	if got := r.Dropped.Load(); got != 0 {
		t.Fatalf("accepted but uncommitted records must not be counted as dropped: %d", got)
	}
	if !strings.Contains(closeErr.Error(), "1 条未提交") {
		t.Fatalf("Close error must report the uncommitted count: %v", closeErr)
	}
	batch := reflect.ValueOf(r).Elem().FieldByName("failedBatch")
	if !batch.IsValid() {
		t.Fatal("failed batch is not retained by Recorder")
	}
	if batch.Len() != 1 {
		t.Fatalf("retained batch length = %d, want 1", batch.Len())
	}
	if _, err := os.Stat(r.Path()); err != nil {
		t.Fatalf("database should remain available for diagnosis: %v", err)
	}
}
