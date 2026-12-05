package platform

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// palette is the Studio color scheme: an industrial blue on cool grey, with
// white panels in light mode and graphite panels in dark mode.
type palette map[fyne.ThemeColorName]color.Color

func rgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

func alpha(c color.NRGBA, a uint8) color.NRGBA { c.A = a; return c }

var (
	lightPrimary = rgb(0x1565c0)
	darkPrimary  = rgb(0x4c9aff)
	lightColors  = palette{
		theme.ColorNamePrimary:             lightPrimary,
		theme.ColorNameForegroundOnPrimary: rgb(0xffffff),
		theme.ColorNameBackground:          rgb(0xf3f5f8),
		theme.ColorNameOverlayBackground:   rgb(0xffffff),
		theme.ColorNameMenuBackground:      rgb(0xffffff),
		theme.ColorNameHeaderBackground:    rgb(0xe6ecf4),
		theme.ColorNameInputBackground:     rgb(0xffffff),
		theme.ColorNameInputBorder:         rgb(0xc5cdd8),
		theme.ColorNameButton:              rgb(0xe3e8ef),
		theme.ColorNameDisabledButton:      rgb(0xedf0f4),
		theme.ColorNameForeground:          rgb(0x1c2530),
		theme.ColorNamePlaceHolder:         rgb(0x5d6878),
		theme.ColorNameDisabled:            rgb(0x4f5b6a), // hints and disabled fields: Fyne's light grey was hard to read
		theme.ColorNameSeparator:           rgb(0xd6dce4),
		theme.ColorNameHover:               alpha(lightPrimary, 0x1a),
		theme.ColorNamePressed:             alpha(lightPrimary, 0x4d),
		theme.ColorNameSelection:           alpha(lightPrimary, 0x40),
		theme.ColorNameFocus:               alpha(lightPrimary, 0xcc),
		// Fyne's default green and orange fall below 2:1 on a light background.
		theme.ColorNameSuccess: rgb(0x2e7d32),
		theme.ColorNameWarning: rgb(0xb45309),
		theme.ColorNameError:   rgb(0xc62828),
	}
	darkColors = palette{
		theme.ColorNamePrimary:             darkPrimary,
		theme.ColorNameForegroundOnPrimary: rgb(0x0b1220),
		theme.ColorNameBackground:          rgb(0x161b22),
		theme.ColorNameOverlayBackground:   rgb(0x1e252e),
		theme.ColorNameMenuBackground:      rgb(0x1e252e),
		theme.ColorNameHeaderBackground:    rgb(0x212932),
		theme.ColorNameInputBackground:     rgb(0x0f141a),
		theme.ColorNameInputBorder:         rgb(0x3a4350),
		theme.ColorNameButton:              rgb(0x262d36),
		theme.ColorNameDisabledButton:      rgb(0x1f252c),
		theme.ColorNameForeground:          rgb(0xe6edf3),
		theme.ColorNamePlaceHolder:         rgb(0x9aa5b4),
		theme.ColorNameDisabled:            rgb(0xaab4c2),
		theme.ColorNameSeparator:           rgb(0x2d3540),
		theme.ColorNameHover:               alpha(darkPrimary, 0x26),
		theme.ColorNamePressed:             alpha(darkPrimary, 0x4d),
		theme.ColorNameSelection:           alpha(darkPrimary, 0x59),
		theme.ColorNameFocus:               alpha(darkPrimary, 0xcc),
	}
)

// studioTheme applies the palette over another theme, which keeps fonts,
// icons and sizes.
type studioTheme struct {
	fyne.Theme
	name string
}

// NewTheme returns the Studio color scheme over base.
func NewTheme(base fyne.Theme) fyne.Theme { return NamedTheme(base, DefaultThemeID) }

func (t studioTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	colors := lightColors
	if variant == theme.VariantDark {
		colors = darkColors
	}
	if p, ok := softPalettes[t.name]; ok {
		colors, variant = p.colors, p.variant
	}
	if c, ok := colors[name]; ok {
		return c
	}
	return t.Theme.Color(name, variant)
}

const DefaultThemeID = "system"
const ThemePreference = "studio-theme"

type ThemeOption struct {
	ID, Label string
}

func ThemeOptions() []ThemeOption {
	return []ThemeOption{
		{"system", "工业蓝 · 跟随系统"},
		{"mist", "雾霭蓝"},
		{"sage", "鼠尾草绿"},
		{"sand", "暖砂米色"},
		{"lavender", "淡雅薰衣草"},
		{"graphite", "柔夜石墨"},
	}
}

