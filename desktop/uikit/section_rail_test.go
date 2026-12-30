// SPDX-License-Identifier: GPL-3.0-only
package uikit

import (
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSectionRailLongHistory(t *testing.T) {
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}
	last := len(items) - 1
	current := ui.NewSignal(last)
	jumped, labels := -1, 0
	tt := ui.NewTester(func() {
		SectionRail(SectionRailOptions[int]{
			Key: "rail", Label: "questions", Items: func() []int { return items },
			Height: func() float32 { return 900 }, Center: func() float32 { return 450 },
			Current: current.Get, Text: func(i int) string { labels++; return strconv.Itoa(i) },
			Jump: func(i int) { jumped = i },
		})
	}, 400, 900)
	defer tt.Close()
	tt.Frame()
	tt.Advance(time.Second)
	rail, ok := tt.Find("questions")
	if !ok || labels >= len(items) {
		t.Fatalf("expected a virtualized rail, built %d labels", labels)
	}
	click := func(i int) {
		t.Helper()
		r, ok := tt.Find(strconv.Itoa(i))
		if !ok || !rail.Contains(r.Center()) {
			t.Fatalf("missing visible mark %d", i)
		}
		tt.ClickAt(r.Center())
		if jumped != i {
			t.Fatalf("clicked mark %d, jumped to %d", i, jumped)
		}
	}
	click(last)
	tt.Scroll(rail.Center(), 0, -10*sectionStep)
	tt.Advance(time.Second)
	click(last - 28)
	current.Set(0)
	tt.Frame()
	click(0)
}

func TestSectionRailReverseDuringGlide(t *testing.T) {
	items := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	current := ui.NewSignal(0)
	tt := ui.NewTester(func() {
		SectionRail(SectionRailOptions[int]{
			Key: "rail", Label: "questions", Items: func() []int { return items },
			Height: func() float32 { return 140 }, Center: func() float32 { return 70 },
			Current: current.Get, Text: strconv.Itoa,
		})
	}, 400, 140)
	defer tt.Close()
	tt.Frame()
	current.Set(10)
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	if !tt.Animating() {
		t.Fatal("expected a glide to the next block")
	}
	current.Set(3)
	tt.Frame()
	tt.Advance(time.Second)
	rail, ok := tt.Find("questions")
	mark, present := tt.Find("3")
	if !ok || !present || !rail.Contains(mark.Center()) {
		t.Fatalf("old glide carried the new active mark outside the rail: %v in %v", mark, rail)
	}
}

func TestSectionRailAppendGlides(t *testing.T) {
	// Six marks fit. Track the previously last button both while the rail
	// grows around its center and when the list has to scroll instead.
	for _, n := range []int{2, 6} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			items := []int{0, 1, 2, 3, 4, 5, 6, 7}
			count := ui.NewSignal(n)
			jumped := -1
			tt := ui.NewTester(func() {
				SectionRail(SectionRailOptions[int]{
					Key: "rail", Label: "questions", Items: func() []int { return items[:count.Get()] },
					Height: func() float32 { return 140 }, Center: func() float32 { return 70 },
					Current: func() int { return count.Get() - 1 }, Text: strconv.Itoa,
					Jump: func(i int) { jumped = i },
				})
			}, 400, 140)
			defer tt.Close()
			y := func() float32 {
				t.Helper()
				r, ok := tt.Find(strconv.Itoa(n - 1))
				if !ok {
					t.Fatal("lost the previous last prompt")
				}
				return r.Y
			}
			tt.Frame()
			tt.Advance(time.Second)
			start := y()
			count.Set(n + 1)
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			mid := y()
			tt.Advance(time.Second)
			end := y()
			if !(start > mid && mid > end) {
				t.Errorf("rail should glide upward: %v → %v → %v", start, mid, end)
			}
			if err := tt.Click(strconv.Itoa(n)); err != nil || jumped != n {
				t.Fatalf("new prompt unreachable: clicked %d, error %v", jumped, err)
			}
			tt.SetReduceMotion(true)
			count.Set(n + 2)
			tt.Frame()
			immediate := y()
			tt.Advance(time.Second)
			if immediate >= end || immediate != y() {
				t.Errorf("reduced motion should move immediately: %v → %v → %v", end, immediate, y())
			}
		})
	}
}

func TestSectionRailPreviewAnchoredOnHover(t *testing.T) {
	items := []int{0, 1, 2}
	tt := ui.NewTester(func() {
		SectionRail(SectionRailOptions[int]{
			Key: "rail", Label: "questions", Items: func() []int { return items },
			Height: func() float32 { return 400 }, Center: func() float32 { return 200 },
			Current: func() int { return 0 },
			Text: func(i int) string {
				if i == 1 {
					return "A longer prompt that wraps across several lines in the navigation preview to test the first appearance of a taller panel."
				}
				return strconv.Itoa(i)
			},
		})
	}, 600, 400)
	defer tt.Close()
	tt.Frame()
	check := func(name string) {
		t.Helper()
		mark, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatal("missing mark")
		}
		tt.MoveTo(mark.Bounds.Center())
		for range 2 {
			tip, ok := tt.AccessByRole(ui.RoleTooltip, "")
			if !ok || !tt.HasExactText(name) {
				t.Fatal("preview must open immediately with the hovered prompt")
			}
			if tip.Bounds.X+tip.Bounds.W > mark.Bounds.X || !mark.Bounds.Contains(ui.Point{X: mark.Bounds.Center().X, Y: tip.Bounds.Center().Y}) {
				t.Fatalf("preview is not centered beside its mark: %v, %v", tip.Bounds, mark.Bounds)
			}
			tt.Frame()
		}
	}
	check("0")
	check("A longer prompt that wraps across several lines in the navigation preview to test the first appearance of a taller panel.")
	tt.MoveTo(ui.Point{X: 10, Y: 10})
	if _, ok := tt.AccessByRole(ui.RoleTooltip, ""); ok {
		t.Fatal("preview remains after leaving the mark")
	}
}
