// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const maxAttachments = 8
const maxAttachmentTextBytes = 200 * 1024
const maxModelImageBytes = 5 * 1024 * 1024
const maxOriginalImageBytes = 64 * 1024 * 1024
const maxAttachmentImageCacheSessions = 2

// Limits for a picture that goes to a model. Encoding happens here because a
// native build has no web frontend to do it. 2048 is more than a provider charges
// for: anything past 1568 on the long edge is downscaled by the provider anyway, and
// a 2048px screenshot is tiled into several blocks and billed for each.
const (
	modelImageMaxEdge = 1568
	// modelImageJPEGQuality: 0.7 keeps a re-encoded screenshot readable.
	modelImageJPEGQuality = 70
	// modelImagePassthroughBytes: under this, a picture already in a model-native
	// format is sent untouched, so a small icon is not re-compressed for nothing.
	// Above it, or above modelImageMaxEdge in pixels, it is re-encoded.
	modelImagePassthroughBytes = 256 * 1024
)

var textAttachmentExt = map[string]bool{}

func init() {
	for _, ext := range strings.Fields("txt md markdown json jsonl xml html htm css js mjs cjs ts tsx jsx vue go py java c cc cpp h hpp cs rs rb php sh bash zsh ps1 bat cmd sql yaml yml toml ini env log csv tsv") {
		textAttachmentExt["."+ext] = true
	}
}

type preparedAttachment struct {
	input   backend.AttachmentInput
	preview image.Image
}

// attachmentDisplayRows mirrors AttachmentInput's JSON shape without
// serializing and decoding DataURL (which may contain several megabytes of
// base64 image data) just to obtain UI maps.
func attachmentDisplayRows(inputs []backend.AttachmentInput) []any {
	if len(inputs) == 0 {
		return nil
	}
	rows := make([]any, 0, len(inputs))
	for _, input := range inputs {
		row := make(map[string]any, 12)
		if input.ID != "" {
			row["id"] = input.ID
		}
		row["name"] = input.Name
		if input.Type != "" {
			row["type"] = input.Type
		}
		if input.Size != 0 {
			row["size"] = float64(input.Size)
		}
		if input.Kind != "" {
			row["kind"] = input.Kind
		}
		if input.DataURL != "" {
			row["dataUrl"] = input.DataURL
		}
		if input.ImageRef != "" {
			row["imageRef"] = input.ImageRef
		}
		if input.Text != "" {
			row["text"] = input.Text
		}
		if input.Truncated {
			row["truncated"] = true
		}
		if input.Error != "" {
			row["error"] = input.Error
		}
		if input.FilePath != "" {
			row["filePath"] = input.FilePath
		}
		rows = append(rows, row)
	}
	return rows
}

// prepareAttachment runs off the UI thread and only reads a bounded amount of
// each chosen file. Errors remain visible on the attachment card and are also
// passed to the backend, matching the original frontend's contract.
func prepareAttachment(path string) preparedAttachment {
	att := backend.AttachmentInput{ID: uuid.NewString(), Name: filepath.Base(path), FilePath: path}
	result := preparedAttachment{input: att}
	f, err := os.Open(path)
	if err != nil {
		result.input.Error = err.Error()
		return result
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		result.input.Error = err.Error()
		return result
	}
	if !info.Mode().IsRegular() {
		result.input.Error = locales.Text("请选择普通文件")
		return result
	}
	result.input.Size = info.Size()
	ext := strings.ToLower(filepath.Ext(path))
	typ := mime.TypeByExtension(ext)
	if i := strings.IndexByte(typ, ';'); i >= 0 {
		typ = typ[:i]
	}
	result.input.Type = typ
	isImage := strings.HasPrefix(typ, "image/") || ext == ".webp" || ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif"
	if isImage {
		result.input.Kind = "image"
		if info.Size() > maxOriginalImageBytes {
			result.input.Error = locales.Text("图片过大，无法读取（上限 64 MB）")
			return result
		}
		data, err := io.ReadAll(io.LimitReader(f, maxOriginalImageBytes+1))
		if err != nil {
			result.input.Error = err.Error()
			return result
		}
		return prepareImageData(result, data)
	}
	if textAttachmentExt[ext] || strings.HasPrefix(typ, "text/") || strings.HasSuffix(typ, "+json") || strings.HasSuffix(typ, "+xml") || typ == "application/json" || typ == "application/xml" {
		result.input.Kind = "text"
		if info.Size() > maxAttachmentTextBytes {
			result.input.Truncated = true
			result.input.Error = locales.Text("文本附件超过 200 KB，无法发送")
			return result
		}
		data, err := io.ReadAll(io.LimitReader(f, maxAttachmentTextBytes+1))
		if err != nil {
			result.input.Error = err.Error()
			return result
		}
		if !utf8.Valid(data) {
			result.input.Error = locales.Text("文本不是有效的 UTF-8 编码")
			return result
		}
		result.input.Text = string(data)
		return result
	}
	result.input.Kind = "file"
	result.input.Error = locales.Text("暂不支持此类型的附件；请选择图片或文本文件")
	return result
}
func prepareImageData(result preparedAttachment, data []byte) preparedAttachment {
	if len(data) > maxOriginalImageBytes {
		result.input.Error = locales.Text("图片过大，无法读取（上限 64 MB）")
		return result
	}
	var typ string
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		result.input.Error = locales.Text("无法读取图片：") + err.Error()
		return result
	}
	if e := oversizedImageError(cfg, format); e != nil {
		result.input.Error = e.Error()
		return result
	}
	img, err := decodeAttachmentPixels(data, modelImageMaxEdge)
	if err != nil {
		result.input.Error = locales.Text("无法读取图片：") + err.Error()
		return result
	}
	result.preview = resizeImage(img, attachmentChipEdge)
	switch format {
	case "jpeg":
		typ = "image/jpeg"
	case "png":
		typ = "image/png"
	case "webp":
		typ = "image/webp"
	default:
		typ = ""
	}
	// A flat screenshot compresses to well under 256kB as PNG, so the byte count
	// alone let a 3000×2000 paste through at full size: the pixel edge has to be
	// checked as well, or the model is billed for a picture nobody displays bigger
	// than a few hundred DIPs.
	if typ == "" || len(data) > modelImagePassthroughBytes || max(cfg.Width, cfg.Height) > modelImageMaxEdge {
		var out bytes.Buffer
		err = jpeg.Encode(&out, opaqueOnWhite(img), &jpeg.Options{Quality: modelImageJPEGQuality})
		if err != nil {
			result.input.Error = locales.Text("图片转换失败：") + err.Error()
			return result
		}
		data = out.Bytes()
		typ = "image/jpeg"
	}
	if len(data) > maxModelImageBytes {
		result.input.Error = locales.Text("压缩后的图片超过 5 MB，无法发送")
		return result
	}
	result.input.DataURL = "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(data)
	return result
}

