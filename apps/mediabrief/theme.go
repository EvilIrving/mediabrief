package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Radii tuned for native macOS & desktop controls.
const (
	radiusCard    core.Points = 10
	radiusButton  core.Points = 8
	radiusControl core.Points = 7
	radiusPill    core.Points = 999
)

// MediaBriefTheme constructs the warm amber-copper Dark (default) and Light (paper) theme.
func MediaBriefTheme() *core.Theme {
	t := core.DefaultTheme()

	darkText := core.RGB(0xDDD5CB)
	lightText := core.RGB(0x2C2416)

	t.Dark = core.Palette{
		Background:     core.RGB(0x0D0B09),
		Surface:        core.RGB(0x171310),
		SurfaceHover:   darkText.Faded(0.08),
		SurfacePressed: darkText.Faded(0.14),
		Border:         darkText.Faded(0.12),
		Text:           darkText,
		TextMuted:      darkText.Faded(0.68),
		Accent:         core.RGB(0xC07830),
		AccentHover:    core.RGB(0xD08840),
		AccentPressed:  core.RGB(0xA46324),
		AccentText:     core.RGB(0xFFFFFF),
		Danger:         core.RGB(0xE07878),
		Warning:        core.RGB(0xE0A060),
		Success:        core.RGB(0x6AB87A),
		Selection:      core.RGBA(0xC07830, 0.24),
		Focus:          core.RGBA(0xC07830, 0.65),
		Scrollbar:      darkText.Faded(0.28),
		Colors: map[string]core.Color{
			// Standard NSGo ui roles
			"inset":       core.RGB(0x16120F),
			"raised":      core.RGB(0x231E1A),
			"field":       core.RGB(0x1B1714),
			"fieldBorder": darkText.Faded(0.14),
			"line":        darkText.Faded(0.09),
			"faint":       darkText.Faded(0.36),
			"accentFill":  core.RGB(0xC07830),
			"light":       darkText,
			"onLight":     core.RGB(0x0D0B09),
			"track":       darkText.Faded(0.24),
			"knob":        core.RGB(0xFFFFFF),
			"code":        core.RGB(0xE0A060),
			"info":        core.RGB(0xE0A060),
			"down":        core.RGB(0xE07878),
			// MediaBrief semantic tokens
			"surface2":    core.RGB(0x1C1814),
			"surface3":    core.RGB(0x25201B),
			"borderLight": darkText.Faded(0.16),
			"accentDim":   core.RGB(0x7A4C1E),
			"accentTint":  core.RGB(0x261B12),
			"accentText":  core.RGB(0xE0A060),
			"textDim":     darkText.Faded(0.48),
			"successTint": core.RGB(0x162419),
			"errorTint":   core.RGB(0x2A1717),
		},
	}

	t.Light = core.Palette{
		Background:     core.RGB(0xFAF8F5),
		Surface:        core.RGB(0xFFFFFF),
		SurfaceHover:   lightText.Faded(0.06),
		SurfacePressed: lightText.Faded(0.11),
		Border:         lightText.Faded(0.12),
		Text:           lightText,
		TextMuted:      core.RGB(0x6B5E4A),
		Accent:         core.RGB(0xB06820),
		AccentHover:    core.RGB(0x96581A),
		AccentPressed:  core.RGB(0x7E4814),
		AccentText:     core.RGB(0xFFFFFF),
		Danger:         core.RGB(0xC05050),
		Warning:        core.RGB(0xB06820),
		Success:        core.RGB(0x4A8A5A),
		Selection:      core.RGBA(0xB06820, 0.20),
		Focus:          core.RGBA(0xB06820, 0.55),
		Scrollbar:      lightText.Faded(0.28),
		Colors: map[string]core.Color{
			// Standard NSGo ui roles
			"inset":       core.RGB(0xF3EFE9),
			"raised":      core.RGB(0xFFFFFF),
			"field":       core.RGB(0xF6F3EE),
			"fieldBorder": lightText.Faded(0.15),
			"line":        lightText.Faded(0.09),
			"faint":       lightText.Faded(0.36),
			"accentFill":  core.RGB(0xB06820),
			"light":       lightText,
			"onLight":     core.RGB(0xFAF8F5),
			"track":       lightText.Faded(0.22),
			"knob":        core.RGB(0xFFFFFF),
			"code":        core.RGB(0x8B5E2A),
			"info":        core.RGB(0x8B5E2A),
			"down":        core.RGB(0xC05050),
			// MediaBrief semantic tokens
			"surface2":    core.RGB(0xF5F2ED),
			"surface3":    core.RGB(0xEDE8E0),
			"borderLight": lightText.Faded(0.16),
			"accentDim":   core.RGB(0xD9B38C),
			"accentTint":  core.RGB(0xF7EFE5),
			"accentText":  core.RGB(0x8B5E2A),
			"textDim":     core.RGB(0x9B8C76),
			"successTint": core.RGB(0xEAF4EC),
			"errorTint":   core.RGB(0xF9ECEC),
		},
	}

	return t
}

