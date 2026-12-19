// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"image"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestHomePendingAttachmentsStayInsideComposerAndClearAvatar(t *testing.T) {
	for _, width := range []float32{800, 320} {
		t.Run(fmt.Sprintf("pane %.0f", width), func(t *testing.T) {
			const height = 620
			chat := &conversation{ID: "home-pending", Workspace: t.TempDir()}
			a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				a.chatColumn(width)
			}, width, height)
			t.Cleanup(tt.Close)
			inputName := locales.Text("消息输入框")
			if err := tt.Click(inputName); err != nil {
				t.Fatal(err)
			}
			tt.Type("existing draft")
			thumb := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 36, 32)))
			t.Cleanup(thumb.ReleasePixels)
			const imageName = "附件图片文件名字长度测试修改说明数据示例.png"
			chat.PendingAttachments = []backend.AttachmentInput{
				{ID: "screenshot", Name: imageName, Kind: "image"},
				{ID: "note", Name: "note.md", Kind: "file"},
			}
			chat.PendingAttachmentImages = map[string]*ui.Bitmap{"screenshot": thumb}
			chat.AttachmentLoading = true
			chat.publishActivity()
			tt.Frame()

			input := displayedComposerControl(t, tt, "消息输入框")
			avatar := displayedComposerControl(t, tt, "欢迎页头像")
			chip := displayedComposerControl(t, tt, "待发送附件 "+imageName)
			remove := displayedComposerControl(t, tt, "移除 "+imageName)
			loading := displayedComposerControl(t, tt, "正在处理附件…")
			if !tt.Focused(inputName) || chat.Draft != "existing draft" {
				t.Fatal("adding home attachments remounted the input or lost the draft")
			}
			if chip.Y < input.Y+input.H || chip.Y+chip.H > loading.Y {
				t.Errorf("attachment chip should be between the input and loading/footer: chip=%v input=%v loading=%v", chip, input, loading)
			}
			if avatar.Y+avatar.H > chip.Y && chip.Y+chip.H > avatar.Y && avatar.X+avatar.W > chip.X && chip.X+chip.W > avatar.X {
				t.Errorf("welcome avatar overlaps the attachment: avatar=%v chip=%v", avatar, chip)
			}
			if chip.X < input.X-1 || chip.X+chip.W > input.X+input.W+1 || remove.X+remove.W > input.X+input.W+1 {
				t.Errorf("chip or remove control escaped the pane: chip=%v input=%v remove=%v", chip, input, remove)
			}
			if err := tt.Click(locales.Text("移除 ") + imageName); err != nil {
				t.Fatal(err)
			}
			if len(chat.PendingAttachments) != 1 || chat.PendingAttachments[0].ID != "note" {
				t.Error("clicking the image removal control did not remove exactly that attachment")
			}
			wantPetals := !a.petals.Peek()
			if err := tt.Click(locales.Text("欢迎页头像")); err != nil {
				t.Fatal(err)
			}
			if a.petals.Peek() != wantPetals {
				t.Error("welcome avatar no longer responds to its own click")
			}
		})
	}
}

func TestConversationPendingAttachmentsStayAboveInput(t *testing.T) {
	chat := &conversation{ID: "chat-pending", Workspace: t.TempDir(),
		Messages:           []map[string]any{{"role": "user", "content": "Earlier message"}},
		PendingAttachments: []backend.AttachmentInput{{ID: "note", Name: "note.md", Kind: "file"}},
	}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.chatColumn(400)
	}, 400, 620)
	t.Cleanup(tt.Close)
	input := displayedComposerControl(t, tt, "消息输入框")
	chip := displayedComposerControl(t, tt, "待发送附件 note.md")
	if chip.Y+chip.H > input.Y {
		t.Fatalf("normal chat attachment no longer sits above the input: chip=%v input=%v", chip, input)
	}
}
func TestHomePendingAttachmentBatchScrollsInActualSplit(t *testing.T) {
	chat := &conversation{ID: "home-attachment-split", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{chat}}
	a.workspaceFiles = map[string]*workspaceFile{workspaceKey(chat.Workspace): {Path: "split-editor.txt", Editor: emptyFileEditor()}}
	state := a.editorState(editorScopeForTab(chat))
	state.ChatVisible, state.ChatWidth = true, 320
	thumb := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 36, 32)))
	t.Cleanup(thumb.ReleasePixels)
	chat.PendingAttachmentImages = make(map[string]*ui.Bitmap)
	name := func(i int) string {
		return fmt.Sprintf("第%d号图片附件很长用于验证小分屏中移除按钮.png", i)
	}
	for i := 1; i <= maxAttachments; i++ {
		id := fmt.Sprint(i)
		chat.PendingAttachments = append(chat.PendingAttachments, backend.AttachmentInput{ID: id, Name: name(i), Kind: "image"})
		chat.PendingAttachmentImages[id] = thumb
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.view()
	}, 1050, 620)
	t.Cleanup(tt.Close)
	if !tt.HasText("split-editor.txt") || !chat.homeComposer() {
		t.Fatal("fixture must mount the home composer alongside an editor")
	}
	input := displayedComposerControl(t, tt, "消息输入框")
	head := displayedComposerControl(t, tt, "待发送附件 "+name(1))
	last := locales.Text("移除 ") + name(maxAttachments)
	if tail, ok := tt.AccessByRole(ui.RoleButton, last); ok && !tail.Offscreen {
		t.Fatal("eight image chips displaced the home composer rather than capping the lane")
	}
	tt.Scroll(head.Center(), 0, 2000)
	tail := displayedComposerControl(t, tt, "移除 "+name(maxAttachments))
	if tail.Y < input.Y+input.H || tail.Y+tail.H > input.Y+input.H+128 {
		t.Fatalf("tail did not scroll into the capped attachment lane: input=%v tail=%v", input, tail)
	}
	if err := tt.Click(last); err != nil {
		t.Fatal(err)
	}
	if len(chat.PendingAttachments) != maxAttachments-1 || chat.PendingAttachments[maxAttachments-2].ID != fmt.Sprint(maxAttachments-1) {
		t.Fatal("last attachment could not be removed from the scrolled lane")
	}
	if after := displayedComposerControl(t, tt, "消息输入框"); after != input {
		t.Fatalf("removing a scrolled attachment shifted the still-capped input: before=%v after=%v", input, after)
	}
}
