package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSelectSignalUsesCallerEmptyLabelAndExternalValue(t *testing.T) {
	value := ui.NewSignal("")
	tt := ui.NewTester(func() {
		SelectSignal(value, []Option{{Value: "", Label: ""}, {Value: "id", Label: "Fixture label"}},
			SelectConfig{EmptyLabel: "No selection"}).Label("fixture-select")
	}, 360, 220)
	t.Cleanup(tt.Close)
	if !tt.HasText("No selection") {
		t.Fatal("caller empty label not shown")
	}
	value.Set("id")
	tt.Frame()
	if !tt.HasText("Fixture label") {
		t.Fatal("external selection not reflected")
	}
	if err := tt.Click("fixture-select"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("No selection"); err != nil {
		t.Fatal(err)
	}
	if value.Peek() != "" {
		t.Fatal("display label did not remain separate from value")
	}
}

func TestComboboxSignalUpdatesChoicesWithoutRemounting(t *testing.T) {
	value := ui.NewSignal("old")
	choices := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ComboboxSignal(value, func() []string {
			if choices.Get() {
				return []string{"new model"}
			}
			return []string{"old"}
		}, ComboboxConfig{Label: "fixture-choice"})
	}, 360, 220)
	t.Cleanup(tt.Close)
	value.Set("new")
	tt.Frame()
	if err := tt.Click("fixture-choice"); err != nil {
		t.Fatal(err)
	}
	choices.Set(true)
	tt.Frame()
	if err := tt.Click("new model"); err != nil {
		t.Fatal(err)
	}
	if value.Peek() != "new model" {
		t.Fatalf("selected value = %q", value.Peek())
	}
}
