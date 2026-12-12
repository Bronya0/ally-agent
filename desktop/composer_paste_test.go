// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func TestNextPastedImageName(t *testing.T) {
	attachments := []backend.AttachmentInput{{Name: "IMG-1.PNG"}, {Name: "img-3.png"}, {Name: "other.png"}}
	if got := nextPastedImageName(attachments); got != "img-2.png" {
		t.Fatalf("next image name = %q, want img-2.png", got)
	}
	if got := nextPastedImageName(nil); got != "img-1.png" {
		t.Fatalf("first image name = %q, want img-1.png", got)
	}
}

func clipboardPNG(t *testing.T) transfer.Data {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 30, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes())))
}

func pasteInto(t *testing.T, conv *conversation) *ui.Tester {
	t.Helper()
	a := &desktop{}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Padding(12)).Children(func() { a.composer(conv) })
	}, 700, 400)
	box, ok := tt.Find("消息输入框")
	if !ok {
		t.Fatalf("missing composer input: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	tt.Frame()
	return tt
}

// A run does not close the composer, so pasting has to work while it goes on:
// typing already did.
func TestComposerPastesTextWhileBusy(t *testing.T) {
	conv := &conversation{ID: "paste-text", Model: "provider / model", Busy: true}
	tt := pasteInto(t, conv)
	tt.SetClipboard("粘贴的内容")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if conv.Draft != "粘贴的内容" {
		t.Fatalf("paste during a run left the draft at %q", conv.Draft)
	}
}

// A pasted screenshot is an attachment of the next message, which a run does
// not touch: taking the paste has to start, not be dropped without a word.
func TestComposerPastesImageWhileBusy(t *testing.T) {
	conv := &conversation{ID: "paste-image", Model: "provider / model", Busy: true, Draft: "前后"}
	tt := pasteInto(t, conv)
	// One Left leaves the caret between 前 and 后; Cmd+Home is not a caret move
	// the tester models on every platform.
	tt.Key(0, ui.KeyLeft)
	tt.SetClipboardData(clipboardPNG(t))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if !conv.AttachmentLoading {
		t.Fatal("an image pasted during a run was dropped")
	}
	if conv.Draft != "前 img-1.png 后" {
		t.Fatalf("paste inserted the image name at the wrong position: %q", conv.Draft)
	}
}

// Only one attachment is prepared at a time, and none once the window closes.
func TestCanAddAttachmentsWaitsForTheLoader(t *testing.T) {
	busy := &conversation{Busy: true}
	if !canAddAttachments(busy, false) {
		t.Fatal("a run blocked a pending attachment")
	}
	loading := &conversation{AttachmentLoading: true}
	if canAddAttachments(loading, false) {
		t.Fatal("a second attachment started while one was being prepared")
	}
	if canAddAttachments(busy, true) {
		t.Fatal("a closing window took an attachment")
	}
	if canAddAttachments(nil, false) {
		t.Fatal("a nil conversation took an attachment")
	}
}
