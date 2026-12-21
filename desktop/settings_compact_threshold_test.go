// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSettingsCompactThresholdDisplayDoesNotRoundSavedValue(t *testing.T) {
	for _, tc := range []struct {
		ratio float64
		want  string
	}{{.6, "60%"}, {.425, "42.5%"}, {.34697982370853424, "34.7%"}, {.34687, "34.69%"}} {
		saved := backend.ConfigState{
			CompactThreshold: tc.ratio, CompactThresholdTokens: backend.DefaultCompactThresholdTokens,
			SendSessionIDHeader: boolPtr(true), SendXSessionIDHeader: boolPtr(true),
		}
		a := &desktop{config: saved, configDraft: saved}
		a.syncSettingsForm()
		if got := a.settings.ThresholdPercentInput; got != tc.want {
			t.Errorf("display of %v = %q, want %q", tc.ratio, got, tc.want)
		}
		if got := a.settingsConfigDraft().CompactThreshold; got != tc.ratio || a.settingsPendingEdits() {
			t.Errorf("display of %v caused a settings edit: %v", tc.ratio, got)
		}
	}
}

func TestSettingsCompactThresholdSwitchPreservesValues(t *testing.T) {
	saved := backend.ConfigState{
		CompactThreshold: .35, CompactThresholdTokens: 82_345,
		SendSessionIDHeader: boolPtr(true), SendXSessionIDHeader: boolPtr(true),
	}
	a := &desktop{config: saved, configDraft: saved}
	a.syncSettingsForm()
	if a.settings.ThresholdMode != backend.CompactThresholdModeRatio || a.settingsPendingEdits() {
		t.Fatal("legacy percentage config must open unchanged in ratio mode")
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Padding(16), s.Gap(gapTight)).Children(func() { a.viewRegion("settings", a.settingsCompactThreshold) })
	}, 400, 220)
	wantTokens := 82_345
	for i, mode := range []string{backend.CompactThresholdModeTokens, backend.CompactThresholdModeRatio, backend.CompactThresholdModeTokens} {
		label := compactThresholdModes[0].Label
		if mode == backend.CompactThresholdModeTokens {
			label = compactThresholdModes[1].Label
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame() // Rebuilding after the conditional field changes must retain its state.
		_, hasTokens := tt.Find("压缩阈值（tokens）")
		_, hasRatio := tt.Find("压缩阈值")
		if hasTokens != (mode == backend.CompactThresholdModeTokens) || hasRatio == hasTokens {
			t.Fatalf("only the selected mode's control may be visible: tokens=%v ratio=%v", hasTokens, hasRatio)
		}
		if i == 0 {
			r, _ := tt.Find("压缩阈值（tokens）")
			tt.ClickAt(ui.Point{X: r.X + 20, Y: r.Y + r.H/2})
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("97531")
			wantTokens = 97_531
		}
		draft := a.settingsConfigDraft()
		if draft.CompactThresholdMode != mode || draft.CompactThreshold != .35 || draft.CompactThresholdTokens != wantTokens {
			t.Fatalf("switching mode lost threshold values: %+v", draft)
		}
	}
	if !a.settingsPendingEdits() {
		t.Fatal("changing the threshold mode must be saved on leave")
	}
	a.config, a.configDraft = a.settingsConfigDraft(), a.settingsConfigDraft()
	a.syncSettingsForm()
	if a.settings.ThresholdMode != backend.CompactThresholdModeTokens || a.settingsPendingEdits() {
		t.Fatal("reopening saved absolute mode must preserve it without pending edits")
	}
}

func TestSettingsCompactThresholdAcceptsPercentInputAndPresets(t *testing.T) {
	saved := backend.ConfigState{CompactThreshold: .35, CompactThresholdTokens: 82_345}
	a := &desktop{config: saved, configDraft: saved}
	a.syncSettingsForm()
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Padding(16), s.Gap(gapTight)).Children(func() { a.viewRegion("settings", a.settingsCompactThreshold) })
	}, 400, 220)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")

	input, ok := tt.Find("压缩阈值")
	if !ok {
		t.Fatal("missing percentage input")
	}
	tt.ClickAt(ui.Point{X: input.X + 20, Y: input.Y + input.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("42.5%")
	if a.settings.Threshold != .425 {
		t.Fatalf("typed threshold = %v, want .425", a.settings.Threshold)
	}

	if err := tt.Click("展开选项"); err != nil {
		t.Fatal(err)
	}
	// At this intentionally short window height the last presets are
	// clipped by the dropdown, not drawn across the settings page.
	tt.Advance(time.Second)
	popup, ok := tt.AccessByRole(ui.RoleList, "")
	if !ok || popup.Offscreen {
		t.Fatal("missing percentage preset popup")
	}
	tt.Scroll(popup.Bounds.Center(), 0, 300)
	tt.Advance(time.Second)
	if err := tt.Click("80%"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settings.Threshold != .8 || a.settings.ThresholdPercentInput != "80%" {
		t.Fatalf("preset threshold = %v (%q), want .8 (80%%)", a.settings.Threshold, a.settings.ThresholdPercentInput)
	}

	input, ok = tt.Find("压缩阈值")
	if !ok {
		t.Fatal("percentage input disappeared")
	}
	tt.ClickAt(ui.Point{X: input.X + 20, Y: input.Y + input.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("invalid")
	if a.settings.Threshold != .8 {
		t.Fatalf("invalid input changed threshold to %v", a.settings.Threshold)
	}
	if draft := a.settingsConfigDraft(); draft.CompactThreshold != .8 || draft.CompactThresholdTokens != 82_345 {
		t.Fatalf("invalid percentage or mode change damaged saved values: %+v", draft)
	}
}
