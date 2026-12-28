package uikit

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestConfirmationDismissal(t *testing.T) {
	var c Confirmation
	tt := ui.NewTester(c.Mount, 640, 480)
	defer tt.Close()
	for _, button := range []string{"Delete", "Cancel", "Escape", "Enter"} {
		calls := 0
		var accepted bool
		c.Ask(nil, "", "Confirm", "Detail", "Cancel", "Delete", func(ok bool, err error) { calls++; accepted = ok })
		tt.Frame()
		switch button {
		case "Escape":
			tt.Key(0, ui.KeyEscape)
		case "Enter":
			tt.Key(0, ui.KeyEnter)
		default:
			if err := tt.Click(button); err != nil {
				t.Fatal(err)
			}
		}
		tt.Frame()
		if calls != 1 || accepted != (button == "Delete") || c.pending.Peek() != nil {
			t.Fatalf("%s: %d %v", button, calls, accepted)
		}
	}
}
