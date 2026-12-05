//go:build windows

package platform

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
)

type windowsTheme struct {
	fyne.Theme
	regular, bold fyne.Resource
}

func (t windowsTheme) Font(style fyne.TextStyle) fyne.Resource {
	if style.Monospace || style.Symbol {
		return t.Theme.Font(style)
	}
	if style.Bold && t.bold != nil {
		return t.bold
	}
	return t.regular
}

// Size is inherited from the common Studio theme, keeping font metrics
// consistent across Windows and all other desktop platforms.
// ConfigureApp 从 Windows 自带的微软雅黑字体集合中选取 Microsoft YaHei UI 字体。
func ConfigureApp(app fyne.App) {
	fontDir := filepath.Join(os.Getenv("WINDIR"), "Fonts")
	regular, err := yaheiResource(filepath.Join(fontDir, "msyh.ttc"))
	if err != nil {
		regular, err = yaheiResource(filepath.Join(fontDir, "segoeui.ttf"))
	}
	if err != nil {
		log.Printf("startup font regular: %v", err)
		app.Settings().SetTheme(NewTheme(theme.DefaultTheme()))
		return
	}
	bold, err := yaheiResource(filepath.Join(fontDir, "msyhbd.ttc"))
	if err != nil {
		bold, err = yaheiResource(filepath.Join(fontDir, "segoeuib.ttf"))
	}
	if err != nil {
		log.Printf("startup font bold: %v", err)
	}
	app.Settings().SetTheme(windowsTheme{Theme: NewTheme(theme.DefaultTheme()), regular: regular, bold: bold})
	log.Printf("startup font: Microsoft YaHei UI")
}

func yaheiResource(path string) (fyne.Resource, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 4 {
		return nil, fmt.Errorf("invalid font %s", path)
	}
	if string(data[:4]) != "ttcf" {
		return fyne.NewStaticResource(filepath.Base(path), data), nil
	}
	loaders, err := ot.NewLoaders(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var selected *ot.Loader
	for _, ld := range loaders {
		meta, _ := font.Describe(ld, nil)
		if strings.Contains(strings.ToLower(meta.Family), "yahei ui") {
			selected = ld
			break
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("Microsoft YaHei UI face not found in %s", path)
	}
	standalone, err := standaloneFont(selected)
	if err != nil {
		return nil, err
	}
	return fyne.NewStaticResource(filepath.Base(path)+".ttf", standalone), nil
}