// decodeAttachmentPixels runs on a worker after the header budget check.
// JPEG must be upright before re-encoding strips EXIF. Draw only the bounded
// bitmap to obtain the pixels needed by the upload and thumbnail encoders.
func decodeAttachmentPixels(data []byte, limit int) (image.Image, error) {
	if bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		bm, err := ui.DecodeBitmapScaled(data, limit)
		if err != nil {
			return nil, err
		}
		w, h := bm.Size()
		return ui.RenderDraw(w, h, 1, func(p *ui.Painter, r ui.Rect) { p.Image(bm, r, ui.Contain) }), nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return resizeImage(img, limit), nil
}

// opaqueOnWhite flattens a bounded image onto white. JPEG has no
// alpha channel and Go's encoder writes a transparent pixel as black, so a
// transparent PNG (an icon, a screenshot with rounded corners) would reach the
// model as a dark block.
func opaqueOnWhite(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for i := 0; i < len(dst.Pix); i += 4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = 0xff, 0xff, 0xff, 0xff
	}
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
	return dst
}

func resizeImage(src image.Image, limit int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= limit && h <= limit {
		return src
	}
	if w >= h {
		h = max(1, h*limit/w)
		w = limit
	} else {
		w = max(1, w*limit/h)
		h = limit
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// Catmull-Rom allocates width * sourceHeight * 32 bytes of scratch,
	// even for a small thumbnail. ApproxBiLinear writes the bounded output
	// directly and preserves alpha, which RenderDraw composites away.
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

// decodeBudgetBytes is the memory one decode may hold, which keeps it inside
// the app's soft limit (320 MB over a live heap of about 130 MB): a picture
// larger than this would drive the runtime into constant collection just to be
// thrown away.
const decodeBudgetBytes = 100 << 20

// oversizedImageError returns why a picture of cfg in format must not be
// decoded, or nil when it may be: callers check the header first, since
// decoding is what costs. Decoded formats hold different bytes a pixel: a
// JPEG's YCbCr about 1.5 (measured 68 MB for 48 MP), an RGBA one 4, so the cap
// by pixels follows the format rather than rejecting large photos outright.
func oversizedImageError(cfg image.Config, format string) error {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("%s", locales.Text("图片尺寸无效"))
	}
	bytesPerPixel := int64(4)
	if format == "jpeg" && cfg.ColorModel != color.CMYKModel {
		bytesPerPixel = 2
	}
	switch cfg.ColorModel {
	case color.Gray16Model, color.RGBA64Model, color.NRGBA64Model:
		// A PNG transparency chunk can expand Gray16 to NRGBA64.
		bytesPerPixel = 8
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	limit := int64(decodeBudgetBytes) / bytesPerPixel
	if pixels <= limit {
		return nil
	}
	return fmt.Errorf(locales.Text("图片过大（%d 万像素），请先裁剪或缩小后再发送"), pixels/10000)
}

// Called only after AttachmentLoading is set on the UI thread.
func (a *desktop) prepareAttachmentPaths(t *conversation, paths []string) {
	prepared := make([]preparedAttachment, 0, min(len(paths), maxAttachments))
	for _, p := range paths {
		if len(prepared) >= maxAttachments {
			break
		}
		prepared = append(prepared, prepareAttachment(p))
	}
	a.win.Update(func() { a.finishAttachments(t, prepared, len(paths)) })
}
func (a *desktop) dropAttachments(t *conversation, paths []string) {
	if !canAddAttachments(t, a.closing) {
		if t != nil && t.AttachmentLoading && len(paths) > 0 {
			a.notify(locales.Text("附件仍在准备，请稍后重新拖入"))
		}
		return
	}
	t.AttachmentLoading = true
	t.publishActivity()
	copyPaths := append([]string(nil), paths...)
	go a.prepareAttachmentPaths(t, copyPaths)
}

// clipboardImage returns the image on the clipboard as PNG, or nil when it holds
// none. A screenshot lands on the pasteboard as TIFF, which the platform reader
// converts; reading through the view's services keeps the Tester's clipboard
// working and never touches the real one in tests.
func clipboardImage(services *ui.Context) []byte {
	for _, item := range services.Clipboard().Data(transfer.PNG).Items() {
		if data, err := item.Read(transfer.PNG); err == nil && len(data) > 0 {
			return data
		}
	}
	return nil
}

// canAddAttachments reports whether the conversation can take one more
// attachment. Pending attachments belong to the next message, which a run does
// not touch, so a reply streaming in does not block one: typing stays open while
// a run goes on, and so does pasting the screenshot that goes with it. A second
// attachment waits for the one being prepared, as the loader is one at a time.
func canAddAttachments(t *conversation, closing bool) bool {
	return t != nil && !t.AttachmentLoading && !closing
}

// pasteImageFromClipboard turns an image on the clipboard into a pending
// attachment and reports whether it took the paste, leaving pastes without an
// image to the editor. Windows and Linux report Cmd+V as a key the input sees,
// macOS as the Edit menu's paste command, so both routes call this.
func (a *desktop) pasteImageFromClipboard(services *ui.Context, t *conversation) (bool, string) {
	if t == nil || a.closing {
		return false, ""
	}
	data := clipboardImage(services)
	if len(data) == 0 {
		return false, ""
	}
	if t.AttachmentLoading {
		a.notify(locales.Text("附件仍在准备，请稍后重新粘贴图片"))
		return true, ""
	}
	if len(t.PendingAttachments) >= maxAttachments {
		a.notify(locales.Text("每条消息最多添加 8 个附件"))
		return true, ""
	}
	return true, a.pasteAttachment(t, data)
}

func (a *desktop) pasteAttachment(t *conversation, data []byte) string {
	if !canAddAttachments(t, a.closing) {
		return ""
	}
	t.AttachmentLoading = true
	t.publishActivity()
	name := nextPastedImageName(t.PendingAttachments)
	go func() {
		input := backend.AttachmentInput{ID: uuid.NewString(), Name: name, Type: "image/png", Kind: "image", Size: int64(len(data))}
		prepared := prepareImageData(preparedAttachment{input: input}, data)
		a.win.Update(func() { a.finishAttachments(t, []preparedAttachment{prepared}, 1) })
	}()
	return name
}

func nextPastedImageName(attachments []backend.AttachmentInput) string {
	for n := 1; ; n++ {
		name := fmt.Sprintf("img-%d.png", n)
		if !slices.ContainsFunc(attachments, func(att backend.AttachmentInput) bool {
			return strings.EqualFold(att.Name, name)
		}) {
			return name
		}
	}
}

// pasteImageText puts the pasted image's name at the caret as a word of its
// own: the name is part of what the user writes, so it must not run into the
// text on either side. An existing space is not doubled, and the name always
// leaves one after it for whatever is typed next.
func pasteImageText(draft string, start, end int, name string) string {
	text := []rune(draft)
	start = min(max(start, 0), len(text))
	end = min(max(end, start), len(text))
	var b strings.Builder
	if start > 0 && !unicode.IsSpace(text[start-1]) {
		b.WriteByte(' ')
	}
	b.WriteString(name)
	if end >= len(text) || !unicode.IsSpace(text[end]) {
		b.WriteByte(' ')
	}
	return b.String()
}

func (a *desktop) finishAttachments(t *conversation, prepared []preparedAttachment, count int) {
	t.AttachmentLoading = false
	defer t.publishActivity()
	if a.closing {
		return
	}
	for _, p := range prepared {
		if len(t.PendingAttachments) >= maxAttachments {
			a.notify(locales.Text("每条消息最多添加 8 个附件"))
			break
		}
		t.PendingAttachments = append(t.PendingAttachments, p.input)
		if p.preview != nil {
			if t.PendingAttachmentImages == nil {
				t.PendingAttachmentImages = map[string]*ui.Bitmap{}
			}
			t.PendingAttachmentImages[p.input.ID] = ui.NewBitmap(p.preview)
		}
		if p.input.Error != "" {
			a.notify(p.input.Error)
		}
	}
	if count > maxAttachments {
		a.notify(locales.Text("每条消息最多添加 8 个附件"))
	}
}

// loadSentAttachmentImages loads the transcript's own copy of the pictures a
// just-sent message carries. The composer's chips are 256px copies for a 36×32
// slot and go with the message, so a tile never draws one and an open preview is
// never left with it.
func (a *desktop) loadSentAttachmentImages(t *conversation, inputs []backend.AttachmentInput) {
	for _, input := range inputs {
		if input.Kind == "image" {
			a.loadAttachmentImage(t, input.ID, input.ImageRef, input.DataURL)
		}
	}
}

func ensureAttachmentMaps(t *conversation) {
	if t.AttachmentImages == nil {
		t.AttachmentImages = map[string]*ui.Bitmap{}
	}
	if t.AttachmentImageVersions == nil {
		t.AttachmentImageVersions = map[string]uint64{}
	}
}

// activateTab keeps decoded attachment bitmaps for only the active and most
// recently used chat. Message references remain in the transcript, so an
// evicted preview can be reconstructed when that tab is selected again.
func (a *desktop) activateTab(index int) {
	defer a.publishRoute()
	if index < 0 || index >= len(a.tabs) {
		return
	}
	a.beginSessionNavigation()
	previous := a.current()
	next := a.tabs[index]
	if previous != nil && previous != next {
		if previous.UI != nil {
			previous.UI.historyRecall = false
		}
		scope := editorScopeForTab(previous)
		if state := a.editorStates[scope.key()]; state != nil && state.PreviewGroupSet {
			if file := a.editorDocument(scope, state.PreviewFile); file != nil && workspaceFileKindForPath(file.Path).hasMediaPlayer() {
				a.pauseWorkspaceMediaPreview(scope, file)
			}
		}
		a.dropWorkspaceOfficePreviews(scope)
		a.hideFilePreview()
		a.clearFileInfo()
		a.closeFilePrompt()
		// The ordinary folder tree is shared by design, but a transient
		// search must not replace it in a different tab of the same folder.
		if sameWorkspace(previous.Workspace, next.Workspace) && a.filesF.Search.Query != "" {
			a.resetFileSearch()
		}
		a.touchAttachmentImageCache(previous.ID)
	}
	a.active = index
	a.syncTaskActivity(next)
	a.rememberWorkspace(next.Workspace)
	a.revealRailGroup(next.Workspace)
	a.selectFileTree(next.Workspace)
	if a.explorer {
		a.retainDocumentPreviews(editorScopeForTab(next))
	}
	a.selectSkillWorkspace(next.Workspace)
	a.ensureSSHWorkspaceLoaded(next.Workspace)
	a.touchAttachmentImageCache(next.ID)
	a.trimAttachmentImageCache()
	a.restoreAttachmentImages(next)
	a.refreshDirtyDraftFooter()
	if a.win != nil {
		a.syncMediaOptions(a.activeFile())
	}
}

func (a *desktop) restoreAttachmentImages(t *conversation) {
	if t == nil || a.win == nil || a.closing || a.mainWindowHidden || a.page != "chat" || a.current() != t || t.AttachmentImageJobs > 0 {
		return
	}
	if t.AttachmentImages != nil && !t.AttachmentImagesNeedReload {
		return
	}
	a.releaseAttachmentImages(t)
	t.AttachmentImagesNeedReload = false
	a.loadSessionAttachmentImages(t, func(id, ref, dataURL string) { a.loadAttachmentImage(t, id, ref, dataURL) })
}

func (a *desktop) touchAttachmentImageCache(sessionID string) {
	if sessionID == "" {
		return
	}
	order := a.attachmentImageCacheSessions
	for i, id := range order {
		if id == sessionID {
			copy(order[i:], order[i+1:])
			order = order[:len(order)-1]
			break
		}
	}
	a.attachmentImageCacheSessions = append(order, sessionID)
}

func (a *desktop) forgetAttachmentImageCache(sessionID string) {
	order := a.attachmentImageCacheSessions
	for i, id := range order {
		if id == sessionID {
			copy(order[i:], order[i+1:])
			a.attachmentImageCacheSessions = order[:len(order)-1]
			return
		}
	}
}

func (a *desktop) trimAttachmentImageCache() {
	order := a.attachmentImageCacheSessions
	if len(order) > maxAttachmentImageCacheSessions {
		order = order[len(order)-maxAttachmentImageCacheSessions:]
		a.attachmentImageCacheSessions = order
	}
	keep := make(map[string]struct{}, len(order))
	for _, id := range order {
		keep[id] = struct{}{}
	}
	seen := make(map[*conversation]struct{}, len(a.tabs)+len(a.openSessions)+len(a.attachmentImageJobSessions))
	releaseIfStale := func(t *conversation) {
		if t == nil || t.AttachmentImages == nil {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		if _, ok := keep[t.ID]; !ok {
			a.releaseAttachmentImages(t)
		}
	}
	for _, t := range a.tabs {
		releaseIfStale(t)
	}
	for _, t := range a.openSessions {
		releaseIfStale(t)
	}
	// A session can be dropped from history before its queued job completes.
	// The job registry is still an owner until the final callback.
	for t := range a.attachmentImageJobSessions {
		releaseIfStale(t)
	}
}

func (a *desktop) releaseAttachmentImages(t *conversation) {
	if t == nil {
		return
	}
	// Stop queued full-size decodes immediately when the cache is evicted.
	// Keep generation counters until every already-running callback returns;
	// a reopened tab waits for those jobs before scheduling its fresh batch.
	t.AttachmentImagesNeedReload = true
	t.cancelAttachmentDecodes()
	hadThumbnails := len(t.AttachmentImages) != 0
	t.AttachmentImages = nil
	if t.AttachmentImageJobs == 0 {
		t.AttachmentImageVersions = nil
	}
	if hadThumbnails {
		t.publishAttachmentTiles()
	}
}

// discardAttachmentImagesOnShutdown releases caches even when a decode job is
// still waiting to publish its completion through Window.Update. The window is
// about to close, so those callbacks may never run and no result can be shown.
func (a *desktop) discardAttachmentImagesOnShutdown() {
	seen := make(map[*conversation]struct{}, len(a.tabs)+len(a.openSessions)+len(a.attachmentImageJobSessions))
	discard := func(t *conversation) {
		if t == nil {
			return
		}
		if _, exists := seen[t]; exists {
			return
		}
		seen[t] = struct{}{}
		t.AttachmentImages = nil
		t.PendingAttachmentImages = nil
		t.AttachmentImageVersions = nil
		t.cancelAttachmentDecodes()
		t.AttachmentImageJobs = 0
		t.AttachmentImagesNeedReload = false
	}
	for _, t := range a.tabs {
		discard(t)
	}
	for _, t := range a.openSessions {
		discard(t)
	}
	for t := range a.attachmentImageJobSessions {
		discard(t)
	}
	a.attachmentImageCacheSessions = nil
	a.attachmentImageJobSessions = nil
	a.closeImagePreview()
}

func (a *desktop) shouldCacheAttachmentImages(t *conversation) bool {
	if t == nil || a.mainWindowHidden {
		return false
	}
	if a.current() == t {
		return true
	}
	for _, id := range a.attachmentImageCacheSessions {
		if id == t.ID {
			return true
		}
	}
	return false
}

func (a *desktop) finishAttachmentImageJob(t *conversation) {
	if t.AttachmentImageJobs > 0 {
		t.AttachmentImageJobs--
	}
	if t.AttachmentImageJobs == 0 {
		delete(a.attachmentImageJobSessions, t)
		// All result and completion callbacks have run, so no in-flight decode
		// can still depend on these generation numbers. Reset them between batches.
		t.AttachmentImageVersions = nil
		t.attachmentDecodes = nil
		if !a.shouldCacheAttachmentImages(t) {
			a.releaseAttachmentImages(t)
		} else if t.AttachmentImagesNeedReload {
			a.restoreAttachmentImages(t)
		}
	}
}
func (a *desktop) pendingAttachmentRow(t *conversation) {
	uikit.ChipLane(nil, func() {
		for _, att := range t.PendingAttachments {
			uikit.AttachmentChip(uikit.AttachmentChipOptions{
				Key: att.ID, Label: locales.Text("待发送附件 ") + att.Name,
				Name: att.Name, Error: att.Error,
				Bitmap:    t.PendingAttachmentImages[att.ID],
				RemoveKey: "attach-remove-" + att.ID, RemoveLabel: locales.Text("移除 ") + att.Name,
				RemoveIcon: iconImage("close"), OnRemove: func() {
					for i, item := range t.PendingAttachments {
						if item.ID == att.ID {
							t.PendingAttachments = slices.Delete(t.PendingAttachments, i, i+1)
							t.publishActivity()
							delete(t.PendingAttachmentImages, att.ID)
							break
						}
					}
				},
			})
		}
	})
}
func messageAttachmentList(m map[string]any) []map[string]any {
	raw, ok := m["attachments"].([]any)
	if !ok {
		return nil
	}
	list := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if att, ok := v.(map[string]any); ok {
			list = append(list, att)
		}
	}
	return list
}

func messageAttachmentCount(m map[string]any) int {
	switch raw := m["attachments"].(type) {
	case []any:
		count := 0
		for _, item := range raw {
			if _, ok := item.(map[string]any); ok {
				count++
			}
		}
		return count
	case []map[string]any:
		return len(raw)
	default:
		return 0
	}
}

// Message images are capped in DIPs. A pasted screenshot arrives at its pixel
// size — on a HiDPI screen that is twice the window wide — and the transcript
// used to draw it FillWidth at a fixed 300 height, which Fit(Contain) then blew
// up to the full column. One image gets the larger box, several share a
// thumbnail row, and a click opens the picture in the full-window preview (see
// imagePreview). The box is computed from the picture here, never enlarged past
// it.
const (
	attachmentLoneW  float32 = 460
	attachmentLoneH  float32 = 340
	attachmentThumbW float32 = 220
	attachmentThumbH float32 = 150
	// attachmentChipEdge is the longer edge of the copy the composer draws in its
	// 36×32 pending chip. It is never the message's copy: a tile or an open preview
	// loading it would show a 256px picture.
	attachmentChipEdge = 256
	// attachmentThumbEdge is the longer edge of the copy a message keeps; only an
	// open preview decodes a larger one.
	attachmentThumbEdge = 1024
)

// fitBox scales w×h into maxW×maxH keeping the ratio, and never scales up: a small
// picture paints at its own size, in the transcript and in a full-window preview.
func fitBox(w, h, maxW, maxH float32) (float32, float32) {
	if w <= 0 || h <= 0 {
		return maxW, maxH
	}
	s := min(1, maxW/w, maxH/h)
	return max(1, float32(math.Round(float64(w*s)))), max(1, float32(math.Round(float64(h*s))))
}

func (a *desktop) messageAttachments(t *conversation, m map[string]any) {
	count := messageAttachmentCount(m)
	if count == 0 {
		return
	}
	// Several images wrap into rows of thumbnails; a single one may be larger.
	lone := count == 1
	ui.Row().Style(style.Gap(gapInline), style.Wrap(true), style.Align(style.Start)).Children(func() {
		switch raw := m["attachments"].(type) {
		case []any:
			for _, item := range raw {
				if att, ok := item.(map[string]any); ok {
					a.messageAttachmentTile(t, att, lone)
				}
			}
		case []map[string]any:
			for _, att := range raw {
				a.messageAttachmentTile(t, att, lone)
			}
		}
	})
}

// The bounded bitmap cache and attachment maps stay authoritative. The signal
// notifies the mounted tiles, and each tile only rebuilds if its own data changed.
func (t *conversation) publishAttachmentTiles() {
	if t.UI != nil && t.UI.attachmentRevision != nil {
		t.UI.attachmentRevision.Update(func(rev uint64) uint64 { return rev + 1 })
	}
}

// attachmentIsToolImage reports images produced by tools, including rows saved
// before the explicit mark existed.
func attachmentIsToolImage(att map[string]any) bool {
	return boolOf(att, "toolImage") || boolOf(att, "generated") || strings.HasSuffix(str(att, "id"), "-image")
}

type attachmentTileState struct {
	bitmap   *ui.Bitmap
	ref, err string
	hasImage bool
}

func (a *desktop) messageAttachmentTile(t *conversation, att map[string]any, lone bool) {
	id := str(att, "id")
	name := str(att, "name")
	if name == "" {
		name = locales.Text("图片")
	}
	maxW, maxH := attachmentThumbW, attachmentThumbH
	if lone {
		maxW, maxH = attachmentLoneW, attachmentLoneH
	}
	st := t.uiState()
	if st.attachmentRevision == nil {
		st.attachmentRevision = ui.NewSignal(uint64(0))
	}
	ui.Column().Key("attachment-"+id).Style(style.Gap(5), style.NoShrink(true), style.MinWidth(0), style.MaxWidth(style.Percent(100))).Children(func() {
		ui.DynamicOn(func() attachmentTileState {
			st.attachmentRevision.Get()
			return attachmentTileState{
				bitmap:   t.AttachmentImages[id],
				ref:      str(att, "imageRef"),
				err:      str(att, "error"),
				hasImage: attachmentHasImage(att),
			}
		}, func(state attachmentTileState) {
			switch bm := state.bitmap; {
			case bm != nil:
				w, h := bm.Size()
				dw, dh := fitBox(float32(w), float32(h), maxW, maxH)
				tip := fmt.Sprintf("%s\n%d×%d", name, w, h) + locales.Text(" · 点击放大")
				if attachmentIsToolImage(att) {
					tip = fmt.Sprintf("%d×%d", w, h) + locales.Text(" · 点击放大")
				}

				uikit.Tooltip(ui.Image(bm).Fit(ui.Contain).Style(style.Width(dw), style.Height(dh), style.MaxWidth(style.Percent(100)), style.Cursor(style.CursorPointer)), tip).
					OnClick(func() { a.openImagePreview(t, att) })
			case state.hasImage && state.err == "":
				ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
					fieldNote("Loading image…", a.secondaryInk())
					flat(locales.Text("加载图片")).OnClick(func() {
						if a.core != nil && a.win != nil {
							a.loadAttachmentImage(t, id, str(att, "imageRef"), str(att, "dataUrl"))
						}
					})
				})
			}
			ui.Row().Style(style.Gap(gapTight), style.Align(style.Center), style.MinWidth(0), style.MaxWidth(maxW)).Children(func() {
				if !attachmentIsToolImage(att) {
					ui.Text(name).Style(style.FontSize(fsAux), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)).TooltipTruncated()
				}
				if !state.hasImage {
					if size := int64(num(att, "size")); size > 0 {
						ui.Text(fmtBytes(size)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.LineHeight(1.45), style.NoShrink(true))
					}
				}

				if err := state.err; err != "" {
					ui.Text(err).Style(style.FontSize(fsAux), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)).TooltipTruncated()
				}
				if ref := state.ref; ref != "" {
					mutedIconAction("attachment-save-"+id, locales.Text("保存图片"), "download", 18, func() {
						a.job(func() error {
							path, err := a.core.ExportGeneratedImage(ref)
							if err == nil && path != "" {
								a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
							}
							return err
						})
					})
				}
			})
		})
	})
}

