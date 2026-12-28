package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ThemeID identifies a built-in palette independently of display language.
type ThemeID string

const (
	ThemeNative ThemeID = "native"
	ThemeBlue   ThemeID = "blue"
	ThemeAmber  ThemeID = "amber"
	ThemeForest ThemeID = "forest"
	ThemeViolet ThemeID = "violet"
	ThemeTeal   ThemeID = "teal"
	ThemeRose   ThemeID = "rose"
	ThemeIndigo ThemeID = "indigo"
	ThemeKhaki  ThemeID = "khaki"
	ThemeCodex  ThemeID = "codex"
)

// ThemeChoice describes a built-in palette. Name is the Chinese source label;
// applications may localize it in their own catalog.
type ThemeChoice struct {
	ID   ThemeID
	Name string
}

// ThemeColors are the shared colors of a built-in appearance. Secondary is
// for supporting text; Placeholder is reserved for input placeholders.
type ThemeColors struct {
	Background, Surface, Hover, Border, Text, Secondary, Placeholder, Accent, AccentText s.Color
}

type builtinTheme struct {
	ThemeChoice
	lightAccent, darkAccent s.Color
}

var builtinThemes = [...]builtinTheme{
	{ThemeChoice{ThemeNative, "原生"}, s.Hex("#536d87"), s.Hex("#a8bdd2")},
	{ThemeChoice{ThemeBlue, "蓝色"}, s.Hex("#365dcc"), s.Hex("#8da5df")},
	{ThemeChoice{ThemeAmber, "琥珀"}, s.Hex("#9b6218"), s.Hex("#e0a458")},
	{ThemeChoice{ThemeForest, "森林"}, s.Hex("#247649"), s.Hex("#6fbf8f")},
	{ThemeChoice{ThemeViolet, "紫罗兰"}, s.Hex("#7850b8"), s.Hex("#a68bea")},
	{ThemeChoice{ThemeTeal, "青瓷"}, s.Hex("#176e69"), s.Hex("#72bbb5")},
	{ThemeChoice{ThemeRose, "玫瑰"}, s.Hex("#a24753"), s.Hex("#d69a9f")},
	{ThemeChoice{ThemeIndigo, "靛蓝"}, s.Hex("#5557a0"), s.Hex("#a8a9e0")},
	{ThemeChoice{ThemeKhaki, "暖灰卡其"}, s.Hex("#80643e"), s.Hex("#c2a276")},
	{ThemeChoice{ThemeCodex, "柔彩"}, s.Hex("#365dcc"), s.Hex("#8da5df")},
}

var builtinLightColors = ThemeColors{s.Hex("#f8f9fb"), s.Hex("#ffffff"), s.Hex("#eff2f6"), s.Hex("#dfe3ea"), s.Hex("#232934"), s.Hex("#596374"), s.Hex("#697381"), s.Color{}, s.Hex("#ffffff")}
var builtinDarkColors = ThemeColors{s.Hex("#191a1c"), s.Hex("#212225"), s.Hex("#2b2d31"), s.Hex("#323439"), s.Hex("#dedfe3"), s.Hex("#a1a5af"), s.Hex("#8f949f"), s.Color{}, s.Hex("#15171d")}
var khakiLightColors = ThemeColors{s.Hex("#f5f2ec"), s.Hex("#fffdfa"), s.Hex("#eee9e0"), s.Hex("#ded7ca"), s.Hex("#302d28"), s.Hex("#6e675d"), s.Hex("#756d61"), s.Color{}, s.Hex("#ffffff")}
var khakiDarkColors = ThemeColors{s.Hex("#1c1a17"), s.Hex("#26231f"), s.Hex("#302c26"), s.Hex("#474137"), s.Hex("#e8e2d8"), s.Hex("#ada497"), s.Hex("#9a9286"), s.Color{}, s.Hex("#211d18")}

var codexDarkColors = ThemeColors{s.Hex("#171717"), s.Hex("#1d1d1d"), s.Hex("#292929"), s.Hex("#414141"), s.Hex("#cccccc"), s.Hex("#999999"), s.Hex("#929292"), s.Color{}, s.Hex("#171717")}

// BuiltinThemes returns the available themes in display order as a new slice.
func BuiltinThemes() []ThemeChoice {
	choices := make([]ThemeChoice, len(builtinThemes))
	for i, t := range builtinThemes {
		choices[i] = t.ThemeChoice
	}
	return choices
}

// BuiltinThemeColors returns colors for a theme, falling back to blue for an
// unknown ID. The returned value is independent of subsequent calls.
func BuiltinThemeColors(id ThemeID, dark bool) ThemeColors {
	var colors ThemeColors
	if dark {
		colors = builtinDarkColors
	} else {
		colors = builtinLightColors
	}
	chosen := builtinThemes[1]
	for _, t := range builtinThemes {
		if t.ID == id {
			chosen = t
			break
		}
	}
	if chosen.ID == ThemeKhaki {
		if dark {
			colors = khakiDarkColors
		} else {
			colors = khakiLightColors
		}
	}
	if chosen.ID == ThemeCodex && dark {
		colors = codexDarkColors
	}
	if dark {
		colors.Accent = chosen.darkAccent
	} else {
		colors.Accent = chosen.lightAccent
	}
	return colors
}

// BuiltinTheme creates a fresh MyGo theme for a built-in palette. Callers may
// customize the returned theme without changing other windows or future calls.
func BuiltinTheme(id ThemeID, dark bool) *ui.Theme {
	var t *ui.Theme
	if dark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	c := BuiltinThemeColors(id, dark)
	t = t.WithAccent(c.Accent)
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = c.Background, c.Surface, c.Hover, c.Hover
	t.Border, t.Text, t.TextMuted, t.AccentText = c.Border, c.Text, c.Placeholder, c.AccentText
	ApplyMenuHighlight(t)
	return t
}

// ApplyMenuHighlight gives drawn menus the same neutral highlight as UIKit
// options. Call after assigning the theme's surface and text colors.
func ApplyMenuHighlight(t *ui.Theme) {
	t.MenuHighlight, t.MenuHighlightText = t.SurfaceHover, t.Text
}
