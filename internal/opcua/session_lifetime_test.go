package opcua

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/simulator"
)

func TestSessionSurvivesDialDeadline(t *testing.T) {
	s, err := simulator.Start(t.Context(), "opc.tcp://127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	o := DefaultOptions()
	o.Timeout = 3 * time.Second
	c, err := Dial(t.Context(), s.Endpoint, o)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(o.Timeout + 100*time.Millisecond)
	a, err := device.ParseAddress(simulator.CounterNode, "Int32", 1)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := device.ParseValue(a, "73")
	w, err := c.Write(t.Context(), a, value)
	if err != nil || w.State != "CONFIRMED" {
		t.Fatalf("write: %+v %v", w, err)
	}
	rr, err := c.Read(t.Context(), []device.Address{a})
	if err != nil || len(rr) != 1 || rr[0].Value.Integer != "73" {
		t.Fatalf("read: %+v %v", rr, err)
	}
}

func TestNonFinitePointDoesNotCorruptReadJSON(t *testing.T) {
	_, ns, target := testServer(t, nil, server.EnableSecurity("None", ua.MessageSecurityModeNone))
	bad := ns.AddNode(server.NewVariableNode(ua.NewStringNodeID(ns.ID(), "NaN"), "NaN", math.NaN()))
	good := ns.AddNode(server.NewVariableNode(ua.NewStringNodeID(ns.ID(), "Good"), "Good", int32(42)))
	c, err := Dial(context.Background(), target, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a, _ := device.ParseAddress(bad.ID().String(), "Auto", 1)
	b, _ := device.ParseAddress(good.ID().String(), "Auto", 1)
	rr, err := c.Read(t.Context(), []device.Address{a, b})
	if err != nil || len(rr) != 2 || rr[0].Execution != "PARSE_FAILED" || rr[1].Value.Integer != "42" {
		t.Fatalf("read: %+v %v", rr, err)
	}
	if _, err := json.Marshal(rr); err != nil {
		t.Fatal(err)
	}
}
