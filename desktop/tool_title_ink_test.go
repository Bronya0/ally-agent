// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
)

func TestToolTitleAndMetadataContrastAcrossPalettes(t *testing.T) {
	luminance := func(c s.Color) float64 {
		linear := func(v uint8) float64 {
			n := float64(v) / 255
			if n <= 0.04045 {
				return n / 12.92
			}
			return math.Pow((n+0.055)/1.055, 2.4)
		}
		return .2126*linear(c.R) + .7152*linear(c.G) + .0722*linear(c.B)
	}
	ratio := func(fg, bg s.Color) float64 {
		a, b := luminance(fg), luminance(bg)
		return (max(a, b) + .05) / (min(a, b) + .05)
	}
	for _, idx := range paletteChoices {
		for _, appearance := range []string{"light", "dark"} {
			a := &desktop{prefs: defaultPrefs()}
			a.prefs.Palette, a.prefs.Appearance = idx, appearance
			p := a.currentPalette()
			title, metadata := a.toolTitleInk(), a.secondaryInk()
			if title != p.accent || a.toolCallIconInk("edit", "success") != title {
				t.Errorf("palette=%d %s: tool name and icon must follow its accent", idx, appearance)
			}
			for _, name := range []string{"delete", "remote_delete_path"} {
				if a.toolNameInk(name) != s.Palette.Danger || a.toolCallIconInk(name, "success") != s.Palette.Danger {
					t.Errorf("%s must use the semantic destructive color", name)
				}
			}
			if a.toolNameInk("edit") != title || a.toolCallIconInk("edit", "error") != s.Palette.Danger {
				t.Fatal("non-destructive failure must color only the existing icon")
			}
			for _, bg := range []s.Color{p.bg, p.panel} {
				main, sub := ratio(title, bg), ratio(metadata, bg)
				destructive := ratio(a.theme().Resolve(a.toolNameInk("delete")), bg)
				if destructive < 4.5 {
					t.Errorf("palette=%d %s: destructive text contrast %.2f", idx, appearance, destructive)
				}
				if sub < 4.5 || main < 4.5 {
					t.Errorf("palette=%d %s title=%.2f metadata=%.2f", idx, appearance, main, sub)
				}
			}
		}
	}
}
