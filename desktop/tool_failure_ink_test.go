// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A failed step is routine feedback, not a page-level error banner. Verify
// actual painted pixels so the shared icon tone cannot leak into text again.
func TestToolFailureOnlyIconUsesDangerInk(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		t.Run(appearance, func(t *testing.T) {
			conv := &conversation{ID: "failed-edit", Workspace: t.TempDir()}
			a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
			a.prefs.Appearance = appearance
			const diagnostic = "oldText not found; check the file and retry"
			msg := map[string]any{"name": "edit", "toolCallId": "failed-edit", "status": "error",
				"purpose": "Apply the edit", "args": `{"files":[{"path":"main.go"}]}`,
				"result": map[string]any{"error": diagnostic, "ok": false}}
			conv.Messages = []map[string]any{msg}
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.DisableAnimations()
				c.SetTheme(a.theme())
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Background(s.Palette.Background)).Children(func() {
					a.toolCard(conv, 0, msg)
				})
			}, 720, 120)
			defer tt.Close()
			if !tt.HasText(diagnostic) || !tt.HasText("Apply the edit") {
				t.Fatalf("failure hid its explanation: %v", tt.Texts())
			}
			glyph, ok := tt.Find(locales.Text("折叠图标 ") + toolIconName("edit"))
			if !ok {
				t.Fatal("missing tool glyph")
			}
			img := tt.Image()
			danger := a.theme().Resolve(s.Palette.Danger)
			redIcon, redText := 0, 0
			for y := 0; y < img.Bounds().Dy(); y++ {
				for x := 0; x < img.Bounds().Dx(); x++ {
					c := img.RGBAAt(x, y)
					if c.R != danger.R || c.G != danger.G || c.B != danger.B {
						continue
					}
					if float32(x) >= glyph.X-1 && float32(x) <= glyph.X+glyph.W+1 && float32(y) >= glyph.Y-1 && float32(y) <= glyph.Y+glyph.H+1 {
						redIcon++
					} else {
						redText++
					}
				}
			}
			if redIcon < 5 || redText != 0 {
				t.Fatalf("red pixels: icon=%d, outside icon=%d", redIcon, redText)
			}
		})
	}
}
