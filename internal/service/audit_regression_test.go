package service

import (
	"context"
	"testing"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/opcua"
)

func TestNamespaceReadTraversesOtherNamespaceParents(t *testing.T) {
	d := &pointDriver{tree: map[string][]device.Node{
		"i=85": {{NodeID: "ns=3;s=Folder", Class: "Object", DisplayName: "Bridge"}},
		"ns=3;s=Folder": {{NodeID: "ns=2;s=Target", Class: "Variable"}, {NodeID: "ns=3;s=Excluded", Class: "Variable"}},
	}}
	c := pointController(t, d)
	if err := c.ReadAll(t.Context(), "ns=2"); err != nil {
		t.Fatal(err)
	}
	r := c.Snapshot().Results
	if len(r) != 1 || r[0].Address.NodeID != "ns=2;s=Target" || len(r[0].Path) != 2 || r[0].Path[1] != "Bridge" {
		t.Fatalf("namespace filtering lost path or included other nodes: %+v", r)
	}
}

type mismatchDriver struct{ pointDriver }

func (*mismatchDriver) Write(_ context.Context, a device.Address, _ device.Value) (device.WriteResult, error) {
	return device.WriteResult{Address: a, State: "CONFIRMED"}, nil
}

func TestWriteMismatchIsNotSuccessful(t *testing.T) {
	d := &mismatchDriver{}
	c := New(Options{RecordDir: t.TempDir(), Dial: func(context.Context, string, opcua.Options) (device.Driver, error) { return d, nil }})
	defer c.Close()
	cfg := DefaultConfig()
	cfg.Target = "opc.tcp://127.0.0.1:4840"
	if err := c.Connect(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	err := c.Write(t.Context(), WriteRequest{Point: Point{"ns=2;s=Counter", "Int32", 1}, Value: "99", Generation: c.Snapshot().Generation}, true)
	s := c.Snapshot()
	if err == nil || s.Readback != "不一致" || s.WriteResult == nil || s.WriteResult.State != "CONFIRMED" || s.LastError == "" {
		t.Fatalf("mismatch not surfaced: %+v err=%v", s, err)
	}
}
