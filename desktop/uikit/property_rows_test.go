package uikit

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPropertyRowLongValueKeepsTrailingActionReachable(t *testing.T) {
	copied := false
	path := "/fixture/" + strings.Repeat("long-path-segment/", 20) + "file.go"
	tt := ui.NewTester(func() {
		PropertySection("Details", func() {
			PropertyRow("Path", path, PropertyRowOptions{Action: func() {
				Action("Copy", ActionOptions{Small: true}).OnClick(func() { copied = true })
			}})
		})
	}, 250, 100)
	t.Cleanup(tt.Close)
	copy, ok := tt.Find("Copy")
	if !ok || copy.X+copy.W > 251 {
		t.Fatalf("copy action clipped by long property value: %+v", copy)
	}
	if err := tt.Click("Copy"); err != nil || !copied {
		t.Fatalf("copy action unreachable: %v", err)
	}
}
