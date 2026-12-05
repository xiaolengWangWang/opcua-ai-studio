package ui

import (
	"testing"

	"opcua-ai-studio/platform"
)

func TestThemeMenuPersistsSelection(t *testing.T) {
	d := searchDesktop(t)
	if len(d.menuThemes) != len(platform.ThemeOptions()) {
		t.Fatal("missing theme menu entries")
	}
	for _, option := range platform.ThemeOptions() {
		d.menuThemes[option.ID].Action()
		if d.themeID != option.ID {
			t.Fatalf("theme not selected: %s", option.ID)
		}
		for id, item := range d.menuThemes {
			if item.Checked != (id == option.ID) {
				t.Fatalf("wrong theme check state: %s", id)
			}
		}
	}
	if d.app.Preferences().String(platform.ThemePreference) != "graphite" {
		t.Fatal("theme selection not saved")
	}
	d.selectTheme("invalid")
	if d.themeID != platform.DefaultThemeID {
		t.Fatal("invalid theme should fall back to system")
	}
}

func TestOperationTabsExposeAllReadModes(t *testing.T) {
	d := searchDesktop(t)
	if len(d.operationPages) != 3 {
		t.Fatal("unexpected operation pages")
	}
	for i, name := range []string{"单点", "批量", "全量"} {
		d.openOperation(i)
		if d.operationMode.Selected != name || d.tabs.SelectedIndex() != 0 || !d.operationPanel.Visible() {
			t.Fatalf("operation mode %s not selected", name)
		}
		for j, page := range d.operationPages {
			if page.Visible() != (i == j) {
				t.Fatalf("unexpected visible operation page %d", j)
			}
		}
	}
}