// attachmentHasImage reports whether a tile has a picture to load: only image
// attachments carry one, so a text file must not wait for a decode.
func attachmentHasImage(att map[string]any) bool {
	if kind := str(att, "kind"); kind != "" {
		return kind == "image"
	}
	// Rows saved before "kind" was recorded still carry their picture source.
	return str(att, "dataUrl") != "" || str(att, "imageRef") != ""
}
func (a *desktop) recordAttachmentReference(t *conversation, p map[string]any) {
	for i := len(t.Messages) - 1; i >= 0; i-- {
		for _, att := range messageAttachmentList(t.Messages[i]) {
			if str(att, "id") == str(p, "id") {
				att["imageRef"] = str(p, "imageRef")
				att["url"] = str(p, "url")
				t.publishAttachmentTiles()
				return
			}
		}
	}
}
func (a *desktop) recordGeneratedImage(t *conversation, p map[string]any) {
	id := str(p, "id")
	if id == "" {
		return
	}
	var m map[string]any
	if !t.startsAssistantRow() {
		m = t.Messages[len(t.Messages)-1]
	} else {
		invalidateChatSearch(t)
		m = map[string]any{"role": "assistant", "content": ""}
		t.Messages = append(t.Messages, m)
	}
	var att map[string]any
	for _, item := range messageAttachmentList(m) {
		if str(item, "id") == id {
			att = item
			break
		}
	}
	if att == nil {
		att = map[string]any{"id": id, "name": locales.Text("生成的图片"), "kind": "image", "generated": true, "toolImage": true}
		m["attachments"] = appendAttachment(m["attachments"], att)
		// The row draws an image now, where a text-only row may draw nothing.
		t.markHistory()
	}
	att["imageRef"] = str(p, "imageRef")
	att["url"] = str(p, "url")
	att["type"] = str(p, "mimeType")
	att["error"] = str(p, "error")
	if ref := str(p, "imageRef"); ref != "" {
		att["dataUrl"] = ""
		a.loadAttachmentImage(t, id, ref, "")
	} else if data := str(p, "dataUrl"); data != "" {
		att["dataUrl"] = data
		a.loadAttachmentImage(t, id, "", data)
	}
}
func appendAttachment(v any, att map[string]any) []any {
	items, _ := v.([]any)
	return append(items, att)
}
func (a *desktop) loadSessionAttachmentImages(t *conversation, load func(id, ref, dataURL string)) {
	imageCount := 0
	for n := len(t.Messages) - 1; n >= max(0, len(t.Messages)-140); n-- {
		m := t.Messages[n]
		if toolKind(str(m, "name")) == "render_html" {
			continue
		}
		if imageCount >= 24 {
			continue
		}
		if len(messageAttachmentList(m)) == 0 {
			name := toolKind(str(m, "name"))
			if name == "screenshot" || name == "image_generate" || name == "image_edit" {
				imageCount++
			}
			a.attachToolImage(t, m)
			continue
		}
		for _, att := range messageAttachmentList(m) {
			id := str(att, "id")
			ref, dataURL := str(att, "imageRef"), str(att, "dataUrl")
			if id != "" && attachmentHasImage(att) && (ref != "" || dataURL != "") && imageCount < 24 {
				imageCount++
				load(id, ref, dataURL)
			}
		}
	}
}

