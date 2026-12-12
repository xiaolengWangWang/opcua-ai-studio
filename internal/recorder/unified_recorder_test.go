package recorder

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestUnifiedRecorderPersistsAllRecordsInUnifiedEvents(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenUnifiedDaily(dir)
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.Record(session, device.Event{
		Time: at, RequestID: 11, ConnectionID: "conn-11", Protocol: device.ProtocolOPCUA,
		Family: "OPC UA", Dir: device.DirTX, Operation: "READ", Detail: "Read ns=2;s=Demo.Value",
		Status: device.StatusSent, Raw: []byte{0x01, 0x02, 0x03},
	})
	r.Record(session, device.Event{
		Time: at.Add(82 * time.Microsecond), RequestID: 11, ConnectionID: "conn-11", Protocol: device.ProtocolOPCUA,
		Family: "OPC UA", Dir: device.DirRX, Operation: "READ", Detail: "Read completed",
		Status: device.StatusSuccess, RTT: 82 * time.Microsecond, Raw: []byte{0x04, 0x05},
	})
	r.Line(session, at, "OPC UA 会话已连接")
	r.Connect(Connection{
		Time: at, Session: session, Target: "opc.tcp://127.0.0.1:4840",
		Policy: "None", Mode: "None", OK: true, Server: "Test Server",
		Detail: `{"product":"Test Server"}`,
	})
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}
	path := r.Path()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var eventCount, payloadCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM events").Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM event_payloads").Scan(&payloadCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 4 || payloadCount != 2 {
		t.Fatalf("unified rows events=%d payloads=%d, want 4 and 2", eventCount, payloadCount)
	}
	for _, legacyTable := range []string{"packets", "logs", "connections"} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", legacyTable).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("new v1.6 volume unexpectedly contains legacy table %q", legacyTable)
		}
	}

	packets, err := r.SessionPackets(session, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 2 {
		t.Fatalf("session packets = %d, want 2", len(packets))
	}
	if packets[0].Dir != device.DirTX || packets[0].Status != device.StatusSent ||
		packets[0].ConnectionID != "conn-11" || packets[0].Operation != "READ" ||
		string(packets[0].Raw) != string([]byte{0x01, 0x02, 0x03}) {
		t.Fatalf("TX event metadata/payload not restored: %+v", packets[0])
	}
	if packets[1].Dir != device.DirRX || packets[1].RTT != 82*time.Microsecond ||
		packets[1].Protocol != device.ProtocolOPCUA || packets[1].Detail != "Read completed" {
		t.Fatalf("RX event metadata/RTT not restored: %+v", packets[1])
	}
	lines, err := r.Lines(session, 10)
	if err != nil || len(lines) != 1 || lines[0].Text != "OPC UA 会话已连接" {
		t.Fatalf("log event not restored: %+v, %v", lines, err)
	}
	connections, err := r.Connections(10)
	if err != nil || len(connections) != 1 || connections[0].Session != session ||
		!connections[0].OK || connections[0].End.IsZero() {
		t.Fatalf("connection SYS event not restored: %+v, %v", connections, err)
	}
}

