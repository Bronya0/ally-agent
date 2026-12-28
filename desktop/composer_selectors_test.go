// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"bytes"
	"fmt"
	"testing"

	"ally-dev/desktop/uikit"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestComposerSelectorsKeepAppearanceWhileBusy(t *testing.T) {
	for _, appearance := range []string{"dark", "light"} {
		for _, hover := range []string{"", "provider · model", "high"} {
			t.Run(fmt.Sprintf("%s/hover=%s", appearance, hover), func(t *testing.T) {
				a := &desktop{}
				a.prefs.Appearance = appearance
				conv := &conversation{Model: "provider / model", Reasoning: "high"}
				tester := ui.NewTester(func() {
					c := ui.Current()
					c.SetTheme(a.theme())
					ui.Row().Style(s.Padding(12), s.Gap(2)).Children(func() {
						a.modelSelector(conv)
						a.reasoningSelector(conv)
					})
				}, 480, 96)
				t.Cleanup(tester.Close)
				if hover != "" {
					r, ok := tester.Find(hover)
					if !ok {
						t.Fatalf("missing selector %q: %v", hover, tester.Texts())
					}
					plain := append([]byte(nil), tester.Image().Pix...)
					tester.MoveTo(r.Center())
					tester.Frame()
					first := append([]byte(nil), tester.Image().Pix...)
					if hover == "provider · model" && bytes.Equal(plain, first) {
						t.Fatal("model selector did not respond on the first hover frame")
					}
					tester.Advance(uikit.HoverDuration)
					if !bytes.Equal(first, tester.Image().Pix) {
						t.Fatal("selector continued fading after hover")
					}
				}
				idle := append([]byte(nil), tester.Image().Pix...)
				a.setConversationBusy(conv, true)
				for frame := 0; frame < 3; frame++ {
					tester.Frame()
					if !bytes.Equal(idle, tester.Image().Pix) {
						t.Fatalf("selector appearance changed while busy on frame %d", frame)
					}
				}
				tester.Advance(uikit.HoverDuration)
				if !bytes.Equal(idle, tester.Image().Pix) {
					t.Fatal("selector faded while locked")
				}
				a.setConversationBusy(conv, false)
				tester.Frame()
				if !bytes.Equal(idle, tester.Image().Pix) {
					t.Fatal("selector appearance changed after the run ended")
				}
			})
		}
	}
}

// The value is drawn once and the select has a stable accessible name. The
// caret must not add a second value label.
func TestReasoningSelectorDrawsLevelOnce(t *testing.T) {
	a := &desktop{}
	conv := &conversation{Model: "provider / model", Reasoning: "high"}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.reasoningSelector(conv)
	}, 240, 48)
	count := 0
	for _, text := range tester.Texts() {
		if text == "high" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("thinking level drawn %d times, want one text: %v", count, tester.Texts())
	}
	if _, ok := tester.Find("思考强度"); !ok {
		t.Fatal("missing accessible select name")
	}
}

