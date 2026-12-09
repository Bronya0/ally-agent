// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSkillCardSwitchReportsNewValue(t *testing.T) {
	const name = "example-skill"
	enabled := false
	var changes []bool
	tt := ui.NewTester(func() {
		skillCardActions(name, "", &enabled, false, func() {}, func(value bool) {
			changes = append(changes, value)
		})
	}, 260, 80)
	if _, ok := tt.AccessByRole(ui.RoleSwitch, name); !ok {
		t.Fatal("skill switch needs the skill name for assistive technology")
	}
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if enabled || !slices.Equal(changes, []bool{true, false}) {
		t.Fatalf("click then Space should enable and disable the skill: enabled=%v, changes=%v", enabled, changes)
	}
}
