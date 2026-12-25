package uikit

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"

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

// The long popup must mount only visible rows while still navigating to
// unmounted options by label, skipping disabled entries.
func TestSelectSignalVirtualOptions(t *testing.T) {
	options := make([]Option, 1000)
	for i := range options {
		options[i] = Option{Value: fmt.Sprint(i), Label: fmt.Sprintf("Option %04d", i)}
	}
	options[997].Label = "Target choice"
	options[999].Disabled = true
	value := ui.NewSignal("500")
	tt := ui.NewTester(func() {
		SelectSignal(value, options, SelectConfig{}).Label("fixture-long-select").Style(s.Width(250))
	}, 400, 360)
	t.Cleanup(tt.Close)
	before := tt.Stats().Made
	if err := tt.Click("fixture-long-select"); err != nil {
		t.Fatal(err)
	}
	if made := tt.Stats().Made - before; made > 150 {
		t.Fatalf("long popup mounted %d elements", made)
	}
	if !tt.Focused(options[500].Label) {
		t.Fatal("selected option was not revealed on open")
	}
	tt.Key(0, ui.KeyT)
	if !tt.Focused("Target choice") {
		t.Fatal("type-ahead did not find an unmounted display label")
	}
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if value.Peek() != "998" {
		t.Fatalf("End + Enter selected %q, want last enabled value 998", value.Peek())
	}
}

// A provider may deliver hundreds of models after the editable popup opens.
// Filtering, arbitrary custom text, and keyboard navigation must survive
// switching to the native list without replacing the input.
func TestComboboxSignalVirtualOptions(t *testing.T) {
	options := make([]string, 1000)
	for i := range options {
		options[i] = fmt.Sprintf("Model %04d", i)
	}
	choices := ui.NewSignal(false)
	value := ui.NewSignal("")
	var committed string
	tt := chineseTester(func() {
		ComboboxSignal(value, func() []string {
			if choices.Get() {
				return options
			}
			return options[:2]
		}, ComboboxConfig{Label: "fixture-long-combo", OnChange: func(v string) { committed = v }}).Style(s.Width(250))
	}, 400, 360)
	t.Cleanup(tt.Close)
	if err := tt.Click("fixture-long-combo"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(options[0]) {
		t.Fatal("initial options missing")
	}
	before := tt.Stats().Made
	choices.Set(true)
	tt.Frame()
	if made := tt.Stats().Made - before; made > 150 {
		t.Fatalf("long popup mounted %d elements", made)
	}
	if !tt.Focused("fixture-long-combo") {
		t.Fatal("provider update lost input focus")
	}
	tt.Type("custom model")
	if committed != "custom model" || !tt.HasText("无匹配选项") {
		t.Fatalf("custom text or empty result lost: %q", committed)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	if committed != "" {
		t.Fatalf("clear yielded %q", committed)
	}
	// Go beyond the initially mounted rows without retyping the value.
	for i := 0; i < 20; i++ {
		tt.Key(0, ui.KeyDown)
	}
	tt.Key(0, ui.KeyEnter)
	if committed != options[20] {
		t.Fatalf("off-screen choice = %q, want %q", committed, options[20])
	}
}
