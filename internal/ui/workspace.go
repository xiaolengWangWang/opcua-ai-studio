package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"image/color"
	"opcua-ai-studio/internal/service"
)

func fixedWidth(w float32, obj fyne.CanvasObject) fyne.CanvasObject {
	return container.NewGridWrap(fyne.NewSize(w, obj.MinSize().Height), obj)
}

func sectionTitle(text string) *widget.Label {
	return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}

func workspaceHint(text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = widget.LowImportance
	return l
}

// A single shared filter drives table, tree, cards, trends and exports.
// Quality is the server status, not whether decoding or execution succeeded.
var qualityFilters = []string{"全部", "GOOD", "BAD", "UNCERTAIN", "UNKNOWN"}

func (d *Desktop) qualityStrip() fyne.CanvasObject {
	d.qualityTiles = make(map[string]*widget.Button, len(qualityFilters))
	objects := make([]fyne.CanvasObject, 0, len(qualityFilters))
	for _, q := range qualityFilters {
		filter := q
		b := widget.NewButton(q+" 0", func() { d.resultFilter.SetSelected(filter) })
		d.qualityTiles[q] = b
		objects = append(objects, b)
	}
	d.updateQualityStrip(nil, 0)
	return container.NewGridWithColumns(len(objects), objects...)
}

func (d *Desktop) updateQualityStrip(counts map[string]int, total int) {
	d.qualityCounts = make(map[string]int, len(qualityFilters))
	for _, q := range qualityFilters {
		n := counts[q]
		if q == "全部" {
			n = total
		}
		d.qualityCounts[q] = n
		b := d.qualityTiles[q]
		if b == nil {
			continue
		}
		importance := widget.MediumImportance
		if d.resultFilter.Selected == q {
			importance = widget.HighImportance
		}
		label := fmt.Sprintf("%s %d", q, n)
		if b.Text != label || b.Importance != importance {
			b.Text, b.Importance = label, importance
			b.Refresh()
		}
	}
}

var operationModes = []string{"单点", "批量"}

func (d *Desktop) setOperation(index int) {
	if index < 0 || index >= len(d.operationPages) {
		return
	}
	for i, page := range d.operationPages {
		if i == index {
			page.Show()
		} else {
			page.Hide()
		}
	}
	d.operationPanel.Show()
	d.operationPanel.Refresh()
	d.foldBtn.SetText("收起参数")
	d.updateMenu()
}

func (d *Desktop) openOperation(index int) {
	if index < 0 || index >= len(operationModes) {
		return
	}
	d.tabs.SelectIndex(0)
	d.operationMode.SetSelected(operationModes[index])
	d.setOperation(index)
}

func (d *Desktop) toggleOperationPanel() {
	if d.operationPanel.Visible() {
		d.operationPanel.Hide()
		d.foldBtn.SetText("展开参数")
	} else {
		d.operationPanel.Show()
		d.foldBtn.SetText("收起参数")
	}
	d.operationPanel.Refresh()
	d.updateMenu()
}

func (d *Desktop) showFullReadDialog() {
	if d.fullReadDialog != nil {
		d.fullReadDialog.Show()
	}
}

func (d *Desktop) showSingleDetails() {
	if d.singleResult.Text == "" {
		dialog.ShowInformation("单点诊断", "请先读取或选择一个点位。", d.win)
		return
	}
	label := widget.NewLabel(d.singleResult.Text)
	label.Selectable = true
	label.Wrapping = fyne.TextWrapWord
	box := dialog.NewCustom("单点完整诊断", "关闭", container.NewVScroll(label), d.win)
	box.Resize(fyne.NewSize(660, 400))
	box.Show()
}

// Status is global, including when the user opens the diagnostic pages.
// The displayed session address is never derived from editable input fields.
func (d *Desktop) statusBar() fyne.CanvasObject {
	slot := canvas.NewRectangle(color.Transparent)
	slot.SetMinSize(fyne.NewSize(18, 18))
	busy := container.NewStack(slot, d.activity)
	d.status.Truncation = fyne.TextTruncateOff
	left := container.NewHBox(d.status, d.pollStatus, busy)
	right := d.recordStatus
	line := container.NewBorder(nil, nil, left, right, d.activeEndpoint)
	return container.NewVBox(widget.NewSeparator(), line, d.refBox)
}

func (d *Desktop) refreshWorkspaceStatus(s service.Snapshot) {
	target := "未建立会话"
	if s.Target != "" && (s.State == "connected" || s.State == "reconnecting" || s.State == "connecting") {
		target = strings.TrimSpace(s.Target)
	}
	d.activeEndpoint.SetText(target)
	readState := "读取：待机"
	if s.State == "connected" && s.AutoRefresh {
		readState = "读取：自动刷新"
	} else if s.State == "connected" && s.Polling {
		readState = "读取：轮询中"
	}
	d.pollStatus.SetText(readState)
	record, importance := "记录：未配置", widget.LowImportance
	if s.RecordDir != "" {
		record = "记录：已配置"
	}
	if s.RecordError != "" || s.Dropped > 0 {
		record = "记录：异常"
		importance = widget.DangerImportance
	}
	d.recordStatus.Importance = importance
	d.recordStatus.SetText(record)
	d.recordStatus.Refresh()
}