// Bound concurrent full-size decodes across conversations during restoration.
var thumbnailSlots = make(chan struct{}, 2)

type attachmentSource struct {
	ref, dataURL string
	cancel       chan struct{}
}

// Only the UI thread owns the source map and closes channels. Workers keep
// their individual channel and never read the mutable conversation maps.
func (t *conversation) cancelAttachmentDecode(id string) {
	if source, ok := t.attachmentDecodes[id]; ok {
		if source.cancel != nil {
			close(source.cancel)
		}
		delete(t.attachmentDecodes, id)
	}
}

func (t *conversation) cancelAttachmentDecodes() {
	for id := range t.attachmentDecodes {
		t.cancelAttachmentDecode(id)
	}
	t.attachmentDecodes = nil
}

func (t *conversation) beginThumbnail(id, ref, dataURL string) uint64 {
	if ref != "" {
		dataURL = ""
	}
	if current, ok := t.attachmentDecodes[id]; ok {
		if current.ref == ref && current.dataURL == dataURL {
			return 0
		}
		t.cancelAttachmentDecode(id)
	}
	source := attachmentSource{ref: ref, dataURL: dataURL, cancel: make(chan struct{})}
	if t.attachmentDecodes == nil {
		t.attachmentDecodes = make(map[string]attachmentSource)
	}
	t.attachmentDecodes[id] = source
	ensureAttachmentMaps(t)
	t.AttachmentImageVersions[id]++
	t.AttachmentImageJobs++
	return t.AttachmentImageVersions[id]
}

