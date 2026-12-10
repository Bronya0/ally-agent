// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type imageTestInput struct {
	id      uint64
	name    string
	dataURL string
	size    int
	preview *ui.Bitmap
}
type imageTestResult struct {
	meta    backend.GeneratedImage
	preview *ui.Bitmap
}
type imageModelTest struct {
	model       backend.ModelIdentity
	ratio       string
	prompt      *ui.Signal[string]
	inputs      viewData[[]imageTestInput]
	results     viewData[[]imageTestResult]
	err         viewValue[string]
	busy        viewValue[bool]
	nextInputID uint64
}
type preparedTestInput struct {
	name, dataURL string
	size          int
	preview       image.Image
}

const imageTestMaxBytes = 20 * 1024 * 1024

func readImageTestInputs(paths []string, existingCount, existingBytes int) ([]preparedTestInput, error) {
	if len(paths)+existingCount > 5 {
		return nil, fmt.Errorf("%s", locales.Text("最多添加 5 张图片"))
	}
	out := make([]preparedTestInput, 0, len(paths))
	total := existingBytes
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > int64(imageTestMaxBytes-total) {
			_ = f.Close()
			return nil, fmt.Errorf("%s", locales.Text("图片合计不得超过 20 MiB"))
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(imageTestMaxBytes-total)+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > imageTestMaxBytes {
			return nil, fmt.Errorf("%s", locales.Text("图片合计不得超过 20 MiB"))
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s", locales.Text("图片无法读取或尺寸过大"))
		}
		if err := oversizedImageError(cfg, format); err != nil {
			return nil, err
		}
		typ := ""
		switch format {
		case "png":
			typ = "image/png"
		case "jpeg":
			typ = "image/jpeg"
		case "webp":
			typ = "image/webp"
		default:
			return nil, fmt.Errorf("%s", locales.Text("仅支持 PNG、JPEG 或 WebP"))
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		out = append(out, preparedTestInput{name: filepath.Base(path), size: len(data), dataURL: "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(data), preview: resizeImage(img, 256)})
	}
	return out, nil
}
func (a *desktop) chooseImageTestInputs(s *imageModelsState, t *imageModelTest) {
	if t.busy.Peek() || s.test.Peek() != t {
		return
	}
	t.busy.Set(true)
	inputs := t.inputs.peek()
	count, total := len(inputs), 0
	for _, input := range inputs {
		total += input.size
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: locales.Text("选择参考图片"), Multiple: true, Filters: []mygo.FileFilter{{Name: locales.Text("图片"), Extensions: []string{"png", "jpg", "jpeg", "webp"}}}})
		var prepared []preparedTestInput
		if err == nil && len(paths) > 0 {
			prepared, err = readImageTestInputs(paths, count, total)
		}
		a.win.Update(func() {
			if s.test.Peek() != t {
				return
			}
			t.busy.Set(false)
			if err != nil {
				t.err.Set(err.Error())
				return
			}
			if len(prepared) > 0 {
				next := slices.Clone(t.inputs.peek())
				for _, in := range prepared {
					t.nextInputID++
					next = append(next, imageTestInput{id: t.nextInputID, name: in.name, size: in.size, dataURL: in.dataURL, preview: ui.NewBitmap(in.preview)})
				}
				t.inputs.set(next)
			}
			t.err.Set("")
		})
	}()
}

func (t *imageModelTest) removeInput(id uint64) {
	if t.busy.Peek() {
		return
	}
	previous := t.inputs.peek()
	if i := slices.IndexFunc(previous, func(in imageTestInput) bool { return in.id == id }); i >= 0 {
		t.inputs.set(slices.Delete(slices.Clone(previous), i, i+1))
	}
}

func (a *desktop) runImageModelTest(s *imageModelsState, t *imageModelTest) {
	if t.busy.Peek() || s.busy.Peek() || s.test.Peek() != t {
		return
	}
	prompt := strings.TrimSpace(t.prompt.Peek())
	if prompt == "" || utf8.RuneCountInString(prompt) > 16000 {
		t.err.Set(locales.Text("提示词不能为空，且不能超过 16000 字"))
		return
	}
	inputs := t.inputs.peek()
	images := make([]string, len(inputs))
	for i, in := range inputs {
		images[i] = in.dataURL
	}
	identity := t.model
	ratio := t.ratio
	t.busy.Set(true)
	t.err.Set("")
	go func() {
		// This panel tests an already-saved model; it is not another config writer.
		result, err := a.core.TestImageModel(identity, backend.ImageModelTestRequest{Prompt: prompt, Images: images, AspectRatio: ratio})
		var preview image.Image
		if err == nil {
			data, e := a.core.ReadNativeGeneratedImage(result.Ref)
			if e == nil {
				if cfg, format, e := image.DecodeConfig(bytes.NewReader(data)); e == nil && oversizedImageError(cfg, format) == nil {
					if img, _, e := image.Decode(bytes.NewReader(data)); e == nil {
						preview = resizeImage(img, 512)
					}
				}
			}
		}
		a.win.Update(func() { s.finishTest(t, result, preview, err) })
	}()
}

func (s *imageModelsState) finishTest(t *imageModelTest, result backend.GeneratedImage, preview image.Image, err error) {
	if s.test.Peek() != t {
		return
	}
	t.busy.Set(false)
	if err != nil {
		t.err.Set(err.Error())
		return
	}
	var bm *ui.Bitmap
	if preview != nil {
		bm = ui.NewBitmap(preview)
	}
	previous := t.results.peek()
	next := append([]imageTestResult{{meta: result, preview: bm}}, previous[:min(len(previous), 19)]...)
	t.results.set(next)
}
