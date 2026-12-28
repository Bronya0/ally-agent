package uikit

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFormDialogPanelScrollsOnlyItsBody(t *testing.T) {
	open := ui.NewSignal(true)
	chosen := -1
	tt := ui.NewTester(func() {
		Dialog(open, 360, func(panel ui.Element) {
			FormDialogPanel(panel, FormDialogOptions{
				Title: "fixture-form", PreferredHeight: 300, CloseLabel: "fixture-close",
				OnClose: func() { open.Set(false) },
			}, func() {
				for i := range 22 {
					ui.Button(fmt.Sprintf("field-%02d", i)).Style(s.Height(30), s.NoShrink(true)).
						OnClick(func() { chosen = i })
				}
			}, func() {
				Action("fixture-save", ActionOptions{Tone: Primary}).OnClick(func() { open.Set(false) })
			})
		})
	}, 600, 360)
	t.Cleanup(tt.Close)
	tt.Frame()
	closeBefore, closeOK := tt.Find("fixture-close")
	saveBefore, saveOK := tt.Find("fixture-save")
	first, firstOK := tt.Find("field-00")
	if !closeOK || !saveOK || !firstOK {
		t.Fatal("missing dialog chrome or first row")
	}
	if err := tt.Click("field-21"); err == nil {
		t.Fatal("offscreen body row was directly clickable")
	}
	tt.Scroll(first.Center(), 0, 2000)
	tt.Advance(time.Second)
	if err := tt.Click("field-21"); err != nil || chosen != 21 {
		t.Fatalf("last field not reachable after scrolling: %v, chosen=%v", err, chosen)
	}
	closeAfter, _ := tt.Find("fixture-close")
	saveAfter, _ := tt.Find("fixture-save")
	if closeBefore != closeAfter || saveBefore != saveAfter {
		t.Fatalf("scrolling moved fixed actions: %v -> %v, %v -> %v", closeBefore, closeAfter, saveBefore, saveAfter)
	}
	if err := tt.Click("fixture-save"); err != nil || open.Peek() {
		t.Fatalf("fixed footer cannot be activated after scrolling: %v", err)
	}
}

func TestFormFieldSharedCaptionAndValue(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprint(required), func(t *testing.T) {
			value := ""
			tt := ui.NewTester(func() {
				build := func() ui.Element { return Input(&value).Element }
				if required {
					RequiredFormField("field", "fixture-caption", build)
				} else {
					FormField("field", "fixture-caption", build)
				}
			}, 360, 140)
			t.Cleanup(tt.Close)
			tt.Frame()
			field, ok := tt.AccessByRole(ui.RoleTextField, "fixture-caption")
			if !ok || field.Offscreen {
				t.Fatal("field not named by shared caption")
			}
			tt.ClickAt(field.Bounds.Center())
			tt.Type("new value")
			if value != "new value" {
				t.Fatalf("value did not reach owner: %q", value)
			}
		})
	}
}

func TestDialogActionsWrapWithinNarrowWidth(t *testing.T) {
	labels := []string{"Restore default settings", "Cancel", "Apply changes"}
	clicked := ""
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(240)).Children(func() {
			DialogActions(func() {
				for _, label := range labels {
					Action(label, ActionOptions{Small: true}).OnClick(func() { clicked = label })
				}
			})
		})
	}, 240, 180)
	t.Cleanup(tt.Close)
	tt.Frame()
	for _, label := range labels {
		item, ok := tt.AccessNamed(label)
		if !ok || item.Offscreen || item.Bounds.X < 0 || item.Bounds.X+item.Bounds.W > 241 {
			t.Fatalf("action %q outside narrow footer: %+v", label, item)
		}
		if err := tt.Click(label); err != nil || clicked != label {
			t.Fatalf("cannot activate %q: %v", label, err)
		}
	}
}