func (a *desktop) loadAttachmentImage(t *conversation, id, ref, dataURL string) {
	if a.win == nil || t == nil || ref == "" && dataURL == "" {
		return
	}
	if !a.shouldCacheAttachmentImages(t) {
		a.releaseAttachmentImages(t)
		return
	}
	if ref != "" {
		dataURL = ""
	}
	version := t.beginThumbnail(id, ref, dataURL)
	if version == 0 {
		return
	}
	if a.attachmentImageJobSessions == nil {
		a.attachmentImageJobSessions = make(map[*conversation]struct{})
	}
	a.attachmentImageJobSessions[t] = struct{}{}
	cancel := t.attachmentDecodes[id].cancel
	win := a.win
	go func() {
		if !acquireImagePreviewDecode(thumbnailSlots, cancel) {
			win.Update(func() { a.finishAttachmentImageJob(t) })
			return
		}
		bitmap, restore, err := a.decodeAttachmentBitmap(ref, dataURL, attachmentThumbEdge)
		<-thumbnailSlots
		select {
		case <-cancel:
			win.Update(func() { a.finishAttachmentImageJob(t) })
			return // Do not retain a decoded image in a cancelled UI callback.
		default:
		}
		win.Update(func() {
			// Cancellation can happen after the slot or even after decoding;
			// neither a released cache nor a replacement should receive it.
			select {
			case <-cancel:
				a.finishAttachmentImageJob(t)
			default:
				a.completeAttachmentImage(t, id, version, bitmap, restore, err)
			}
		})
	}()
}

