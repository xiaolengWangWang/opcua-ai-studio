package recorder

import (
	"context"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestUnifiedEventCursorAndFTSAcrossVolumes(t *testing.T) {
	advance := fakeDay(t, time.Date(2026, 12, 5, 23, 59, 0, 0, time.Local))
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.StartSession(device.ProtocolOPCUA, "opc.tcp://cursor-test:4840", 1)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.RLock()
	sessionUID := r.sessions[session].uid
	r.mu.RUnlock()

	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 1, Protocol: device.ProtocolOPCUA,
		Dir: device.DirTX, Status: device.StatusSent, Detail: "needle first volume",
	})
	time.Sleep(250 * time.Millisecond)
	firstPath := r.Path()

	advance(2 * time.Minute)
	r.Record(session, device.Event{
		Time: time.Now(), RequestID: 2, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusTimeout, RTT: 82 * time.Microsecond,
		Detail: "needle second volume fault",
	})
	r.Record(session, device.Event{
		Time: time.Now().Add(time.Millisecond), RequestID: 3, Protocol: device.ProtocolOPCUA,
		Dir: device.DirRX, Status: device.StatusSuccess, RTT: 104 * time.Microsecond,
		Detail: "third volume-local event",
	})
	if err := r.EndSession(session); err != nil {
		t.Fatal(err)
	}
	secondPath := r.Path()
	if firstPath == secondPath {
		t.Fatal("expected daily rotation before writing second-volume events")
	}

	filter := UnifiedEventFilter{SessionUID: sessionUID, Limit: 1}
	var all []UnifiedEventRecord
	var cursor *UnifiedEventCursor
	for pageNo := 0; pageNo < 5; pageNo++ {
		page, err := r.QueryEventsCursor(context.Background(), filter, cursor)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			break
		}
		cursor = page.Next
	}
	if len(all) != 3 {
		t.Fatalf("cursor query returned %d events, want 3", len(all))
	}
	if all[0].VolumeID == all[2].VolumeID || all[0].EventID != 2 || all[1].EventID != 1 || all[2].EventID != 1 {
		t.Fatalf("unexpected volume-aware order: %+v", all)
	}
	if all[0].PayloadLen != 0 || all[0].Summary != "third volume-local event" {
		t.Fatalf("event query should return hot metadata without payload BLOBs: %+v", all[0])
	}

	errorsOnly := filter
	errorsOnly.ErrorsOnly = true
	errorsOnly.Limit = 10
	faults, err := r.QueryEventsCursor(context.Background(), errorsOnly, nil)
	if err != nil || len(faults.Items) != 1 || faults.Items[0].Status != string(device.StatusTimeout) {
		t.Fatalf("error-only filter returned %+v, %v", faults.Items, err)
	}

	searchFilter := UnifiedEventFilter{SessionUID: sessionUID, Limit: 10}
	matches, err := r.SearchEventsFTS(context.Background(), "needle", searchFilter)
	if err != nil || len(matches) != 2 {
		t.Fatalf("FTS cross-volume search returned %d rows: %v", len(matches), err)
	}
	if matches[0].VolumeID == matches[1].VolumeID {
		t.Fatalf("FTS results should include both volumes: %+v", matches)
	}

	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// History queries remain available after the writer and active pool close.
	page, err := r.QueryEventsCursor(context.Background(), filter, nil)
	if err != nil || len(page.Items) != 1 || page.Next == nil {
		t.Fatalf("closed-recorder cursor query failed: %+v, %v", page, err)
	}
}

func TestUnifiedEventCursorRejectsMissingVolume(t *testing.T) {
	r, err := OpenUnifiedDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	_, err = r.QueryEventsCursor(context.Background(), UnifiedEventFilter{}, &UnifiedEventCursor{
		VolumeID: "missing-volume",
		EventID:  1,
	})
	if err != ErrEventCursorVolumeNotFound {
		t.Fatalf("missing cursor volume error = %v", err)
	}
}

func TestUnifiedEventFilterValidationAndLimitCap(t *testing.T) {
	filter, err := normalizeUnifiedEventFilter(UnifiedEventFilter{Direction: "bad", Limit: 1000})
	if err == nil {
		t.Fatal("invalid direction should be rejected")
	}
	filter, err = normalizeUnifiedEventFilter(UnifiedEventFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if filter.Limit != maxUnifiedEventLimit {
		t.Fatalf("limit = %d, want %d", filter.Limit, maxUnifiedEventLimit)
	}
}
