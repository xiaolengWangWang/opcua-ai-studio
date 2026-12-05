package ui

import (
	"strings"
	"fyne.io/fyne/v2"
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

// Menu actions share the actual filter and search settings with the workspace.
func TestAdvancedMenuChoicesStayInSync(t *testing.T) {
	d := searchDesktop(t)
	find := func(parent, group, label string) *fyne.MenuItem {
		for _, menu := range d.mainMenu.Items {
			if menu.Label != parent {
				continue
			}
			for _, item := range menu.Items {
				if item.Label == group && item.ChildMenu != nil {
					for _, child := range item.ChildMenu.Items {
						if child.Label == label {
							return child
						}
					}
				}
			}
		}
		t.Fatalf("missing menu choice %s/%s/%s", parent, group, label)
		return nil
	}
	bad := find("筛选", "点位质量与高级条件", "BAD")
	all := find("筛选", "点位质量与高级条件", "全部")
	bad.Action()
	if d.resultFilter.Selected != "BAD" || !bad.Checked || all.Checked {
		t.Fatal("menu quality selection is not synchronized")
	}
	d.qualityTiles["全部"].OnTapped()
	if !all.Checked || bad.Checked {
		t.Fatal("quality strip did not update menu")
	}
	exact := find("筛选", "点位搜索方式", "精确")
	exact.Action()
	if !exact.Checked || d.searchMode.Selected != "精确" {
		t.Fatal("exact search selection is not synchronized")
	}
}

// Collapsing the parameters never changes the selected mode or clears inputs.
func TestOperationStripCollapsePreservesInputs(t *testing.T) {
	d := searchDesktop(t)
	d.openOperation(1)
	d.addresses.SetText("ns=2;s=A\nns=2;s=B")
	d.toggleOperationPanel()
	if d.operationPanel.Visible() {
		t.Fatal("parameter strip did not collapse")
	}
	d.openOperation(1)
	if !d.operationPanel.Visible() || d.addresses.Text != "ns=2;s=A\nns=2;s=B" {
		t.Fatal("operation input lost after collapse")
	}
	d.openOperation(0)
	if d.operationPages[1].Visible() {
		t.Fatal("inactive batch controls occupy the result workspace")
	}
}