func TestUnifiedSessionUIDSurvivesDailyVolumeRotation(t *testing.T) {
	advance := fakeDay(t, time.Date(2026, 12, 5, 23, 59, 0, 0, time.Local))
	dir := t.TempDir()
	r, err := OpenUnifiedDaily(dir)
	if err != nil {
		t.Fatal(err)
	}

	endedSession, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://ended:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://localhost:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.EndSession(endedSession); err != nil {
		t.Fatal(err)
	}

	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirTX, Status: device.StatusSent, Raw: []byte{1, 2},
	})
	r.Line(session, time.Now(), "first-volume log")
	// Wait for the 150 ms writer cadence so the first event is committed in volume one.
	time.Sleep(250 * time.Millisecond)
	firstPath := r.Path()

	advance(2 * time.Minute)
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 2, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusSuccess, RTT: 104 * time.Microsecond, Raw: []byte{3, 4},
	})
	r.Line(session, time.Now(), "second-volume log")
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}
	secondPath := r.Path()
	if firstPath == secondPath {
		t.Fatal("daily rollover did not switch to a new volume")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	files, err := r.Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("volumes = %d, want 2: %v", len(files), files)
	}
	var uid string
	var localIDs []int64
	for _, path := range files {
		db, err := sql.Open(driverName, readDSN(filepath.Clean(path)))
		if err != nil {
			t.Fatal(err)
		}
		var localID int64
		var got string
		if err := db.QueryRow(`SELECT id, session_uid FROM sessions
			WHERE CAST(json_extract(config_json, '$.session_key') AS INTEGER) = ?`, session).Scan(&localID, &got); err != nil {
			db.Close()
			t.Fatalf("logical session %d missing from %s: %v", session, path, err)
		}
		localIDs = append(localIDs, localID)
		if uid == "" {
			uid = got
		} else if uid != got {
			db.Close()
			t.Fatalf("session UID changed across volumes: %s != %s", uid, got)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if localIDs[0] == localIDs[1] {
		t.Fatalf("session primary keys should be volume-local, got same ID %d", localIDs[0])
	}

	packets, err := r.SessionPackets(session, 10)
	if err != nil || len(packets) != 2 {
		t.Fatalf("cross-volume session query returned %d packets: %v", len(packets), err)
	}
	lines, err := r.Lines(session, 10)
	if err != nil || len(lines) != 2 {
		t.Fatalf("cross-volume logical-session log query returned %d lines: %v", len(lines), err)
	}

	// A fresh process instance must still resolve the same logical key across
	// both volumes without relying on the previous process's in-memory map.
	reopened, err := OpenUnifiedDaily(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	packets, err = reopened.SessionPackets(session, 10)
	if err != nil || len(packets) != 2 {
		t.Fatalf("restart recovery returned %d packets: %v", len(packets), err)
	}
	lines, err = reopened.Lines(session, 10)
	if err != nil || len(lines) != 2 {
		t.Fatalf("restart recovery returned %d log lines: %v", len(lines), err)
	}
}


func TestUnifiedRecorderQueueBackpressureWhenFull(t *testing.T) {
	queue := make(chan unifiedItem, 1)
	queue <- unifiedItem{kind: unifiedLine}
	r := &UnifiedRecorder{ch: queue}

	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(started)
		r.enqueue(unifiedItem{kind: unifiedPacket, session: 7})
		close(done)
	}()
	<-started

	select {
	case <-done:
		t.Fatal("enqueue returned while the bounded queue was full")
	case <-time.After(25 * time.Millisecond):
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		t.Fatalf("queue saturation rejected %d records; want zero", dropped)
	}

	<-queue
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("enqueue did not resume after queue capacity became available")
	}
	if item := <-queue; item.kind != unifiedPacket || item.session != 7 {
		t.Fatalf("queued item = %+v, want packet for session 7", item)
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		t.Fatalf("backpressure incremented Dropped to %d; want zero", dropped)
	}
}

func TestUnifiedRecorderPersistsBurstWithoutQueueDrops(t *testing.T) {
	const records = 10_000
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", 1)
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	for i := 0; i < records; i++ {
		r.Record(session, device.Event{
			Time: started.Add(time.Duration(i) * time.Microsecond),
			RequestID: uint64(i + 1), Protocol: device.ProtocolOPCUA,
			Dir: device.DirRX, Operation: "READ", Detail: "recorder burst",
			Status: device.StatusSuccess, Raw: []byte{byte(i), byte(i >> 8)},
		})
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		t.Fatalf("recorder rejected %d of %d burst records", dropped, records)
	}
	path := r.Path()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)

	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var eventCount, payloadCount, uniqueRequests int
	if err := db.QueryRow("SELECT COUNT(*) FROM events WHERE direction = 'RX'").Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM event_payloads").Scan(&payloadCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(DISTINCT request_id) FROM events WHERE direction = 'RX'").Scan(&uniqueRequests); err != nil {
		t.Fatal(err)
	}
	if eventCount != records || payloadCount != records || uniqueRequests != records {
		t.Fatalf("persisted events=%d payloads=%d unique requests=%d; want %d each",
			eventCount, payloadCount, uniqueRequests, records)
	}
	t.Logf("persisted %d events and raw payloads in %s (%.0f events/s end-to-end)",
		records, elapsed, float64(records)/elapsed.Seconds())
}


