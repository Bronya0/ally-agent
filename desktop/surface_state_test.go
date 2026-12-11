package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSurfaceOwnerAndNativeDismissalDoNotDuplicateCleanup(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	var open surfaceState
	dismissed := 0
	tt := ui.NewTester(func() {
		a.modalCard(&open, widthModalSmall, func() { ui.Text("test dialog content") }, func() { dismissed++ })
	}, 650, 450)
	t.Cleanup(tt.Close)
	show := func() {
		t.Helper()
		open.Set(true)
		tt.Frame()
		if !tt.HasExactText("test dialog content") {
			t.Fatal("writing openness did not show the mounted dialog")
		}
	}
	show()
	open.Set(false)
	tt.Frame()
	if dismissed != 0 || tt.HasExactText("test dialog content") {
		t.Fatal("an owner close did not hide the dialog or ran native cleanup again")
	}
	show()
	tt.Key(0, ui.KeyEscape)
	if dismissed != 1 || open.Peek() || tt.HasExactText("test dialog content") {
		t.Fatal("Escape did not close the dialog and run its dismissal cleanup exactly once")
	}
}
