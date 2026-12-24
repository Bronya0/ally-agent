// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"math"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func nearWidth(got, want float32) bool { return math.Abs(float64(got-want)) <= 2 }

func TestAdaptiveChatContentWidth(t *testing.T) {
	for _, row := range []struct{ pane, body float32 }{
		{320, 704}, // cap never becomes a minimum constraint
		{600, 704},
		{1000, 704},
		{1200, 816},
		{1440, 979.2},
		{1920, 980},
	} {
		if !nearWidth(chatContentWidth(row.pane), row.body) {
			t.Errorf("pane %.0f: cap %.1f, want %.1f", row.pane, chatContentWidth(row.pane), row.body)
		}
	}
}

// The actual mounted transcript and composer follow the same pane width when
// resized, without replacing the input or constraining the full scrollport.
func TestAdaptiveChatWidthMounted(t *testing.T) {
	conv := &conversation{ID: "width-test", Workspace: t.TempDir(), Messages: []map[string]any{
		ptcGroupCell("width-cell", "check width", "print(1)", "success"),
	}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatColumn(1600)
	}, 1600, 720)
	t.Cleanup(tt.Close)
	inputLabel := locales.Text("消息输入框")
	groupLabel := locales.Text("工具分组 ") + "width-test-ptcgroup-0"
	// Size readers publish following layout. Give them a frame before measuring.
	tt.Frame()
	if err := tt.Click(inputLabel); err != nil {
		t.Fatal(err)
	}
	tt.Type("preserve my draft")
	for _, pane := range []float32{1600, 1200, 800, 320} {
		tt.Resize(pane, 720)
		tt.Frame()
		tt.Frame()
		input, ok := tt.Find(inputLabel)
		if !ok {
			t.Fatal("missing input")
		}
		group, ok := tt.Find(groupLabel)
		if !ok {
			t.Fatal("missing transcript group")
		}
		wantBody := min(chatContentWidth(pane), pane-2*composerSideInset)
		wantInput := min(chatContentWidth(pane)+chatComposerExtra, pane-2*composerSideInset)
		t.Logf("pane %.0f: transcript %.1f at %.1f; composer %.1f at %.1f", pane, group.W, group.X, input.W, input.X)
		if !nearWidth(group.W, wantBody) || !nearWidth(input.W, wantInput) {
			t.Errorf("pane %.0f transcript/composer: %v %v, want width %.1f / %.1f", pane, group, input, wantBody, wantInput)
		}
		if !nearWidth(group.Center().X, pane/2) || !nearWidth(input.Center().X, pane/2) {
			t.Errorf("pane %.0f lost shared center axis: %v / %v", pane, group, input)
		}
		if conv.Draft != "preserve my draft" || !tt.Focused(inputLabel) {
			t.Fatal("resizing remounted the composer or lost input")
		}
	}
}

// The welcome card and transcript composer share the same outer width. The
// home text area is inset within its integrated card, unlike the inline one.
func TestAdaptiveChatHomeWidth(t *testing.T) {
	conv := &conversation{ID: "home-width-test", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatColumn(1600)
	}, 1600, 720)
	t.Cleanup(tt.Close)
	label := locales.Text("消息输入框")
	input := func() ui.Rect {
		t.Helper()
		b, ok := tt.Find(label)
		if !ok {
			t.Fatal("missing input")
		}
		return b
	}
	for _, pane := range []float32{1600, 1200, 800, 320, 1200} {
		tt.Resize(pane, 720)
		tt.Frame()
		tt.Frame()
		b := input()
		want := min(chatContentWidth(pane)+chatComposerExtra, pane-2*composerSideInset)
		// Integrated card has its own border and horizontal padding.
		if !nearWidth(b.W+2*gapInline+2, want) || !nearWidth(b.Center().X, pane/2) {
			t.Errorf("pane %.0f: home input %v, want outer width %.1f", pane, b, want)
		}
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Type("keep the draft")
	home := input()
	conv.Messages = []map[string]any{{"role": "user", "content": "first message"}}
	conv.publishChatRows()
	tt.Frame()
	tt.Frame()
	inline := input()
	if !nearWidth(home.W+2*gapInline+2, inline.W) || !nearWidth(home.Center().X, inline.Center().X) {
		t.Errorf("the composer changed outer width when leaving home: %v / %v", home, inline)
	}
	if conv.Draft != "keep the draft" || !tt.Focused(label) {
		t.Fatal("leaving home lost draft or focus")
	}
}

// The shared Plan/Subagent card lives outside the transcript list, alongside
// the composer. Its border must line up with the input, not the text column.
func TestActivityCardSharesComposerWidth(t *testing.T) {
	conv := &conversation{ID: "activity-width", Workspace: t.TempDir(), Messages: []map[string]any{
		{"role": "user", "content": "check plan"},
	}}
	conv.uiState().setPlan([]backend.PlanStep{{Title: "test activity", Status: "in_progress"}}, true)
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatColumn(1200)
	}, 1200, 720)
	t.Cleanup(tt.Close)
	for _, pane := range []float32{1200, 320} {
		tt.Resize(pane, 720)
		tt.Frame()
		tt.Frame()
		input, ok := tt.Find(locales.Text("消息输入框"))
		card, visible := tt.AccessByRole(ui.RoleTabPanel, "")
		if !ok || !visible {
			t.Fatal("missing input or activity card")
		}
		// The tab panel is inside the card's one-DIP border.
		if !nearWidth(card.Bounds.W+2, input.W) || !nearWidth(card.Bounds.Center().X, input.Center().X) {
			t.Errorf("pane %.0f: card %v must align with input %v", pane, card.Bounds, input)
		}
	}
}