func TestUnifiedRecorderSampleBackpressuresWhenQueueIsFull(t *testing.T) {
	queue := make(chan unifiedItem, 1)
	queue <- unifiedItem{kind: unifiedLine}
	key := [2]string{"target", "node"}
	r := &UnifiedRecorder{
		ch: queue,
		blocks: map[[2]string]*block{
			key: {target: key[0], node: key[1], samples: make([]Sample, blockSamples-1)},
		},
	}

	done := make(chan struct{})
	go func() {
		r.Sample("target", map[string]Sample{
			"node": {Time: time.Now(), Value: 42},
		})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Sample returned while the bounded queue was full")
	case <-time.After(25 * time.Millisecond):
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		t.Fatalf("queue saturation rejected %d trend samples; want zero", dropped)
	}

	<-queue
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Sample did not resume after queue capacity became available")
	}
	item := <-queue
	if item.kind != unifiedSamples || item.block == nil || len(item.block.samples) != blockSamples {
		t.Fatalf("queued trend item = %+v; want one full %d-sample block", item, blockSamples)
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		t.Fatalf("trend backpressure incremented Dropped to %d; want zero", dropped)
	}
}


func TestUnifiedRecorderRecoversAfterTemporaryWriterPause(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	path := r.Path()
	r.writeMu.Lock()

	const records = unifiedQueueCapacity + unifiedBatchSize + 100
	producerDone := make(chan struct{})
	go func() {
		for i := 0; i < records; i++ {
			r.Record(session, device.Event{
				Time: time.Now(), RequestID: uint64(i + 1), Protocol: device.ProtocolOPCUA,
				Dir: device.DirRX, Operation: "READ", Status: device.StatusSuccess, Raw: []byte{byte(i), 0xA5},
			})
		}
		close(producerDone)
	}()
	select {
	case <-producerDone:
		r.writeMu.Unlock()
		_ = r.Close()
		t.Fatal("producer completed while the recorder writer was paused")
	case <-time.After(100 * time.Millisecond):
	}

	r.writeMu.Unlock()
	select {
	case <-producerDone:
	case <-time.After(10 * time.Second):
		_ = r.Close()
		t.Fatal("producer did not resume after the recorder writer was released")
	}
	if dropped := r.Dropped.Load(); dropped != 0 {
		_ = r.Close()
		t.Fatalf("temporary writer pause rejected %d records", dropped)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("recorder did not recover after temporary writer contention: %v", err)
	}
	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var events, payloads int
	if err := db.QueryRow("SELECT COUNT(*) FROM events WHERE direction='RX'").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM event_payloads").Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if events != records || payloads != records {
		t.Fatalf("temporary writer pause persisted events=%d payloads=%d, want %d each", events, payloads, records)
	}
}

