package uikit

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFormRowUsesAvailableWidth(t *testing.T) {
	for _, width := range []float32{900, 580, 360, 260} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			value := "saved value"
			tt := chineseTester(func() {

				ui.Column().Style(s.Width(width)).Children(func() {
					FormCard("card", "Preferences", "", func() {
						FormRow("field", "Editable", "A description that wraps instead of crowding the input.", FormControlWidth, func() ui.Element {

							return Input(&value).Style(s.Width(s.Fill))
						})
					})
				})
			}, 1200, 400) // Deliberately wider than the actual settings container.
			tt.Frame()
			input, ok := tt.AccessByRole(ui.RoleTextField, "Editable")
			if !ok {
				t.Fatal("missing editable control")
			}
			caption, ok := tt.Find("Editable")
			if !ok {
				t.Fatal("missing field caption")
			}
			note, ok := tt.Find("A description that wraps instead of crowding the input.")
			if !ok {
				t.Fatal("missing field description")
			}
			r := input.Bounds
			if r.W <= 0 || r.W > FormControlWidth+1 || r.X+r.W > width-PadForm+1 {
				t.Fatalf("control overflows parent width %v: %+v", width, r)
			}
			if width == 900 {
				if r.X < note.X+note.W+GapSection*2-1 {
					t.Fatalf("wide row lacks space between explanation and control: note=%+v input=%+v", note, r)
				}
			} else if r.Y < note.Y+note.H+GapField-1 || r.X < caption.X-1 {
				t.Fatalf("narrow row did not stack without overlap: caption=%+v note=%+v input=%+v", caption, note, r)
			}
		})
	}
}

func TestFormRowKeepsFocusAndTextAcrossWrap(t *testing.T) {
	width, value := ui.NewSignal(float32(900)), ""
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(width.Get)).Children(func() {
			FormCard("card", "Preferences", "", func() {
				FormRow("field", "Editable", "", FormControlWidth, func() ui.Element {

					return Input(&value).Style(s.Width(s.Fill))
				})
			})
		})
	}, 1200, 400)
	if err := tt.Click("Editable"); err != nil {
		t.Fatal(err)
	}
	tt.Type("agent ")
	for _, next := range []float32{360, 900, 580} {
		width.Set(next)
		tt.Frame()
		input, ok := tt.AccessByRole(ui.RoleTextField, "Editable")
		if !ok || !input.Focused || value != "agent " {
			t.Fatalf("wrap at width %v lost focus or edited text: input=%+v value=%q", width, input, value)
		}
	}
	tt.Type("name")
	if value != "agent name" {
		t.Fatalf("typing after wrap did not continue the same edit: %q", value)
	}
}

func TestFormRowLabelTogglesOnlyItsSwitch(t *testing.T) {
	first, second := false, true
	tt := chineseTester(func() {
		FormCard("card", "Preferences", "", func() {
			FormRow("first", "First switch", "", 40, func() ui.Element { return Switch(&first, "First switch") })
			FormRow("second", "Second switch", "", 40, func() ui.Element { return Switch(&second, "Second switch") })
		})
	}, 700, 400)
	if err := tt.Click("First switch"); err != nil {
		t.Fatal(err)
	}
	if !first || !second {
		t.Fatal("label activation must toggle only the associated switch")
	}
	if err := tt.Click("Second switch"); err != nil {
		t.Fatal(err)
	}
	if !first || second {
		t.Fatal("second label activation changed the wrong switch")
	}
}

func TestFormRowStackedShortActionAlignsWithCaption(t *testing.T) {
	width := ui.NewSignal(float32(900))
	hits := 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(width.Get)).Children(func() {
			FormCard("card", "Preferences", "", func() {
				FormRow("field", "Appearance", "Choose the theme.", FormControlWidth, func() ui.Element {
					return Action("Choose", ActionOptions{}).OnClick(func() { hits++ })
				})
			})
		})
	}, 1000, 400)
	t.Cleanup(tt.Close)
	width.Set(480)
	tt.Frame()
	caption, captionOK := tt.Find("Appearance")
	action, actionOK := tt.Find("Choose")
	if !captionOK || !actionOK || action.Y <= caption.Y || action.X < caption.X-1 || action.X > caption.X+GapField {
		t.Fatalf("stacked action detached from its explanation: caption=%v action=%v", caption, action)
	}
	if err := tt.Click("Choose"); err != nil || hits != 1 {
		t.Fatalf("stacked action not reachable: %v / %d", err, hits)
	}
}