func (a *desktop) completeAttachmentImage(t *conversation, id string, version uint64, bitmap *ui.Bitmap, restore func() (image.Image, error), err error) {
	defer a.finishAttachmentImageJob(t)
	if t.AttachmentImageVersions[id] == version {
		delete(t.attachmentDecodes, id)
	}
	if a.closing || t.AttachmentImages == nil || t.AttachmentImageVersions[id] != version {
		return
	}
	if err != nil {
		reason := err.Error()
		for _, m := range t.Messages {
			for _, att := range messageAttachmentList(m) {
				if str(att, "id") == id {
					att["error"] = reason
				}
			}
		}
		t.publishAttachmentTiles()
		return
	}
	if !a.shouldCacheAttachmentImages(t) {
		a.releaseAttachmentImages(t)
		return
	}
	if len(t.AttachmentImages) >= 24 {
		for oldID := range t.AttachmentImages {
			if oldID != id {
				delete(t.AttachmentImages, oldID)
				break
			}
		}
	}
	t.AttachmentImages[id] = bitmap
	t.publishAttachmentTiles()
	a.releaseAttachmentPixels(t, id, bitmap, restore)
}

// decodeAttachmentBitmap runs on the thumbnail worker. Keep a lossless copy
// of the resized image for pixel restoration: MyGo can call restore inside a
// paint, after dropping the GPU texture. It must never reopen the original
// file, decode its full-size bytes or rescale it there.
func (a *desktop) decodeAttachmentBitmap(ref, dataURL string, limit int) (*ui.Bitmap, func() (image.Image, error), error) {
	source, err := a.readAttachmentImage(ref, dataURL)
	if err != nil {
		return nil, nil, err
	}
	thumbnail, err := decodeAttachmentPixels(source, limit)
	if err != nil {
		return nil, nil, err
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, thumbnail); err != nil {
		return nil, nil, err
	}
	data := encoded.Bytes()
	restore := func() (image.Image, error) {
		return png.Decode(bytes.NewReader(data))
	}
	return ui.NewBitmap(thumbnail), restore, nil
}

