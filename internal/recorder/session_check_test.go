package recorder

import (
	"context"
	"opcua-ai-studio/internal/device"
	"testing"
	"time"
)

func TestVerifyRecordedSession(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenUnifiedDaily(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx := context.Background()
	start := func() int64 {
		key, e := r.StartSession(device.ProtocolOPCUA, "opc.tcp://localhost:4840", 1)
		if e != nil {
			t.Fatal(e)
		}
		r.Record(key, device.Event{Time: time.Now(), Dir: device.DirTX, Protocol: device.ProtocolOPCUA, Status: device.StatusSent, Raw: []byte{1}})
		r.Line(key, time.Now(), "excluded")
		return key
	}
	first := start()
	if err = r.EndSession(first); err != nil {
		t.Fatal(err)
	}
	current := start()
	for _, key := range []int64{0, -1, current} {
		if _, _, e := VerifyRecordedSession(ctx, dir, key); e == nil {
			t.Fatalf("unexpected valid key %d", key)
		}
	}
	if err = r.EndSession(current); err != nil {
		t.Fatal(err)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	files, n, err := VerifyRecordedSession(ctx, dir, current)
	if err != nil || len(files) != 1 || n != 1 {
		t.Fatalf("files=%v packets=%d err=%v", files, n, err)
	}
}
