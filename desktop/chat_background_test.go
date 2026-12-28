// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChatBackgroundAppearsAndClears(t *testing.T) {
	dir := t.TempDir()
	name := "background.test.png"
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{R: 255, A: 255}}, image.Point{}, draw.Src)
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	bitmap := loadChatBackground(dir, name)
	if bitmap == nil {
		t.Fatal("saved image did not load")
	}
	a := &desktop{ready: true, page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{{ID: "background", Workspace: t.TempDir()}}}
	a.prefs.RailExpanded = true
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.view()
	}, 1100, 650)
	defer tt.Close()
	// Blank space in the navigation, conversation and explorer must all reveal
	// the same workspace background; clearing it restores the original surfaces.
	points := []image.Point{{X: 70, Y: 440}, {X: 550, Y: 560}, {X: 1000, Y: 440}}
	before := tt.Image()
	initial := make([]color.RGBA, len(points))
	for i, point := range points {
		initial[i] = before.RGBAAt(point.X, point.Y)
	}
	a.chatBackground.Set(chatBackgroundView{name: name, bitmap: bitmap, opacity: .15})
	tt.Frame()
	for i, point := range points {
		if tt.Image().RGBAAt(point.X, point.Y) == initial[i] {
			t.Fatalf("workspace background hidden at %v", point)
		}
	}
	a.chatBackground.Set(chatBackgroundView{})
	tt.Frame()
	for i, point := range points {
		if tt.Image().RGBAAt(point.X, point.Y) != initial[i] {
			t.Fatalf("cleared background still visible at %v", point)
		}
	}

	// Changing pages must not remove the shared backdrop.
	a.page = "settings"
	a.publishRoute()
	tt.Frame()
	point := image.Point{X: 70, Y: 440}
	plain := tt.Image().RGBAAt(point.X, point.Y)
	a.chatBackground.Set(chatBackgroundView{name: name, bitmap: bitmap, opacity: .15})
	tt.Frame()
	if tt.Image().RGBAAt(point.X, point.Y) == plain {
		t.Fatal("settings page obscures the workspace background")
	}
}
