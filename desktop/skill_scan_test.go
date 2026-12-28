// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSkillScanDialogDraftControls(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	s := &a.skillsF.Scan
	s.open.Set(true)
	s.loaded.Set(true)
	extra := t.TempDir()
	s.draft.set(backend.SkillScanConfig{ExtraDirs: []string{extra}})
	tt := ui.NewTester(func() { a.skillScanDialog() }, 900, 620)
	t.Cleanup(tt.Close)
	item, ok := tt.AccessByRole(ui.RoleSwitch, ".claude/skills")
	if !ok {
		t.Fatal("missing scan rule switch")
	}
	tt.ClickAt(item.Bounds.Center())
	if s.draft.peek().Enabled("claude") {
		t.Fatal("rule toggle not saved to draft")
	}
	if !s.draft.peek().Enabled("codex") || !s.draft.peek().Enabled("agents") {
		t.Fatal("toggle changed another rule")
	}
	if err := tt.Click(locales.Text("移除 ") + extra); err != nil {
		t.Fatal(err)
	}
	if len(s.draft.peek().ExtraDirs) != 0 {
		t.Fatal("remove did not change draft")
	}
	if err := tt.Click(locales.Text("取消")); err != nil || s.open.Peek() {
		t.Fatalf("cancel failed: %v", err)
	}
}
