// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"image"
	"math"
	"testing"

	"ally-dev/desktop/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func luma(r, g, b uint8) float64 {
	return 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
}

// TestComposerHintShowsWhileEmpty checks the placeholder end to end: MyGo draws
// it, in the faint tone the theme gives it, and only while the buffer is empty.
// The framework paints a placeholder itself, so it has no text node to look up;
// the check reads the pixels inside the input instead.
// countInkNear counts the pixels of box painted in tone, give or take the
// antialiasing that softens glyph edges.
func countInkNear(img *image.RGBA, box ui.Rect, background, tone s.Color) int {
	bounds := img.Bounds()
	zoom := float64(bounds.Dx()) / 720
	target, behind := luma(tone.R, tone.G, tone.B), luma(background.R, background.G, background.B)
	n := 0
	for y := max(int(float64(box.Y+4)*zoom), bounds.Min.Y); y < min(int(float64(box.Y+box.H-4)*zoom), bounds.Max.Y); y++ {
		for x := max(int(float64(box.X+4)*zoom), bounds.Min.X); x < min(int(float64(box.X+box.W-4)*zoom), bounds.Max.X); x++ {
			c := img.RGBAAt(x, y)
			l := luma(c.R, c.G, c.B)
			if math.Abs(l-target) < 6 && math.Abs(l-behind) > 12 {
				n++
			}
		}
	}
	return n
}

// TestSecondaryInkKeepsPaletteTone pins the rule helpers depend on: an explicit
// ink wins over the per-appearance fallback, and that ink is the palette's own
// muted tone. Without it a leaf silently loses the preset's colour.
func TestSecondaryInkKeepsPaletteTone(t *testing.T) {
	a := &desktop{}
	a.prefs.Palette = paletteForest
	ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		if got, want := uikit.SecondaryInk([]s.Color{a.secondaryInk()}), a.secondaryInk(); got != want {
			t.Errorf("explicit ink resolved to %v, want the palette's %v", got, want)
		}
	}, 200, 60)
	if a.secondaryInk() != a.currentPalette().muted {
		t.Fatal("secondary ink drifted from the palette's muted")
	}
}