func TestUnifiedRecorderSustainedLoadPerformance(t *testing.T) {
	if os.Getenv("OPCUA_SQLITE_PERF") != "1" {
		t.Skip("set OPCUA_SQLITE_PERF=1 to run the sustained SQLite acceptance test")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the 10,000 events/s acceptance gate runs on Linux CI")
	}
	const (
		records = 50_000
		workers = 4
	)
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", 1)
	if err != nil {
		_ = r.Close()
		t.Fatal(err)
	}
	latencies := make([]time.Duration, records)
	started := time.Now()
	var wg sync.WaitGroup
	perWorker := records / workers
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				index := worker*perWorker + i
				before := time.Now()
				r.Record(session, device.Event{
					Time: started.Add(time.Duration(index) * time.Microsecond),
					RequestID: uint64(index + 1), Protocol: device.ProtocolOPCUA,
					Dir: device.DirRX, Operation: "READ", Status: device.StatusSuccess,
					Raw: []byte{byte(index), byte(index >> 8), byte(index >> 16), 0xA5},
				})
				latencies[index] = time.Since(before)
			}
		}(worker)
	}
	wg.Wait()
	if dropped := r.Dropped.Load(); dropped != 0 {
		_ = r.Close()
		t.Fatalf("sustained load rejected %d of %d records", dropped, records)
	}
	path := r.Path()
	drainStarted := time.Now()
	if err := r.Close(); err != nil {
		t.Fatalf("sustained-load recorder close: %v", err)
	}
	drain := time.Since(drainStarted)
	elapsed := time.Since(started)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p95 := latencies[(len(latencies)-1)*95/100]
	p99 := latencies[(len(latencies)-1)*99/100]
	rate := float64(records) / elapsed.Seconds()

	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var events, payloads, uniqueRequests int
	if err := db.QueryRow("SELECT COUNT(*) FROM events WHERE direction='RX'").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM event_payloads").Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(DISTINCT request_id) FROM events WHERE direction='RX'").Scan(&uniqueRequests); err != nil {
		t.Fatal(err)
	}
	if events != records || payloads != records || uniqueRequests != records {
		t.Fatalf("sustained load persisted events=%d payloads=%d unique requests=%d; want %d each", events, payloads, uniqueRequests, records)
	}
	t.Logf("SQLite sustained load: %d events, %.0f events/s, enqueue p95=%s p99=%s, drain=%s",
		records, rate, p95, p99, drain)
	if rate < 10_000 {
		t.Fatalf("SQLite sustained throughput %.0f events/s is below the 10,000 events/s acceptance target", rate)
	}
}

// Verify exact event/payload associations across statement, session and log
// boundaries. A request ID can be repeated and some events have no payload.
func TestUnifiedPacketBatchAssociations(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var sessions [2]int64
	for i := range sessions {
		sessions[i], err = r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", i+1)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 321; i++ {
		session := sessions[(i/133)%2]
		if i == 109 {
			r.Line(session, time.Now(), "boundary")
		}
		var raw []byte
		if i%3 != 0 {
			raw = []byte{byte(i), byte(i >> 8)}
		}
		r.Record(session, device.Event{Time: time.UnixMilli(1700000000000 + int64(i)),
			RequestID: uint64(i % 7), Protocol: device.ProtocolOPCUA, Dir: device.DirRX,
			Operation: "READ", Status: device.StatusSuccess, Raw: raw})
	}
	path := r.Path()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT e.created_at, e.request_id, e.payload_len, p.raw_bytes, e.session_id
		FROM events e LEFT JOIN event_payloads p ON p.event_id=e.id WHERE e.direction='RX' ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	var ids [2]int64
	for rows.Next() {
		var at, request, session int64
		var length int
		var raw []byte
		if err := rows.Scan(&at, &request, &length, &raw, &session); err != nil {
			t.Fatal(err)
		}
		key := (n / 133) % 2
		if ids[key] == 0 {
			ids[key] = session
		}
		if session != ids[key] || at != 1700000000000+int64(n) || request != int64(n%7) ||
			length != len(raw) || (n%3 == 0 && raw != nil) ||
			(n%3 != 0 && (len(raw) != 2 || raw[0] != byte(n) || raw[1] != byte(n>>8))) {
			t.Fatalf("incorrect association at %d: %d %d %x", n, at, request, raw)
		}
		n++
	}
	if err := rows.Err(); err != nil || n != 321 || ids[0] == ids[1] {
		t.Fatalf("read %d events for %v: %v", n, ids, err)
	}
}
