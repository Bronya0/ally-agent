package desktop

import (
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	backend "ally-dev/internal/app"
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

func TestAttachmentThumbnailRestoresWithoutOriginal(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "ALLY_DATA_DIR"} {
		t.Setenv(key, home)
	}
	a := &desktop{core: backend.NewApp()}
	sessionKey := strings.Repeat("a", 64)
	imageKey := strings.Repeat("b", 32)
	dir := filepath.Join(a.core.AppDataDir(), "generated-images", sessionKey)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, imageKey)
	if err := os.WriteFile(base+".json", []byte(`{"mime":"image/png"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// A colored and a transparent region catch a restore that loses pixels or
	// flattens alpha rather than keeping the original thumbnail.
	pic := image.NewNRGBA(image.Rect(0, 0, 128, 64))
	ink := color.NRGBA{R: 210, G: 52, B: 81, A: 255}
	for y := range 64 {
		for x := range 64 {
			pic.SetNRGBA(x, y, ink)
		}
	}
	original := base + ".png"
	f, err := os.Create(original)
	if err != nil {
		t.Fatal(err)
	}
	encodeErr := png.Encode(f, pic)
	if err := errors.Join(encodeErr, f.Close()); err != nil {
		t.Fatal(err)
	}

	ref := "image:" + sessionKey + "/" + imageKey
	bitmap, restore, err := a.decodeAttachmentBitmap(ref, "", 64)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := bitmap.Size(); w != 64 || h != 32 {
		t.Fatalf("thumbnail size = %dx%d, want 64x32", w, h)
	}
	bitmap.ReleasePixelsWith(restore)
	if err := os.Rename(original, original+".offline"); err != nil {
		t.Fatal(err)
	}

	restored, err := restore()
	if err != nil {
		t.Fatalf("restoring a cached thumbnail opened the unavailable original: %v", err)
	}
	if got := restored.Bounds().Size(); got != (image.Point{X: 64, Y: 32}) {
		t.Fatalf("restored size = %v, want (64, 32)", got)
	}
	if got := color.NRGBAModel.Convert(restored.At(16, 16)); got != ink {
		t.Fatalf("restored pixel = %v, want %v", got, ink)
	}
	if _, _, _, alpha := restored.At(48, 16).RGBA(); alpha != 0 {
		t.Fatalf("restored transparent region has alpha %d", alpha)
	}
}
