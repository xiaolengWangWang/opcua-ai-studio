package recorder

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestAIDiagnosticDefaultsToRedactedAndBounded(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://192.168.10.25:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusTimeout, RTT: 82 * time.Microsecond,
		Detail: "Read ns=2;s=Secret.Node at opc.tcp://192.168.10.25:4840",
		Raw:    []byte("SENSITIVE_RAW_PAYLOAD"),
	})
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "diagnostic.ai.json")
	if err := r.ExportAIDiagnostic(context.Background(), path, AIDiagnosticOptions{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > maxAIDiagnosticBytes {
		t.Fatalf("package too large: %d", len(data))
	}
	text := string(data)
	for _, secret := range []string{"192.168.10.25", "Secret.Node", "SENSITIVE_RAW_PAYLOAD"} {
		if strings.Contains(text, secret) {
			t.Errorf("default diagnostic leaked %q", secret)
		}
	}

	var pkg aiDiagnosticPackage
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.FormatVersion != "1.0" || pkg.EventCount < 1 || len(pkg.FaultEvidence) == 0 {
		t.Fatalf("incomplete diagnostic package: %+v", pkg)
	}
	if !strings.Contains(pkg.FaultEvidence[0].Summary, "REDACTED") {
		t.Fatalf("sensitive summary was not redacted: %q", pkg.FaultEvidence[0].Summary)
	}
}

func TestAIDiagnosticExplicitTargetOptIn(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://127.0.0.1:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusTimeout, RTT: 104 * time.Microsecond,
		Detail: "Read completed",
	})
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "opt-in.ai.json")
	if err := r.ExportAIDiagnostic(context.Background(), path, AIDiagnosticOptions{IncludeTargets: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "127.0.0.1") {
		t.Fatal("explicit target opt-in was not honored")
	}
}

func TestAIDiagnosticRejectsInvalidRange(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	err = r.ExportAIDiagnostic(context.Background(), filepath.Join(t.TempDir(), "bad.ai.json"), AIDiagnosticOptions{
		From: time.Now(), To: time.Now().Add(-time.Minute),
	})
	if err == nil {
		t.Fatal("expected invalid time range error")
	}
}
