package desktop

import (
	"errors"
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAttachmentCompletionBalancesEverySuccessExit(t *testing.T) {
	for _, state := range []string{"visible", "hidden", "closing", "stale", "released"} {
		t.Run(state, func(t *testing.T) {
			conv := &conversation{ID: "session", AttachmentImageJobs: 1,
				AttachmentImages: map[string]*ui.Bitmap{}, AttachmentImageVersions: map[string]uint64{"image": 1}}
			a := &desktop{attachmentImageCacheSessions: []string{conv.ID}, attachmentImageJobSessions: map[*conversation]struct{}{conv: {}}}
			switch state {
			case "hidden":
				a.mainWindowHidden = true
			case "closing":
				a.closing = true
			case "stale":
				conv.AttachmentImageVersions["image"] = 2
			case "released":
				conv.AttachmentImages = nil
			}
			bm := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
			defer bm.ReleasePixels()
			a.completeAttachmentImage(conv, "image", 1, bm, nil, nil)
			if conv.AttachmentImageJobs != 0 || len(a.attachmentImageJobSessions) != 0 || conv.AttachmentImageVersions != nil {
				t.Fatal("completed decode retained a job or session registration")
			}
			if state == "visible" && conv.AttachmentImages["image"] != bm {
				t.Fatal("successful bitmap not cached")
			}
			a.releaseAttachmentImages(conv)
			if conv.AttachmentImages != nil {
				t.Fatal("completed job prevents cache release")
			}
		})
	}
}

func TestSentAttachmentUpdatesMountedTile(t *testing.T) {
	const id = "new-image"
	msg := map[string]any{"role": "user", "attachments": []any{
		map[string]any{"id": id, "kind": "image", "name": "photo.png"},
	}}
	conv := &conversation{ID: "visible", Messages: []map[string]any{msg}, AttachmentImageJobs: 1,
		AttachmentImages: map[string]*ui.Bitmap{}, AttachmentImageVersions: map[string]uint64{id: 1}}
	a := &desktop{tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { a.messageAttachments(conv, msg) }, 400, 200)
	t.Cleanup(tt.Close)
	if _, ok := tt.AccessByRole(ui.RoleImage, ""); ok {
		t.Fatal("attachment was already showing an image before decode")
	}

	bm := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 64, 48)))
	a.completeAttachmentImage(conv, id, 1, bm, nil, nil)
	tt.Frame()
	if img, ok := tt.AccessByRole(ui.RoleImage, ""); !ok || img.Offscreen {
		t.Fatal("decoded thumbnail did not replace the placeholder in the mounted tile")
	}

	a.releaseAttachmentImages(conv)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleImage, ""); ok {
		t.Fatal("tile still showed a released thumbnail")
	}

	ensureAttachmentMaps(conv)
	conv.AttachmentImageJobs = 1
	conv.AttachmentImageVersions[id] = 1
	decodeErr := errors.New("test decode error")
	a.completeAttachmentImage(conv, id, 1, nil, nil, decodeErr)
	tt.Frame()
	if !tt.HasText(decodeErr.Error()) {
		t.Fatal("tile did not show the decode error")
	}
}

func TestAttachmentDeduplicatesOnlyCurrentSource(t *testing.T) {
	c := &conversation{ID: "visible"}
	a := &desktop{attachmentImageCacheSessions: []string{c.ID}}
	old := c.beginThumbnail("image", "old", "")
	if old == 0 || c.beginThumbnail("image", "old", "") != 0 || c.AttachmentImageJobs != 1 {
		t.Fatal("duplicate decode was queued")
	}
	current := c.beginThumbnail("image", "new", "")
	if current == 0 || current == old || c.AttachmentImageJobs != 2 {
		t.Fatal("replacement decode was suppressed")
	}
	fresh := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	defer fresh.ReleasePixels()
	a.completeAttachmentImage(c, "image", current, fresh, nil, nil)
	a.completeAttachmentImage(c, "image", old, nil, nil, nil)
	if c.AttachmentImages["image"] != fresh || c.AttachmentImageJobs != 0 || len(c.attachmentDecodes) != 0 {
		t.Fatal("stale completion replaced the image or retained a job")
	}
}