func (a *desktop) readAttachmentImage(ref, dataURL string) ([]byte, error) {
	var data []byte
	var err error
	switch {
	case a.core == nil:
		return nil, fmt.Errorf("%s", locales.Text("图片预览来源无效"))
	case ref != "":
		data, err = a.core.ReadNativeGeneratedImage(ref)
	default:
		if comma := strings.IndexByte(dataURL, ','); comma >= 0 && strings.HasPrefix(dataURL, "data:image/") {
			encoded := dataURL[comma+1:]
			if len(encoded) > base64.StdEncoding.EncodedLen(maxOriginalImageBytes) {
				// Legacy data URLs can contain line breaks. Limit decoded bytes
				// without allocating from the encoded length.
				reader := base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded))
				data, err = io.ReadAll(io.LimitReader(reader, maxOriginalImageBytes+1))
			} else {
				data, err = base64.StdEncoding.DecodeString(encoded)
			}
		} else {
			return nil, fmt.Errorf("%s", locales.Text("图片预览来源无效"))
		}
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxOriginalImageBytes {
		return nil, fmt.Errorf("%s", locales.Text("图片超过预览大小上限"))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if err := oversizedImageError(cfg, format); err != nil {
		return nil, err
	}
	return data, nil
}

// attachmentPixelReleaseDelay gives a preview the frames that paint it before
// its CPU pixels go: the texture holds the picture from then on.
const attachmentPixelReleaseDelay = 500 * time.Millisecond

// releaseAttachmentPixels drops the CPU pixels of a shown preview once the
// texture holds the picture. Restoration decodes the cached thumbnail only.
func (a *desktop) releaseAttachmentPixels(t *conversation, id string, bm *ui.Bitmap, restore func() (image.Image, error)) {
	if a.win == nil {
		return
	}
	win := a.win
	time.AfterFunc(attachmentPixelReleaseDelay, func() {
		win.Update(func() {
			if a.closing || t.AttachmentImages[id] != bm {
				return
			}
			bm.ReleasePixelsWith(restore)
		})
	})
}
