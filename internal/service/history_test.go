package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/simulator"
)

// A connection, its run log, its requests and trend samples are kept in the
// record database and read back, also after the program closes.
func TestConnectionsLogsAndTrendsArePersisted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	c := New(Options{RecordDir: dir})
	defer c.Close()
	if err := c.StartDemo(ctx); err != nil {
		t.Fatal(err)
	}
	s := c.Snapshot()
	at := time.Now()
	c.RecordSamples(map[string]Sample{simulator.CounterNode: {Time: at, Value: 42}})
	h, err := c.History([]string{simulator.CounterNode}, at.Add(-time.Second))
	if err != nil || len(h[simulator.CounterNode]) != 1 {
		t.Fatalf("trend: %v %v", h, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	c = New(Options{RecordDir: dir})
	defer c.Close()
	cc, err := c.Connections(10)
	if err != nil || len(cc) != 1 {
		t.Fatalf("connections: %+v %v", cc, err)
	}
	if got := cc[0]; !got.OK || got.Target != s.DemoTarget || got.Policy != "None" || got.Session != s.Session || got.End.IsZero() || !strings.Contains(got.Detail, "Namespaces") {
		t.Fatalf("connection: %+v", got)
	}
	lines, packets, err := c.SessionRecords(s.Session, 100)
	if err != nil || len(packets) == 0 {
		t.Fatalf("%d packets, %v", len(packets), err)
	}
	var log []string
	for _, l := range lines {
		log = append(log, l.Text)
	}
	if !strings.Contains(strings.Join(log, "\n"), "OPC UA 会话已连接") {
		t.Fatalf("log: %v", log)
	}
	for _, op := range []string{"GET_ENDPOINTS", "CONNECT", "DISCONNECT"} {
		var tx, rx *device.Event
		for i := range packets {
			p := &packets[i]
			if p.Operation != op {
				continue
			}
			if p.Dir == device.DirTX {
				tx = p
			} else if p.Dir == device.DirRX {
				rx = p
			}
		}
		if tx == nil || rx == nil || tx.ConnectionID == "" || tx.ConnectionID != rx.ConnectionID ||
			tx.RequestID != rx.RequestID || tx.Detail == "" || rx.Detail == "" || rx.Status != device.StatusSuccess {
			t.Fatalf("%s persisted events: tx=%+v rx=%+v", op, tx, rx)
		}
		if !strings.Contains(strings.Join(log, "\n"), "RX "+op+" · "+rx.Detail) {
			t.Fatalf("missing %s completion in session log: %v", op, log)
		}
	}
	if all, err := c.LogHistory(100); err != nil || len(all) < len(lines) {
		t.Fatalf("log history: %d %v", len(all), err)
	}
	// Reading another Endpoint's trend finds nothing.
	if h, err := c.History([]string{simulator.CounterNode}, at.Add(-time.Second)); err != nil || len(h[simulator.CounterNode]) != 0 {
		t.Fatalf("trend without a connection: %v %v", h, err)
	}
}

func TestFailedConnectionTraceAfterReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sim, err := simulator.Start(ctx, "opc.tcp://127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	dir := t.TempDir()
	c := New(Options{RecordDir: dir})
	defer c.Close()
	cfg := DefaultConfig()
	cfg.Target = sim.Endpoint
	cfg.Username = "operator"
	cfg.Password = "credential-must-not-be-logged"
	if err := c.Connect(ctx, cfg); err == nil {
		t.Fatal("anonymous demo accepted username authentication")
	}
	session := c.Snapshot().Session
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	reader := New(Options{RecordDir: dir})
	defer reader.Close()
	lines, packets, err := reader.SessionRecords(session, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range packets {
		if strings.Contains(p.Detail+p.Error, cfg.Password) {
			t.Fatal("credential in packet")
		}
		if p.Operation == "CONNECT" && p.Dir == device.DirRX && p.Status == device.StatusConnectionError && p.Error != "" {
			found = true
		}
	}
	if !found || len(lines) == 0 {
		t.Fatalf("missing failed connection records: %+v", packets)
	}
	for _, line := range lines {
		if strings.Contains(line.Text, cfg.Password) {
			t.Fatal("credential in log")
		}
	}
}
