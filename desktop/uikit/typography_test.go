package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestTypedTypographyAndCompoundField(t *testing.T) {
	var title *ui.Signal[string]
	var model string
	copies, fetches := 0, 0
	tt := chineseTester(func() {
		title = ui.NewSignal("Dialog title")
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			TitleText(title, TitleDialog)
			SupportingText("Description")
			CommandValue("go test ./...", "", func() {
				Action("Copy", ActionOptions{}).OnClick(func() { copies++ })
			})
			RequiredFieldGroup("Model", func() {
				ui.Row().Children(func() {
					Input(&model).Label("Model name").Style(s.Grow(1))
					Action("Fetch", ActionOptions{}).OnClick(func() { fetches++ })
				})
			})
		})
	}, 480, 320)
	t.Cleanup(tt.Close)
	title.Set("Changed title")
	tt.Frame()
	if !tt.HasText("Changed title") || !tt.HasText("go test ./...") || !tt.HasText("Description") {
		t.Fatal("reactive title or supporting text was lost")
	}
	if err := tt.Click("Model name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("new-model")
	if err := tt.Click("Fetch"); err != nil || fetches != 1 || model != "new-model" {
		t.Fatalf("field/action not retained: %v, %q, %d", err, model, fetches)
	}
	cmd, cmdOK := tt.Find("go test ./...")
	copy, copyOK := tt.Find("Copy")
	if !cmdOK || !copyOK || copy.X <= cmd.X || copy.X+copy.W > 481 {
		t.Fatalf("command action outside its trailing slot: command=%+v copy=%+v", cmd, copy)
	}
	if err := tt.Click("Copy"); err != nil || copies != 1 {
		t.Fatalf("copy action lost: %v, %d", err, copies)
	}
}
