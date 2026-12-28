// SPDX-License-Identifier: GPL-3.0-only
package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDialogFadeLifecycle(t *testing.T) {
	open := ui.NewSignal(false)
	clicks := 0
	tt := ui.NewTester(func() {
		Dialog(open, 320, func(panel ui.Element) {
			ui.Button("Apply").OnClick(func() { clicks++ })
		})
	}, 520, 320)
	defer tt.Close()
	tt.Frame()
	// MyGo keeps opacity transitions under reduced motion, but the dialog
	// must be at its final position and respond immediately in both modes.
	for _, reduced := range []bool{false, true} {
		tt.SetReduceMotion(reduced)
		open.Set(true)
		tt.Frame()
		button, ok := tt.Find("Apply")
		if !ok {
			t.Fatalf("button missing on open (reduced=%v)", reduced)
		}
		tt.Advance(OverlayDuration / 2)
		if !tt.Animating() {
			t.Fatalf("dialog opened without fading in (reduced=%v)", reduced)
		}
		tt.Advance(OverlayDuration)
		if settled, ok := tt.Find("Apply"); !ok || button != settled || tt.Animating() {
			t.Fatalf("dialog moved or failed to settle (reduced=%v)", reduced)
		}
		before := clicks
		tt.ClickAt(button.Center())
		if clicks != before+1 {
			t.Fatal("open dialog did not receive the click")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		tt.Advance(OverlayDuration / 2)
		if open.Peek() || !tt.Animating() {
			t.Fatalf("Escape should dismiss immediately while fading out (reduced=%v)", reduced)
		}
		tt.ClickAt(button.Center())
		tt.Advance(OverlayDuration)
		if _, visible := tt.Find("Apply"); visible || clicks != before+1 || tt.Animating() {
			t.Fatalf("closed dialog remained active (reduced=%v)", reduced)
		}
	}
}
