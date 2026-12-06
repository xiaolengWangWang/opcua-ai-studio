package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/simulator"
)

func TestCLIReadWriteAndWriteGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := simulator.Start(ctx, "opc.tcp://127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var out, stderr bytes.Buffer
	if code := Run(ctx, []string{"-endpoint", s.Endpoint, "-json", "read", simulator.CounterNode}, &out, &stderr); code != 0 {
		t.Fatalf("%d %s", code, stderr.String())
	}
	var rr []device.ReadResult
	if err = json.Unmarshal(out.Bytes(), &rr); err != nil || rr[0].Value.Integer != "42" {
		t.Fatalf("%s %v", out.String(), err)
	}
	out.Reset()
	stderr.Reset()
	if code := Run(ctx, []string{"-endpoint", s.Endpoint, "-type", "Int32", "write", simulator.CounterNode, "123"}, &out, &stderr); code != 2 {
		t.Fatalf("write gate %d", code)
	}
	out.Reset()
	stderr.Reset()
	recordDir := t.TempDir()
	if code := Run(ctx, []string{"-endpoint", s.Endpoint, "-type", "Int32", "-allow-write", "-record", recordDir, "write", simulator.CounterNode, "123"}, &out, &stderr); code != 0 {
		t.Fatalf("write %d %s", code, stderr.String())
	}
	volumes, err := filepath.Glob(filepath.Join(recordDir, "events-*.sqlite3"))
	if err != nil || len(volumes) == 0 {
		t.Fatalf("CLI did not create a SQLite v1.6 volume: files=%v err=%v", volumes, err)
	}
	db, err := sql.Open("sqlite", volumes[0])
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var schemaVersion int
	if err := db.QueryRow("SELECT schema_version FROM volume_meta WHERE id=1").Scan(&schemaVersion); err != nil {
		t.Fatalf("CLI -record did not use the unified v1.6 schema: %v", err)
	}
	if schemaVersion != 1600 {
		t.Fatalf("CLI SQLite schema version = %d, want 1600", schemaVersion)
	}
	var eventCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM events e JOIN sessions s ON s.id=e.session_id WHERE s.protocol='opcua'").Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount == 0 {
		t.Fatal("CLI -record did not persist OPC UA service events")
	}
	var legacyPackets int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='packets'").Scan(&legacyPackets); err != nil {
		t.Fatal(err)
	}
	if legacyPackets != 0 {
		t.Fatal("CLI created a legacy packets table instead of the unified event schema")
	}
}

func TestCLITypeMismatchReturnsFailureWithOriginalQuality(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := simulator.Start(ctx, "opc.tcp://127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var out, stderr bytes.Buffer
	code := Run(ctx, []string{"-endpoint", s.Endpoint, "-type", "String", "-json", "read", simulator.CounterNode}, &out, &stderr)
	var rr []device.ReadResult
	if err := json.Unmarshal(out.Bytes(), &rr); err != nil {
		t.Fatal(err)
	}
	if code != 1 || len(rr) != 1 || rr[0].Quality != "GOOD" || rr[0].Error == "" {
		t.Fatalf("mismatch reported success: code=%d, results=%+v", code, rr)
	}
}
