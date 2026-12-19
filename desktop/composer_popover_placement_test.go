// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func composerPopupBounds(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	popup, ok := tt.AccessByRole(ui.RolePopup, locales.Text(label))
	if !ok || popup.Offscreen || popup.Bounds.W <= 0 || popup.Bounds.H <= 0 {
		t.Fatalf("missing visible %q popover: %v", label, popup.Bounds)
	}
	return popup.Bounds
}

func displayedComposerControl(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	box, ok := tt.Find(locales.Text(label))
	if !ok || box.W <= 0 || box.H <= 0 {
		t.Fatalf("missing %q control: %v", label, box)
	}
	return box
}

func assertComposerPickerPlacement(t *testing.T, popup, widthAnchor, above ui.Rect, window ui.Size) {
	t.Helper()
	gap := above.Y - (popup.Y + popup.H)
	t.Logf("popup gap %.1f DIPs, width %.1f DIPs (input %.1f)", gap, popup.W, widthAnchor.W)
	if gap < -1 || gap > 14 {
		t.Errorf("popup detached from its trigger: gap=%.1f popup=%v anchor=%v", gap, popup, above)
	}
	if popup.X < widthAnchor.X-1 || popup.X+popup.W > widthAnchor.X+widthAnchor.W+1 ||
		popup.W < widthAnchor.W-12 {
		t.Errorf("popup did not follow the pane width: popup=%v input=%v", popup, widthAnchor)
	}
	if popup.X < 0 || popup.Y < 0 || popup.X+popup.W > window.Width || popup.Y+popup.H > window.Height {
		t.Errorf("popup outside the app viewport: popup=%v window=%v", popup, window)
	}
}

func TestComposerHistoryPopoverFollowsFooter(t *testing.T) {
	for _, split := range []bool{false, true} {
		t.Run(fmt.Sprintf("split=%v", split), func(t *testing.T) {
			root := t.TempDir()
			chat := &conversation{ID: "current", Workspace: root}
			a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
			a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: chat.ID, Workspace: root, Title: "Current chat", MessageCount: 1})
			for i := 0; i < 20; i++ {
				a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: fmt.Sprintf("past-%d", i),
					Workspace: root, Title: "Saved session from this workspace", MessageCount: i + 2})
			}
			if split {
				a.explorer = true
				a.workspaceFiles = map[string]*workspaceFile{workspaceKey(root): {Path: "side-editor.txt", Editor: emptyFileEditor()}}
				state := a.editorState(editorScope{root: root})
				state.ChatVisible, state.ChatWidth = true, 400
				chat.Messages = []map[string]any{{"role": "user", "content": "Existing conversation"}}
			} else {
				a.windowExpanded.Set(true)
			}
			tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.view() }, 1300, 820)
			t.Cleanup(tt.Close)
			if split && !tt.HasText("side-editor.txt") {
				t.Fatal("the split fixture did not display its editor")
			}

			input, trigger := "消息输入框", "查看和切换历史会话"
			if err := tt.Click(locales.Text(trigger)); err != nil {
				t.Fatal(err)
			}
			check := func(width float32) {
				t.Helper()
				assertComposerPickerPlacement(t, composerPopupBounds(t, tt, "历史会话面板"),
					displayedComposerControl(t, tt, input), displayedComposerControl(t, tt, trigger), ui.Size{Width: width, Height: 820})
				if !tt.HasText("Saved session from this workspace") || !tt.Focused(locales.Text(input)) {
					t.Error("opening history lost its populated list or composer focus")
				}
			}
			check(1300)
			if !split {
				// Resize while the layer is open: its width follows the composer.
				before := displayedComposerControl(t, tt, input).W
				tt.Resize(920, 820)
				a.windowExpanded.Set(false)
				tt.Frame()
				if displayedComposerControl(t, tt, input).W >= before {
					t.Fatal("restoring the window did not narrow the open composer's anchor")
				}
				check(920)
			}
			before := chat.uiState().SessionsIndex
			tt.Key(0, ui.KeyDown)
			if chat.uiState().SessionsIndex == before {
				t.Error("history rows no longer respond to the composer keyboard")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if chat.uiState().SessionsOpen.Peek() || !tt.Focused(locales.Text(input)) {
				t.Error("Escape did not close history and leave focus in the composer")
			}
		})
	}
}

func TestTypingPopoversFollowTextInputBelowAttachments(t *testing.T) {
	chat := &conversation{ID: "typing", Workspace: t.TempDir(), Busy: true,
		PendingAttachments: []backend.AttachmentInput{{ID: "pending", Name: "attachment.txt", Kind: "file"}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.view() }, 1200, 820)
	t.Cleanup(tt.Close)
	const inputLabel = "消息输入框"
	if err := tt.Click(locales.Text(inputLabel)); err != nil {
		t.Fatal(err)
	}
	check := func(label string) {
		t.Helper()
		input := displayedComposerControl(t, tt, inputLabel)
		assertComposerPickerPlacement(t, composerPopupBounds(t, tt, label), input, input, ui.Size{Width: 1200, Height: 820})
		if !tt.Focused(locales.Text(inputLabel)) {
			t.Error("typing popup took focus away from the input")
		}
	}
	tt.Type("/")
	check("指令面板")
	tt.Key(0, ui.KeyEscape)
	if chat.uiState().CmdOpen.Peek() {
		t.Fatal("Escape did not close the command picker")
	}

	// Publish a completed local path lookup; the timing of filesystem search
	// is separate from how the resolved list is mounted and placed.
	chat.setDraft("@note")
	mention := &chat.uiState().Mention
	mention.Entries = []backend.WorkspacePathEntry{{Path: "notes.md"}}
	mention.Open.Set(true)
	a.publishComposerPickers(chat)
	tt.Frame()
	check("文件引用面板")
	tt.Key(0, ui.KeyEscape)
	if mention.Open.Peek() || chat.Draft != "@note" || !tt.Focused(locales.Text(inputLabel)) {
		t.Fatal("closing the mention list lost its draft or input focus")
	}
}
