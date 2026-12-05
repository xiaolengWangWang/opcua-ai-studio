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

func TestCompactSidebarHasHighFrequencySections(t *testing.T) {
	d := searchDesktop(t)
	if len(d.sidebar.Items) != 3 {
		t.Fatal("unexpected sidebar items")
	}
	if !d.sidebar.Items[0].Open || !d.sidebar.Items[1].Open {
		t.Fatal("frequent point and polling sections should be open")
	}
}