func NormalizeThemeID(id string) string {
	if _, ok := softPalettes[id]; ok {
		return id
	}
	return DefaultThemeID
}

// NamedTheme preserves the host font, icon and size configuration. Unwrap
// prior Studio overrides instead of accumulating a wrapper per selection.
func NamedTheme(base fyne.Theme, id string) fyne.Theme {
	if old, ok := base.(studioTheme); ok {
		base = old.Theme
	}
	return studioTheme{Theme: base, name: NormalizeThemeID(id)}
}

type namedPalette struct {
	colors palette
	variant fyne.ThemeVariant
}

func softPalette(dark bool, bg, surface, header, input, border, button, foreground, secondary, primary, onPrimary uint32) namedPalette {
	base, variant := lightColors, theme.VariantLight
	if dark {
		base, variant = darkColors, theme.VariantDark
	}
	p := make(palette, len(base))
	for k, v := range base {
		p[k] = v
	}
	accent := rgb(primary)
	p[theme.ColorNamePrimary] = accent
	p[theme.ColorNameForegroundOnPrimary] = rgb(onPrimary)
	p[theme.ColorNameBackground] = rgb(bg)
	p[theme.ColorNameOverlayBackground] = rgb(surface)
	p[theme.ColorNameMenuBackground] = rgb(surface)
	p[theme.ColorNameHeaderBackground] = rgb(header)
	p[theme.ColorNameInputBackground] = rgb(input)
	p[theme.ColorNameInputBorder] = rgb(border)
	p[theme.ColorNameButton] = rgb(button)
	p[theme.ColorNameDisabledButton] = rgb(header)
	p[theme.ColorNameForeground] = rgb(foreground)
	p[theme.ColorNamePlaceHolder] = rgb(secondary)
	p[theme.ColorNameDisabled] = rgb(secondary)
	p[theme.ColorNameSeparator] = rgb(border)
	p[theme.ColorNameHover] = alpha(accent, 0x1a)
	p[theme.ColorNamePressed] = alpha(accent, 0x40)
	p[theme.ColorNameSelection] = alpha(accent, 0x40)
	p[theme.ColorNameFocus] = alpha(accent, 0xcc)
	// Preserve protocol semantics, with sufficient text contrast on both surfaces.
	if dark {
		p[theme.ColorNameSuccess] = rgb(0x9ad9af)
		p[theme.ColorNameWarning] = rgb(0xf4ca85)
		p[theme.ColorNameError] = rgb(0xffb0aa)
	} else {
		p[theme.ColorNameSuccess] = rgb(0x25643e)
		p[theme.ColorNameWarning] = rgb(0x8b4c0b)
		p[theme.ColorNameError] = rgb(0xa72d36)
	}
	return namedPalette{p, variant}
}

var softPalettes = map[string]namedPalette{
	"mist": softPalette(false, 0xedf3f7, 0xfafdff, 0xdce8f1, 0xffffff, 0xb9cbd8, 0xdce8f1, 0x263a49, 0x4d6070, 0x426b8c, 0xffffff),
	"sage": softPalette(false, 0xeef3ee, 0xfbfdf9, 0xdce8dc, 0xffffff, 0xbacbbd, 0xdce8dc, 0x293d31, 0x4d6454, 0x416a55, 0xffffff),
	"sand": softPalette(false, 0xf6f1e9, 0xfffdf8, 0xece0d0, 0xffffff, 0xd0bfa9, 0xece0d0, 0x44382c, 0x68594a, 0x825f3d, 0xffffff),
	"lavender": softPalette(false, 0xf3eff7, 0xfdfbff, 0xe8dff1, 0xffffff, 0xc9bad8, 0xe8dff1, 0x3c304b, 0x645672, 0x715889, 0xffffff),
	"graphite": softPalette(true, 0x20262d, 0x2b333d, 0x36424d, 0x1b222a, 0x566575, 0x36424d, 0xe5ecf2, 0xb7c4d1, 0xa2c1dc, 0x20262d),
}

// Size keeps all Studio palettes at the same compact desktop density.
// Font sizes are logical pixels; Fyne still honors OS display scaling.
func (t studioTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNamePadding:
		return 3
	case theme.SizeNameInnerPadding:
		return 4
	case theme.SizeNameText:
		return 12
	case theme.SizeNameHeadingText:
		return 16
	case theme.SizeNameSubHeadingText:
		return 13
	case theme.SizeNameCaptionText:
		return 10
	case theme.SizeNameInlineIcon:
		return 14
	}
	return t.Theme.Size(name)
}
