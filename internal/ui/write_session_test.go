package ui

import (
	"testing"

	"opcua-ai-studio/internal/service"
)

func TestWriteConfirmationBoundToOriginalSession(t *testing.T) {
	f := &writeForm{generation: 12, target: "opc.tcp://server-a:4840"}
	s := service.Snapshot{Generation: 12, Target: f.target, State: "connected"}
	if !f.matchesSession(s) {
		t.Fatal("original session rejected")
	}
	s.Generation++
	if f.matchesSession(s) {
		t.Fatal("reconnected session accepted old confirmation")
	}
	s.Generation = 12
	s.Target = "opc.tcp://server-b:4840"
	if f.matchesSession(s) {
		t.Fatal("different endpoint accepted old confirmation")
	}
	s.Target = f.target
	s.State = "disconnected"
	if f.matchesSession(s) {
		t.Fatal("disconnected session accepted")
	}
}