func TestReasoningSelectorKeyboardAndRunLock(t *testing.T) {
	a := &desktop{}
	conv := &conversation{}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.DynamicOn(conv.footerValue().Get, func(uint64) { a.reasoningSelector(conv) })
	}, 320, 360)
	if conv.Reasoning != "auto" {
		t.Fatalf("empty effort did not initialize to auto: %q", conv.Reasoning)
	}
	tester.Key(0, ui.KeyTab)
	tester.Key(0, ui.KeyDown)
	if !tester.HasText("medium") {
		t.Fatal("keyboard did not open the menu")
	}
	tester.Key(0, ui.KeyEnd)
	tester.Key(0, ui.KeyEnter)
	if conv.Reasoning != "max" || tester.HasText("medium") {
		t.Fatal("keyboard did not choose the last option and close")
	}
	tester.Key(0, ui.KeySpace)
	tester.Key(0, ui.KeyHome)
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeySpace)
	if conv.Reasoning != "off" {
		t.Fatalf("Home/Down/Space did not choose off: %q", conv.Reasoning)
	}
	if err := tester.Click("思考强度"); err != nil {
		t.Fatal(err)
	}
	conv.Busy = true
	conv.publishFooter()
	tester.Frame()
	if tester.HasText("medium") {
		t.Fatal("starting a run did not dismiss the open popup")
	}
	if err := tester.Click("思考强度"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace, ui.KeyDown, ui.KeyEnd} {
		tester.Key(0, key)
	}
	if conv.Reasoning != "off" || tester.HasText("medium") {
		t.Fatal("locked select responded to pointer or keyboard input")
	}
	conv.Busy = false
	conv.publishFooter()
	tester.Frame()
	if tester.HasText("medium") {
		t.Fatal("unlocking restored an obsolete popup")
	}
	if err := tester.Click("思考强度"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyHome)
	tester.Key(0, ui.KeyEnter)
	if conv.Reasoning != "auto" {
		t.Fatal("menu did not recover after the run ended")
	}
}

func TestModelSelectorRemainsLockedDuringRun(t *testing.T) {
	a := &desktop{}
	conv := &conversation{Model: "provider / model", Busy: true}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.DynamicOn(conv.footerValue().Get, func(uint64) { a.modelSelector(conv) })
	}, 480, 400)
	if err := tester.Click("provider · model"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Key(0, ui.KeySpace)
	tester.Key(0, ui.KeyDown)
	if tester.HasText("搜索模型或供应商") {
		t.Fatal("the model menu opened by pointer or keyboard during a run")
	}
	conv.Busy = false
	conv.publishFooter()
	tester.Frame()
	if err := tester.Click("provider · model"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tester.Find("搜索模型或供应商"); !ok {
		t.Fatal("the model menu stayed locked after the run ended")
	}
}

func TestComposerReasoningPopupSurvivesUnrelatedFooterRefresh(t *testing.T) {
	conv := &conversation{ID: "reasoning-refresh", Workspace: t.TempDir(), Model: "provider / model", Reasoning: "high"}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.view() }, 1100, 670)
	t.Cleanup(tt.Close)
	if err := tt.Click("思考强度"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("medium") {
		t.Fatal("reasoning popup did not open")
	}
	conv.publishFooter()
	tt.Frame()
	if !tt.HasText("medium") {
		t.Fatal("unrelated footer update closed reasoning popup")
	}
	if err := tt.Click("medium"); err != nil {
		t.Fatal(err)
	}
	if conv.Reasoning != "medium" {
		t.Fatalf("choice did not apply, got %q", conv.Reasoning)
	}
	if err := tt.Click("思考强度"); err != nil {
		t.Fatal(err)
	}
	a.setConversationBusy(conv, true)
	tt.Frame()
	if tt.HasText("max") {
		t.Fatal("run start did not close menu")
	}
}

func TestComposerExtraRootsPopupFollowsOnlyRootChanges(t *testing.T) {
	conv := &conversation{ID: "roots-refresh", Workspace: t.TempDir(), ExtraRoots: []string{"/fixture/first-root"}, Model: "provider / model"}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.view() }, 1100, 670)
	t.Cleanup(tt.Close)
	if err := tt.Click("附加目录"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("📁 first-root") {
		t.Fatal("roots popup did not open")
	}
	tt.Key(0, ui.KeyHome)
	conv.publishFooter()
	tt.Frame()
	if !tt.HasText("📁 first-root") {
		t.Fatal("unrelated footer dismissed roots popup")
	}
	// Keyboard focus stays with the mounted menu; a single Escape dismisses it.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("📁 first-root") {
		t.Fatal("roots menu did not dismiss")
	}
	conv.ExtraRoots = []string{"/fixture/second-root"}
	conv.publishFooter()
	tt.Frame()
	if err := tt.Click("附加目录"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("📁 second-root") || tt.HasText("📁 first-root") {
		t.Fatal("updated root list was not reflected")
	}
}
