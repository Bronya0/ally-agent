package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

// The hover fade now runs as a pose, painted in frames that only repaint: it
// has to interpolate all the same, settle at its target, and settle at once
// when the desktop asks for less motion.
func TestRevealClosingContentIsInertAndReleased(t *testing.T) {
	open := ui.NewSignal(true)
	clicks, builds := 0, 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

			Reveal(open, func() {
				builds++
				ui.Button("inner").Key("inner").OnClick(func() { clicks++ })
			})
		})
	}, 240, 160)
	if err := tt.Click("inner"); err != nil {
		t.Fatal(err)
	}
	r, _ := tt.Find("inner")
	open.Set(false)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "inner"); ok {
		t.Fatal("closing content remains accessible")
	}
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	if clicks != 1 {
		t.Fatal("closing content accepted a click")
	}
	tt.Advance(300 * time.Millisecond)
	settledBuilds := builds
	tt.Frame()
	if builds != settledBuilds {
		t.Fatal("collapsed content was rebuilt")
	}
	open.Set(true)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if err := tt.Click("inner"); err != nil || clicks != 2 {
		t.Fatalf("reopened content did not respond: clicks=%d err=%v", clicks, err)
	}
}

func TestFadeRevealRapidToggleStillReleasesContent(t *testing.T) {
	open := ui.NewSignal(true)
	mounted := 0
	tt := chineseTester(func() {
		FadeReveal(open, func() {
			mounted++
			ui.OnCleanup(func() { mounted-- })
			ui.Box().Style(s.Width(40), s.Height(40))
		})
	}, 80, 80)
	t.Cleanup(tt.Close)
	if mounted != 1 {
		t.Fatalf("expected one mount, got %d", mounted)
	}
	open.Set(false)
	tt.Advance(50 * time.Millisecond)
	open.Set(true)
	tt.Advance(50 * time.Millisecond)
	open.Set(false)
	tt.Advance(300 * time.Millisecond)
	if mounted != 0 {
		t.Fatalf("closed content retained %d mounts", mounted)
	}
}

// A disclosure in the transcript shows and hides in one frame: the list
// measures the row once at mount, so a panel that grew after that kept its old
// slot and was clipped.
func TestRevealStillTakesItsHeightAtOnce(t *testing.T) {
	open := ui.NewSignal(false)
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RevealStill(open, func() {
				ui.Button("inner").Style(s.Height(60))
			})
			ui.Text("below")
		})
	}, 240, 160)
	defer tt.Close()
	if r, _ := tt.Find("below"); r.Y != 0 {
		t.Fatalf("closed panel took space: below at %v", r.Y)
	}
	open.Set(true)
	tt.Frame()
	if r, _ := tt.Find("below"); r.Y != 60 {
		t.Fatalf("the opened panel did not take its height in that frame: below at %v", r.Y)
	}
	if err := tt.Click("inner"); err != nil {
		t.Fatal(err)
	}
	open.Set(false)
	tt.Frame()
	if r, _ := tt.Find("below"); r.Y != 0 {
		t.Fatalf("the closed panel kept its height: below at %v", r.Y)
	}
}
