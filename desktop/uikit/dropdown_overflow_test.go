package uikit

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDropdownLongOptionsStayInPopupAndScroll(t *testing.T) {
	options := make([]string, 26)
	for i := range options {
		options[i] = fmt.Sprintf("fixture-item-%02d", i)
	}
	for _, kind := range []string{"combobox", "select"} {
		for _, above := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/above=%t", kind, above), func(t *testing.T) {
				value := ""
				tt := chineseTester(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
						if above {
							ui.Box().Style(s.Height(366), s.NoShrink(true))
						}
						switch kind {
						case "combobox":
							ComboboxField(value, options, "fixture-dropdown", "", func(v string) { value = v }).Style(s.Width(260))
						case "select":
							Select(&value, options).Label("fixture-dropdown").Style(s.Width(260))
						}
					})
				}, 500, 440)
				t.Cleanup(tt.Close)
				if err := tt.Click("fixture-dropdown"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(OverlayDuration + time.Millisecond)
				list, ok := tt.AccessByRole(ui.RoleList, "")
				if !ok || list.Bounds.H <= 0 || list.Bounds.H > 321 {
					t.Fatalf("bad popup bounds: %+v, present=%t", list, ok)
				}
				anchor, ok := tt.AccessNamed("fixture-dropdown")
				if !ok || (above && list.Bounds.Y >= anchor.Bounds.Y) || (!above && list.Bounds.Y <= anchor.Bounds.Y) {
					t.Fatalf("popup opened wrong way: popup=%+v anchor=%+v", list.Bounds, anchor.Bounds)
				}
				for _, option := range options {
					a, ok := tt.AccessNamed(option)
					if !ok {
						t.Fatalf("option %q missing from accessibility tree", option)
					}
					if a.Bounds.W > 0 && a.Bounds.H > 0 &&
						(a.Bounds.Y < list.Bounds.Y-1 || a.Bounds.Y+a.Bounds.H > list.Bounds.Y+list.Bounds.H+1) {
						t.Errorf("option escaped popup: %q bounds=%+v popup=%+v", option, a.Bounds, list.Bounds)
					}
				}
				// This item would have drawn on top of the surrounding form without clipping.
				if err := tt.Click(options[9]); err == nil {
					t.Fatal("off-panel option was clickable")
				}
				tail := options[len(options)-1]
				last, ok := tt.AccessNamed(tail)
				if !ok || !last.Offscreen {
					t.Errorf("last option should be offscreen before scroll: %+v", last)
				}
				tt.Scroll(list.Bounds.Center(), 0, 2000)
				tt.Advance(OverlayDuration + time.Millisecond)
				last, ok = tt.AccessNamed(tail)
				if !ok || last.Offscreen || last.Bounds.H <= 0 {
					t.Fatalf("last option was not revealed by scrolling: %+v", last)
				}
				if err := tt.Click(tail); err != nil {
					t.Fatal(err)
				}
				if value != tail {
					t.Fatalf("clicked tail, got %q", value)
				}
				tt.Advance(OverlayDuration + time.Millisecond)
				if err := tt.Click("fixture-dropdown"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(OverlayDuration + time.Millisecond)
				// Opening a select reveals its current item; return to the first,
				// then navigate to the last. A combobox keeps focus in its input.
				if kind == "select" {
					tt.Key(0, ui.KeyHome)
					tt.Key(0, ui.KeyEnd)
				} else {
					for range options {
						tt.Key(0, ui.KeyDown)
					}
				}
				last, ok = tt.AccessNamed(tail)
				if !ok || last.Offscreen || last.Bounds.H <= 0 {
					t.Fatalf("native key navigation did not reveal the last option: %+v", last)
				}
				tt.Key(0, ui.KeyEnter)
				if value != tail {
					t.Fatalf("keyboard picked %q, want %q", value, tail)
				}
				if _, ok := tt.AccessByRole(ui.RoleList, ""); ok {
					tt.Advance(OverlayDuration + time.Millisecond)
					if _, stillOpen := tt.AccessByRole(ui.RoleList, ""); stillOpen {
						t.Fatal("Enter did not close the options")
					}
				}
			})
		}
	}
}
