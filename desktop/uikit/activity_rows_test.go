package uikit

import (
	"bytes"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"image/color"
	"strings"
	"testing"
	"time"
)

func TestActivityHeaderKeepsMetadataAndClickWithinNarrowWidth(t *testing.T) {
	hits := 0
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(220), s.Padding(16, 0, 0, 16)).Children(func() {
			ActivityHeader("activity", "fixture-event", true).OnClick(func() { hits++ }).Children(func() {
				ActivityGutter(func() { ActivityStatus("fixture-active", s.Palette.Accent, true) })
				ActivityTitle("Event", s.Palette.Accent)
				ActivitySummary(strings.Repeat("description ", 20), "full description", s.Palette.Text)
				ActivityMetadata("12ms", FontSmall, s.Palette.Text)
			})
		})
	}, 260, 100)
	t.Cleanup(tt.Close)
	tt.Frame()
	row, ok := tt.Find("fixture-event")
	if !ok {
		t.Fatal("missing event")
	}
	meta, ok := tt.Find("12ms")
	if !ok || meta.X+meta.W > row.X+row.W+0.5 {
		t.Fatalf("metadata outside header: row=%v meta=%v", row, meta)
	}
	status, ok := tt.Find("fixture-active")
	if !ok || status.X >= row.X {
		t.Fatalf("status not in gutter: %v row=%v", status, row)
	}
	if err := tt.Click("fixture-event"); err != nil || hits != 1 {
		t.Fatalf("header click lost: %v %d", err, hits)
	}
}

func TestDiffRowKeepsBodyColumnAligned(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			DiffRow("+", "first code", "monospace", true, 8, 24, false)
			DiffRow("-", "second code", "monospace", true, 99, 24, false)
		})
	}, 320, 100)
	t.Cleanup(tt.Close)
	tt.Frame()
	a, aok := tt.Find("first code")
	b, bok := tt.Find("second code")
	if !aok || !bok || a.X != b.X || b.Y <= a.Y {
		t.Fatalf("diff body column misaligned: %v %v", a, b)
	}
}

func TestPulsingStatusDotFollowsLiveMotionPreference(t *testing.T) {
	tt := ui.NewTester(func() { PulsingStatusDot(s.Hex("#3366ff"), 12).Label("pulse") }, 100, 90)
	t.Cleanup(tt.Close)
	tt.Frame()
	bounds, ok := tt.Find("pulse")
	if !ok {
		t.Fatal("status mark not mounted")
	}
	center := bounds.Center()
	pixel := func() color.Color { return tt.Image().At(int(center.X), int(center.Y)) }
	tt.SetReduceMotion(true)
	tt.Frame()
	still := pixel()
	tt.Advance(300 * time.Millisecond)
	if pixel() != still {
		t.Fatal("status mark animated despite ReduceMotion")
	}
	tt.SetReduceMotion(false)
	tt.Frame()
	moving := pixel()
	tt.Advance(275 * time.Millisecond)
	if pixel() == moving {
		t.Fatal("status mark did not resume when ReduceMotion was disabled")
	}
}

func TestActivityHeaderPassiveDoesNotTakeKeyboardFocus(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ActivityHeader("passive", "Passive event", false).Children(func() { ActivityTitle("Read", s.Palette.Text) })
			ui.Button("Next")
		})
	}, 280, 100)
	t.Cleanup(tt.Close)
	tt.Frame()
	if a, ok := tt.AccessNamed("Passive event"); ok && (a.Focusable || a.Role == ui.RoleButton) {
		t.Fatalf("passive event exposed as actionable button: %+v", a)
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Next") {
		t.Fatal("passive event interrupted keyboard traversal")
	}
}

func TestDiffRowThemeChangeKeepsTextSelection(t *testing.T) {
	var c *ui.Context
	tt := ui.NewTester(func() {
		c = ui.Current()
		c.SetTheme(ui.LightTheme())
		DiffRow("+", "selected text", "monospace", true, 1, 24, false)
	}, 300, 120)
	t.Cleanup(tt.Close)
	tt.Frame()
	r, ok := tt.Find("selected text")
	if !ok {
		t.Fatal("missing diff line")
	}
	tt.Drag(ui.Point{X: r.X + 1, Y: r.Center().Y}, ui.Point{X: r.X + r.W - 1, Y: r.Center().Y})
	tt.Key(ui.Cmd, ui.KeyC)
	before := tt.Clipboard()
	if before == "" {
		t.Fatal("did not select diff text")
	}
	c.SetTheme(ui.DarkTheme())
	tt.Frame()
	tt.SetClipboard("")
	tt.Key(ui.Cmd, ui.KeyC)
	if tt.Clipboard() != before {
		t.Fatalf("selection lost across theme: %q -> %q", before, tt.Clipboard())
	}
}

