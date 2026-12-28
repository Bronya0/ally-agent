// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func openModelFlyout(t *testing.T, item string) (*ui.Tester, *conversation) {
	t.Helper()
	a := &desktop{prefs: defaultPrefs(), config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "a1"},
		{ProviderName: "alpha", Model: "a2"},
		{ProviderName: "beta", Model: "b1"},
	}}}
	// The Tab runs a model outside this list, so the menu shows no "最近使用"
	// block whose provider subtitles would answer Find("alpha") first.
	conv := &conversation{Model: "gamma / g1"}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Row().Style(s.Padding(12)).Children(func() { a.modelSelector(conv) })
	}, 640, 480)
	t.Cleanup(tester.Close)
	if err := tester.Click("gamma · g1"); err != nil {
		t.Fatalf("open the model menu: %v", err)
	}
	tester.Frame()
	for _, label := range []string{"alpha", item} {
		if err := tester.Hover(label); err != nil {
			t.Fatalf("hover %s: %v; %v", label, err, tester.Texts())
		}
		tester.Frame()
	}
	if !tester.HasText(item) {
		t.Fatal("the flyout closed when the pointer moved onto it")
	}
	return tester, conv
}

func TestModelGroupFlyoutFollowsPointer(t *testing.T) {
	tester, conv := openModelFlyout(t, "a2")

	// Straight to the next group: alpha must be gone in the same frame.
	if err := tester.Hover("beta"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("b1") {
		t.Fatalf("beta flyout did not open: %v", tester.Texts())
	}
	if tester.HasText("a2") {
		t.Fatal("alpha flyout stayed open under beta's after the pointer moved")
	}

	// And a model picked from the flyout changes the conversation's model.
	if err := tester.Hover("alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("a2"); err != nil {
		t.Fatalf("pick a model: %v", err)
	}
	tester.Frame()
	if conv.Model != "alpha / a2" {
		t.Fatalf("chose %q, want alpha / a2", conv.Model)
	}
	if conv.uiState().ModelOpen {
		t.Fatal("the menu stayed open after a model was chosen")
	}
}

func TestModelGroupFlyoutClosesOnEscape(t *testing.T) {
	tester, _ := openModelFlyout(t, "a1")
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if tester.HasText("a1") {
		t.Fatalf("Escape left the flyout open: %v", tester.Texts())
	}
}
