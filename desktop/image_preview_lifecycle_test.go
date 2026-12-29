package desktop

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui"
)

func TestImagePreviewUpdatesWithoutReopening(t *testing.T) {
	conv := &conversation{}
	a := &desktop{page: "chat", tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { a.viewRegion("image-preview", a.imagePreviewDialog) }, 640, 400)
	defer tt.Close()
	tt.Frame()
	p := &imagePreview{conversation: conv, Open: openedSurface(), name: "preview.png"}
	a.imagePreview = p
	a.touchUI("image-preview")
	tt.Frame()
	tt.Advance(uikit.OverlayDuration / 2)
	if !tt.Animating() {
		t.Fatal("preview did not fade in")
	}
	tt.Advance(uikit.OverlayDuration)
	p.showBitmap(ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 64, 48))))
	tt.Frame()
	if _, ok := tt.Find(p.content.Peek().sizeLabel); !ok || tt.Animating() {
		t.Fatal("decoded picture should update the mounted preview immediately")
	}
	tt.Resize(520, 360)
	tt.Frame()
	if _, ok := tt.Find(p.name); !ok || tt.Animating() {
		t.Fatal("resize should not reopen the preview")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(uikit.OverlayDuration / 2)
	if a.imagePreview != nil || p.content.Peek().bitmap != nil || !tt.Animating() {
		t.Fatal("Escape should release preview ownership before the fade completes")
	}
}

func TestImageDecodeBudgetAccountsFor16BitPixels(t *testing.T) {
	cfg := image.Config{Width: 4096, Height: 4096, ColorModel: color.NRGBA64Model}
	if err := oversizedImageError(cfg, "png"); err == nil {
		t.Fatal("accepted 128 MiB of pixels above the decode budget")
	}
	cfg.ColorModel = color.NRGBAModel
	if err := oversizedImageError(cfg, "png"); err != nil {
		t.Fatalf("rejected 64 MiB of pixels within the decode budget: %v", err)
	}
}

func TestImagePreviewDecodeBoundsAndInvalidInput(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
		t.Fatal(err)
	}
	a := &desktop{core: &backend.App{}}
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
	for _, tc := range []struct{ limit, width, height int }{{100, 80, 40}, {20, 20, 10}} {
		bitmap, err := a.decodeImagePreviewBitmap("", data, tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := bitmap.Size(); w != tc.width || h != tc.height {
			t.Fatalf("limit %d: got %dx%d, want %dx%d", tc.limit, w, h, tc.width, tc.height)
		}
	}
	if _, err := a.decodeImagePreviewBitmap("", "data:image/png;base64,invalid", 20); err == nil {
		t.Fatal("invalid image was accepted")
	}
}

func TestImagePreviewScalesAndOrientsJPEG(t *testing.T) {
	a := &desktop{core: &backend.App{}}
	data := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(rotatedJPEG(t))
	bitmap, err := a.decodeImagePreviewBitmap("", data, 10)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := bitmap.Size(); w != 5 || h != 10 {
		t.Fatalf("expected upright 5x10 preview, got %dx%d", w, h)
	}
}

func TestAttachmentJPEGOrientationSurvivesCompressionAndRestore(t *testing.T) {
	data := rotatedJPEG(t)
	// Force the upload path to re-encode the JPEG without its EXIF metadata.
	data = append(data, make([]byte, modelImagePassthroughBytes)...)
	prepared := prepareImageData(preparedAttachment{}, data)
	if prepared.input.Error != "" || prepared.preview == nil {
		t.Fatalf("prepare: %s", prepared.input.Error)
	}
	if b := prepared.preview.Bounds(); b.Dx() >= b.Dy() {
		t.Fatalf("composer preview is sideways: %v", b)
	}
	a := &desktop{core: &backend.App{}}
	for _, url := range []string{"data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data), prepared.input.DataURL} {
		bm, restore, err := a.decodeAttachmentBitmap("", url, 10)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := bm.Size(); w != 5 || h != 10 {
			t.Fatalf("sideways thumbnail: %dx%d", w, h)
		}
		restored, err := restore()
		if err != nil {
			t.Fatal(err)
		}
		if b := restored.Bounds(); b.Dx() != 5 || b.Dy() != 10 {
			t.Fatalf("restored thumbnail: %v", b)
		}
		top, _, _, _ := restored.At(2, 1).RGBA()
		bottom, _, _, _ := restored.At(2, 8).RGBA()
		if top <= bottom {
			t.Fatal("JPEG lost its clockwise orientation or content")
		}
	}
}

func TestAttachmentPNGScalingPreservesTransparencyAndContent(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 160, 80))
	for y := range 80 {
		for x := range 160 {
			c := color.NRGBA{R: 240, A: 128}
			if x >= 80 {
				c = color.NRGBA{B: 240, A: 128}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{200, 20} {
		got, err := decodeAttachmentPixels(encoded.Bytes(), limit)
		if err != nil {
			t.Fatal(err)
		}
		w := min(160, limit)
		if got.Bounds().Size() != image.Pt(w, w/2) {
			t.Fatalf("limit %d: unexpected image size %v", limit, got.Bounds())
		}
		// Check image content and alpha semantics, allowing different filters.
		for i, x := range []int{w / 4, 3 * w / 4} {
			r, _, b, a := got.At(x, w/4).RGBA()
			if a == 0 || a == 0xffff || (i == 0 && r <= b) || (i == 1 && b <= r) {
				t.Fatalf("limit %d: lost image content or transparency at %d", limit, x)
			}
		}
	}
	prepared := prepareImageData(preparedAttachment{}, encoded.Bytes())
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
	if prepared.input.Error != "" || prepared.input.DataURL != wantURL || prepared.preview == nil {
		t.Fatal("small PNG did not preserve its original upload bytes and preview")
	}
	if _, err := decodeAttachmentPixels([]byte("invalid image"), 20); err == nil {
		t.Fatal("invalid attachment image was accepted")
	}
}

func TestImagePreviewDecodeWaiterCancels(t *testing.T) {
	slot := make(chan struct{}, 1)
	slot <- struct{}{}
	cancel := make(chan struct{})
	result := make(chan bool, 1)
	go func() { result <- acquireImagePreviewDecode(slot, cancel) }()
	close(cancel)
	select {
	case acquired := <-result:
		if acquired {
			t.Fatal("cancelled preview started decoding")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled preview remained blocked")
	}
	<-slot
	if acquireImagePreviewDecode(slot, cancel) || len(slot) != 0 {
		t.Fatal("cancelled preview retained a decode slot")
	}
	if !acquireImagePreviewDecode(slot, make(chan struct{})) {
		t.Fatal("active preview could not decode")
	}
	<-slot
}
