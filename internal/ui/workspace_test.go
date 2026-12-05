package ui

import (
	"strings"
	"testing"

	"opcua-ai-studio/internal/device"
	"opcua-ai-studio/internal/service"
)

func TestQualityStripUsesSharedFilters(t *testing.T) {
	d := searchDesktop(t)
	if d.qualityCounts["全部"] != 4 || d.qualityCounts["GOOD"] != 3 || d.qualityCounts["BAD"] != 1 {
		t.Fatalf("quality counts: %v", d.qualityCounts)
	}
	d.qualityTiles["BAD"].OnTapped()
	if d.resultFilter.Selected != "BAD" || len(d.visible) != 1 || d.qualityCounts["全部"] != 4 {
		t.Fatalf("quality filter did not preserve overall totals: %v", d.qualityCounts)
	}
	d.qualityTiles["全部"].OnTapped()
	if len(d.visible) != 4 {
		t.Fatal("all results not restored")
	}
	rr := append([]device.ReadResult(nil), d.snapshot.Results...)
	rr[0].Quality = "UNKNOWN"
	rr[0].Execution = "PARSE_FAILED"
	d.refresh(service.Snapshot{Revision: 901, State: "connected", Target: "opc.tcp://actual:4840", Results: rr, Polling: true})
	d.qualityTiles["UNKNOWN"].OnTapped()
	if len(d.visible) != 1 || d.qualityCounts["UNKNOWN"] != 1 || !strings.Contains(d.pointSummary.String(), "解析或类型错误 1") {
		t.Fatal("unknown quality and parse failure not distinguished")
	}
}

func TestStatusBarUsesLiveSessionNotEditedEndpoint(t *testing.T) {
	d := searchDesktop(t)
	d.refresh(service.Snapshot{Revision: 902, State: "connected", Target: "opc.tcp://actual:4840", Polling: true, RecordDir: "records"})
	d.host.SetText("edited")
	if d.activeEndpoint.Text != "opc.tcp://actual:4840" || d.pollStatus.Text != "读取：轮询中" || d.recordStatus.Text != "记录：已配置" {
		t.Fatal("status bar not tied to live session")
	}
	d.refresh(service.Snapshot{Revision: 903, State: "disconnected", Target: "opc.tcp://actual:4840", RecordError: "disk full"})
	if d.activeEndpoint.Text != "未建立会话" || d.pollStatus.Text != "读取：待机" || d.recordStatus.Text != "记录：异常" {
		t.Fatal("disconnected or error state not reflected")
	}
}
