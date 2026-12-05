//go:build windows && fyne_windows_font_overlay

// This file overlays fyne.io/fyne/v2/theme/bundled-fonts.go for the Windows
// release build. WindowsTheme supplies the regular/bold UI fonts; these
// system resources keep Fyne's temporary default theme and monospace/symbol
// text usable without embedding the full Noto font family in the executable.
package theme

import (
	"os"
	"path/filepath"

	"fyne.io/fyne/v2"
)

func windowsSystemFont(names ...string) fyne.Resource {
	windowsDir := os.Getenv("WINDIR")
	if windowsDir == "" {
		windowsDir = `C:\Windows`
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(windowsDir, "Fonts", name))
		if err == nil && len(data) > 4 {
			return fyne.NewStaticResource(name, data)
		}
	}
	return nil
}

var (
	regular    = windowsSystemFont("segoeui.ttf", "arial.ttf")
	bold       = windowsSystemFont("segoeuib.ttf", "arialbd.ttf")
	italic     = regular
	bolditalic = bold
	monospace  = windowsSystemFont("consola.ttf", "cour.ttf", "segoeui.ttf")
	symbol     = windowsSystemFont("seguisym.ttf", "segoeui.ttf")
)