// ThemeTokens reads MediaBrief's reactive color tokens from the current scope palette.
// Calling any method inside a StyleFunc tracks palette/appearance changes automatically.
type ThemeTokens struct {
	cx *core.Scope
}

func themeOf(cx *core.Scope) ThemeTokens {
	return ThemeTokens{cx: cx}
}

func (t ThemeTokens) role(name string) core.Color {
	return t.cx.Palette().Colors[name]
}

func (t ThemeTokens) Bg() core.Color          { return t.cx.Palette().Background }
func (t ThemeTokens) Surface() core.Color        { return t.cx.Palette().Surface }
func (t ThemeTokens) SurfaceHover() core.Color   { return t.cx.Palette().SurfaceHover }
func (t ThemeTokens) SurfacePressed() core.Color { return t.cx.Palette().SurfacePressed }
func (t ThemeTokens) Surface2() core.Color       { return t.role("surface2") }
func (t ThemeTokens) Surface3() core.Color    { return t.role("surface3") }
func (t ThemeTokens) Border() core.Color      { return t.cx.Palette().Border }
func (t ThemeTokens) BorderLight() core.Color { return t.role("borderLight") }
func (t ThemeTokens) Accent() core.Color      { return t.cx.Palette().Accent }
func (t ThemeTokens) AccentHover() core.Color { return t.cx.Palette().AccentHover }
func (t ThemeTokens) AccentDim() core.Color   { return t.role("accentDim") }
func (t ThemeTokens) AccentTint() core.Color  { return t.role("accentTint") }
func (t ThemeTokens) AccentText() core.Color  { return t.role("accentText") }
func (t ThemeTokens) OnAccent() core.Color    { return t.cx.Palette().AccentText }
func (t ThemeTokens) Text() core.Color        { return t.cx.Palette().Text }
func (t ThemeTokens) TextMuted() core.Color   { return t.cx.Palette().TextMuted }
func (t ThemeTokens) TextDim() core.Color     { return t.role("textDim") }
func (t ThemeTokens) Success() core.Color     { return t.cx.Palette().Success }
func (t ThemeTokens) SuccessTint() core.Color { return t.role("successTint") }
func (t ThemeTokens) Error() core.Color       { return t.cx.Palette().Danger }
func (t ThemeTokens) ErrorTint() core.Color   { return t.role("errorTint") }

// monoText builds an ASCII monospace text node (timestamps, tool names, filenames, URLs).
// Never apply monospace to CJK prose.
func monoText(content string, size core.Points, weight core.FontWeight, colorFn func() core.Color) core.Text {
	return core.Text{
		Content: content,
		Style: core.Style{
			FontFamily: ui.Mono,
			FontSize:   size,
			FontWeight: weight,
		},
		StyleFunc: func() core.Style {
			return core.Style{Color: colorFn()}
		},
	}
}

// bodyText builds proportional UI/CJK text with reactive color.
func bodyText(content string, size core.Points, weight core.FontWeight, colorFn func() core.Color) core.Text {
	return core.Text{
		Content: content,
		Style: core.Style{
			FontSize:   size,
			FontWeight: weight,
		},
		StyleFunc: func() core.Style {
			return core.Style{Color: colorFn()}
		},
	}
}

func themeAppearance(name string) core.Appearance {
	switch name {
	case "light":
		return core.AppearanceLight
	case "dark":
		return core.AppearanceDark
	default:
		return core.AppearanceSystem
	}
}
