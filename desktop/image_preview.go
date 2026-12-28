// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// imagePreviewMargin keeps the panel off the window's edges; the rest of the
	// window is the picture's, which is what the transcript's tile cannot give.
	imagePreviewMargin float32 = 24
	// imagePreviewHeader is the row above the picture: name, pixel size, close.
	imagePreviewHeader float32 = 28
	// imagePreviewMaxEdge bounds the preview's retained RGBA pixels.
	imagePreviewMaxEdge = 2400
)

// imagePreview is the full-window viewer a message picture opens into. One
// exists at a time. It never owns the transcript's copy: the panel draws the
// conversation's cached bitmap until this preview's own copy lands, and that
// copy alone is what closing releases.
type imagePreview struct {
	Open         surfaceState
	conversation *conversation
	name         string
	cancel       chan struct{}
	content      viewValue[previewContent]
}

type previewContent struct {
	bitmap         *ui.Bitmap
	sizeLabel, err string
}

func (p *imagePreview) showBitmap(bitmap *ui.Bitmap) {
	w, h := bitmap.Size()
	p.content.Set(previewContent{bitmap: bitmap, sizeLabel: fmt.Sprintf("%s %d×%d", locales.Text("预览尺寸"), w, h)})
}

// openImagePreview shows a message picture over the window.
func (a *desktop) openImagePreview(t *conversation, att map[string]any) {
	defer a.touchUI("image-preview")
	if a.win == nil || t == nil || !attachmentHasImage(att) {
		return
	}
	a.closeImagePreview()
	p := &imagePreview{Open: openedSurface(), conversation: t, name: str(att, "name"), cancel: make(chan struct{})}
	if attachmentIsToolImage(att) {
		p.name = locales.Text("图片预览")
	}
	if p.name == "" {
		p.name = locales.Text("图片")
	}
	// Reuse a cached thumbnail while the preview decodes its own copy.
	if bm := t.AttachmentImages[str(att, "id")]; bm != nil {
		p.showBitmap(bm)
	}
	a.imagePreview = p
	a.decodePreviewCopy(p, str(att, "imageRef"), str(att, "dataUrl"))
}

// decodePreviewCopy decodes the copy the panel shows, at up to
// imagePreviewMaxEdge. It never compares with the transcript's bitmap to decide
// whether it is worth decoding: that copy is whatever the cache holds, as small
// as the composer's 256px chip, so its size says nothing about the detail the
// source still has. One decode per preview, and closing releases it.
func (a *desktop) decodePreviewCopy(p *imagePreview, ref, dataURL string) {
	if a.core == nil || (ref == "" && dataURL == "") {
		return
	}
	if a.imagePreviewDecodeSlot == nil {
		a.imagePreviewDecodeSlot = make(chan struct{}, 1)
	}
	slot, cancel := a.imagePreviewDecodeSlot, p.cancel
	win := a.win
	go func() {
		if !acquireImagePreviewDecode(slot, cancel) {
			return
		}
		bitmap, err := a.decodeImagePreviewBitmap(ref, dataURL, imagePreviewMaxEdge)
		select {
		case <-cancel:
			<-slot
			return
		default:
		}
		win.Update(func() {
			defer func() { <-slot }()
			// A closed or replaced preview must not keep the decoded bitmap.
			if a.closing || a.imagePreview != p || !p.Open.Peek() {
				return
			}
			if err != nil {
				if p.content.Peek().bitmap == nil {
					p.content.Set(previewContent{err: err.Error()})
				}
				return
			}
			p.showBitmap(bitmap)
		})
	}()
}

func (a *desktop) decodeImagePreviewBitmap(ref, dataURL string, limit int) (*ui.Bitmap, error) {
	data, err := a.readAttachmentImage(ref, dataURL)
	if err != nil {
		return nil, err
	}
	return ui.DecodeBitmapScaled(data, limit)
}

// A cancelled waiter must not keep a slot, even when cancellation races with
// the preceding decode releasing it.
func acquireImagePreviewDecode(slot chan struct{}, cancel <-chan struct{}) bool {
	select {
	case slot <- struct{}{}:
	case <-cancel:
		return false
	}
	select {
	case <-cancel:
		<-slot
		return false
	default:
		return true
	}
}

// closeImagePreview drops the viewer and everything it decoded for itself. The
// transcript's own bitmaps stay: the message still draws them.
func (a *desktop) closeImagePreview() {
	defer a.touchUI("image-preview")
	p := a.imagePreview
	if p == nil {
		return
	}
	a.imagePreview = nil
	p.Open.Set(false)
	if p.cancel != nil {
		close(p.cancel)
		p.cancel = nil
	}
	// MyGo retains the painted scene for the exit transition.
	p.content.Set(previewContent{})
}

// imagePreviewDialog draws the viewer. It closes itself when the picture it
// shows is no longer on screen, so a hidden window or another conversation never
// keeps a full-size copy resident.
func (a *desktop) imagePreviewDialog() {
	p := a.imagePreview
	if p == nil {
		return
	}
	if a.mainWindowHidden || a.page != "chat" || a.current() != p.conversation {
		a.closeImagePreview()
		return
	}
	// Resize and decode update the mounted panel, never its entrance transition.
	const padding float32 = 12
	size := ui.Current().Size()
	panelSize := func() (float32, float32) {
		sz := size.Get()
		return max(240, sz.Width-imagePreviewMargin*2), max(180, sz.Height-imagePreviewMargin*2)
	}
	ui.DialogBase(p.Open.signal(a.closeImagePreview), func(backdrop, panel ui.Element) {
		uikit.DialogBackdrop(backdrop)
		uikit.DialogChrome(panel, padding)
		panel.Style(s.Gap(gapField), s.Dynamic(func() s.Attr {
			w, h := panelSize()
			return s.Of(s.Width(w), s.Height(h), s.MaxWidth(w), s.MaxHeight(h))
		}))
		uikit.PreviewHeader(p.name, imagePreviewHeader, func() {
			ui.Dynamic(func() {
				if label := p.content.Get().sizeLabel; label != "" {
					fieldNote(label, a.secondaryInk())
				}
			})
			iconAction("image-preview-close", locales.Text("关闭"), "close", 24, a.closeImagePreview)
		})
		ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.DynamicOn(p.content.Get, func(content previewContent) {
				switch {
				case content.bitmap != nil:
					w, h := content.bitmap.Size()
					ui.Image(content.bitmap).Fit(ui.Contain).Style(s.Dynamic(func() s.Attr {
						panelW, panelH := panelSize()
						dw, dh := fitBox(float32(w), float32(h), panelW-2*padding, panelH-2*padding-imagePreviewHeader-gapField)
						return s.Of(s.Width(dw), s.Height(dh))
					}))
				case content.err != "":
					fieldNote(content.err, s.Palette.Danger)
				default:
					fieldNote("Loading image…", a.secondaryInk())
				}
			})
		})
	})
}