// Fixed light/dark tokens must match the original exact diff colors, not
// the host's semantic status colors.
func TestDiffRowAdaptiveColors(t *testing.T) {
	for _, theme := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
		for _, variant := range []struct {
			name             string
			changed, removed bool
			light, dark      [2]s.Color
		}{
			{"context", false, false, [2]s.Color{s.Transparent, s.Hex("#3a3f45")}, [2]s.Color{s.Transparent, s.Hex("#d4d4d4")}},
			{"removed", true, true, [2]s.Color{s.RGBA(220, 38, 38, 0.09), s.Hex("#a33a3a")}, [2]s.Color{s.RGBA(232, 84, 84, 0.10), s.Hex("#f0b5b5")}},
			{"added", true, false, [2]s.Color{s.RGBA(22, 163, 74, 0.10), s.Hex("#14683c")}, [2]s.Color{s.RGBA(78, 200, 126, 0.10), s.Hex("#8fd4b4")}},
		} {
			fill, ink := diffColors(variant.changed, variant.removed)
			want := variant.light
			if theme.Dark {
				want = variant.dark
			}
			if got := [2]s.Color{theme.Resolve(fill), theme.Resolve(ink)}; got != want {
				t.Fatalf("%s dark=%t resolved %v, want %v", variant.name, theme.Dark, got, want)
			}
		}
	}
}

func TestActivityShineCompletionFinishesCurrentSweep(t *testing.T) {
	start := time.Now()
	end := start.Add(ActivityShineDelay + ActivityShineSweep/2)
	shine := (ActivityShine{Start: start}).Finish(end)
	if !shine.Active(end) || !shine.Active(end.Add(ActivityShineSweep/2-time.Millisecond)) {
		t.Fatal("completion stopped the current sweep early")
	}
	if shine.Active(end.Add(ActivityShineSweep/2 + time.Millisecond)) {
		t.Fatal("completion started or crossed into another sweep")
	}
	if shine.Start != start || shine.Until != start.Add(ActivityShineDelay+ActivityShineSweep) {
		t.Fatalf("sweep position reset after completion: %v", shine)
	}
	for _, elapsed := range []time.Duration{-time.Millisecond, ActivityShineSweep + time.Millisecond} {
		end := start.Add(ActivityShineDelay + elapsed)
		completed := (ActivityShine{Start: start}).Finish(end)
		if completed.Active(end) {
			t.Fatal("completion during delay or pause remained animated")
		}
	}
}

// Reduced motion stops immediately; completion lets the current sweep finish.
func TestActivityShineStopsWithMotionOrCompletion(t *testing.T) {
	var active *ui.Signal[bool]
	tt := ui.NewTester(func() {
		active = ui.NewSignal(true)
		start := ui.Current().Now()
		ui.Row().Children(func() {
			ui.DynamicOn(active.Get, func(on bool) {
				shine := ActivityShine{Start: start}
				if !on {
					shine = shine.Finish(ui.Current().Now())
				}
				ActivityLiveTitle("Executing tool", s.Palette.Accent, shine)
			})
		})
	}, 300, 60)
	t.Cleanup(tt.Close)
	pixels := func() []byte { return bytes.Clone(tt.Image().Pix) }
	tt.SetReduceMotion(true)
	tt.Frame()
	still := pixels()
	tt.Advance(700 * time.Millisecond)
	if !bytes.Equal(still, pixels()) {
		t.Fatal("reduced motion still animates text")
	}
	tt.SetReduceMotion(false)
	tt.Frame()
	moving := false
	for i := 0; i < 4; i++ {
		tt.Advance(420 * time.Millisecond)
		if !bytes.Equal(still, pixels()) {
			moving = true
			break
		}
	}
	if !moving {
		t.Fatal("running text never changed color")
	}
	active.Set(false)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if bytes.Equal(still, pixels()) {
		t.Fatal("completion cut the sweep off early")
	}
	tt.Advance(ActivityShineSweep)
	finished := pixels()
	tt.Advance(ActivityShineCycle - ActivityShineSweep)
	if !bytes.Equal(finished, pixels()) {
		t.Fatal("completed title continues animating")
	}
	if !bytes.Equal(still, finished) {
		t.Fatal("running text in reduced motion differs from the native static label")
	}
}
