// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/internal/documentpreview"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/google/uuid"
	xhtml "golang.org/x/net/html"
)

const maxMarkupPreviewBytes = 2 << 20

// maxMarkdownPreviewBytes bounds a native Markdown preview. Parsing and building
// its blocks costs about 0.3 s per 100 KiB and 7.8 s at 1.5 MiB, and it runs on
// the UI thread when the pane is rebuilt, so the reading limit stays small.
const maxMarkdownPreviewBytes = 256 << 10
const maxDocumentPreviewHTML = 2 << 20

var errMarkupPreviewLimit = errors.New("预览内容超过大小上限")

type workspaceMediaOptions struct {
	Source  string `json:"source"`
	Token   string `json:"token"`
	Single  bool   `json:"single"`
	Enhance bool   `json:"enhance"`
	Start   bool   `json:"start"`
}

// Consume the one-shot playback intent for either navigation or an in-page swap.
func (a *desktop) mediaPlayerOptions(file *workspaceFile, token string) (workspaceMediaOptions, bool) {
	kind := workspaceFileKindForPath(file.Path)
	if !kind.hasMediaPlayer() {
		return workspaceMediaOptions{}, false
	}
	tab := a.current()
	if tab == nil || a.core == nil {
		return workspaceMediaOptions{}, false
	}
	source, err := a.core.GetWorkspaceMediaURL(backend.WorkspacePathRequest{Workspace: tab.Workspace, Path: file.Path})
	if err != nil || strings.TrimSpace(source) == "" {
		return workspaceMediaOptions{}, false
	}
	media := a.workspaceMedia()
	options := workspaceMediaOptions{Source: source, Token: token, Single: media.mode == mediaModeSingle, Enhance: media.enhance && kind == workspaceFileImage, Start: media.autoplay}
	// Keep the pending play intent until the new player confirms play or pause.
	media.playing = media.autoplay
	media.autoplay = false
	return options, true
}

func mediaPlayerDocument(file *workspaceFile, options workspaceMediaOptions) string {
	page := mediaPreviewHTML(filepath.Base(file.Path), options.Source, workspaceFileKindForPath(file.Path))
	jsText := func(source string) string {
		encoded, _ := json.Marshal(source)
		return string(encoded)
	}
	script := strings.NewReplacer("TOKEN", jsText(options.Token), "SINGLE", fmt.Sprint(options.Single), "ENHANCE", fmt.Sprint(options.Enhance), "START", fmt.Sprint(options.Start),
		"ERR_NOT_IMAGE", jsText(locales.Text("当前页面不是图片预览")), "ERR_IMAGE_TIMEOUT", jsText(locales.Text("图片加载超时")), "ERR_IMAGE_DECODE", jsText(locales.Text("图片无法解码"))).Replace(workspaceMediaScript)
	return strings.Replace(page, "</body>", script+"</body>", 1)
}

func mediaPreviewHTML(name, source string, kind workspaceFileKind) string {
	// Only the media origin is reachable: the page reads nothing else.
	mediaSource := "'none'"
	if parsed, err := url.Parse(source); err == nil && parsed.Host != "" {
		mediaSource = parsed.Scheme + "://" + parsed.Host
	}
	// Zero-minimum grid tracks keep intrinsic media dimensions from expanding
	// the viewport; object-fit scales the full frame inside that bounded area.
	style := `html,body{margin:0;width:100%;height:100%;overflow:hidden;background:#1b1b1b;color-scheme:dark}body{display:grid;grid-template-columns:minmax(0,1fr);grid-template-rows:minmax(0,1fr);place-items:center}video,img{display:block;width:100%;height:100%;min-width:0;min-height:0;object-fit:contain}svg{position:absolute;width:0;height:0}`
	player := `<video controls playsinline preload="metadata" src="` + html.EscapeString(source) + `"></video>`
	if kind == workspaceFileImage {
		player = `<img alt="" src="` + html.EscapeString(source) + `">`
	}
	if kind == workspaceFileAudio {
		style = `html,body{margin:0;height:100%;background:#1b1b1b;color-scheme:dark}body{display:grid;place-items:center;padding:0 24px;box-sizing:border-box}audio{width:100%;max-width:560px}`
		player = `<audio controls preload="metadata" src="` + html.EscapeString(source) + `"></audio>`
	}
	return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; media-src ` + mediaSource + `; img-src ` + mediaSource + `; script-src 'unsafe-inline'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + html.EscapeString(name) + `</title><style>` + style + `</style></head><body><svg xmlns="http://www.w3.org/2000/svg"><filter id="sharpen" color-interpolation-filters="sRGB"><feConvolveMatrix order="3" kernelMatrix="0 -.12 0 -.12 1.48 -.12 0 -.12 0" preserveAlpha="true"/></filter></svg>` + player + `</body></html>`
}

func emptyFileEditor() *editor.State {
	return &editor.State{Buffer: editor.NewBuffer(""), Font: editor.Font{Family: appFontFamily, Size: fsEditor}}
}

func documentHeadingSize(level int) float32 {
	switch {
	case level <= 1:
		return fsPageTitle
	case level == 2:
		return fsHeading
	case level == 3:
		return fsSubtitle
	default:
		return fsBody
	}
}

// documentPreviewScroll is the reading position of a document preview.
func documentPreviewScroll(file *workspaceFile) *ui.ScrollState {
	if file.PreviewScroll == nil {
		file.PreviewScroll = ui.NewScrollState()
	}
	return file.PreviewScroll
}

// configureReadingMarkdownOnce configures the Markdown options only when what
// they read changed: a rebuild of the pane is not a reason to rebuild them.
func (a *desktop) configureReadingMarkdownOnce(file *workspaceFile) {
	if file.MD == nil {
		file.MD = a.readingMarkdownOptions("file-preview:" + file.Path)
	}
	key := fmt.Sprintf("%d/%t/%g/%g", a.prefs.Palette, a.currentPalette().dark, a.config.MessageFontSize, a.config.CodeFontSize)
	if file.mdThemeKey == key {
		return
	}
	a.configureReadingMarkdown(file.MD)
	file.mdThemeKey = key
}

func documentParagraph(p documentpreview.Paragraph, images map[string]*ui.Bitmap) {
	if p.Image != "" {
		if bm := images[p.Image]; bm != nil {
			w, h := bm.Size()
			ui.Image(bm).Fit(ui.Contain).Style(s.Width(s.Fill), s.MaxWidth(w), s.AspectRatio(float32(w)/float32(h)), s.AlignSelf(s.Center))
		}
		return
	}
	if len(p.Cells) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			for _, cell := range p.Cells {
				ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Padding(gapInline), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Children(func() {
					for _, part := range cell {
						documentParagraph(part, images)
					}
				})
			}
		})
		return
	}
	attrs := []s.Attr{s.Width(s.Fill), s.LineHeight(1.55)}
	if p.Heading > 0 {
		attrs = append(attrs, s.FontSize(documentHeadingSize(p.Heading)), s.FontWeight(s.Bold))
	}
	switch p.Align {
	case "center":
		attrs = append(attrs, s.TextAlign(s.Center))
	case "right", "end":
		attrs = append(attrs, s.TextAlign(s.End))
	}
	if len(p.Runs) == 0 {
		ui.Text(p.Text).Style(attrs...)
		return
	}
	spans := make([]ui.Span, len(p.Runs))
	for i, r := range p.Runs {
		style := s.Of(s.Italic(r.Italic), s.Underline(r.Underline), s.Strikethrough(r.Strike))
		if r.Bold {
			style = s.Of(style, s.FontWeight(s.Bold))
		}
		spans[i] = ui.Span{Text: r.Text, Style: style}
	}
	ui.Spans(spans).Style(attrs...)
}

func (a *desktop) documentFilePreviewView(file *workspaceFile, suffix string) {
	doc := file.Document
	ui.Column().Key("file-preview-document-"+suffix).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(gapSection, 0, 0, 0)).Children(func() {
		if doc == nil {
			fieldNote(locales.Text("正在加载预览…"), a.secondaryInk())
			return
		}
		if doc.Truncated {
			fieldNote(locales.Text("预览内容已截断，可用“系统打开”查看完整文档。"), a.secondaryInk())
		}
		if len(doc.Paragraphs) == 0 {
			emptyState(locales.Text("没有可预览的正文"), locales.Text("可用“系统打开”查看完整文档。"), a.secondaryInk())
			return
		}
		// Build only visible rows, including native formatted spans and images.
		ui.List(indexRows(len(doc.Paragraphs)), func(i int) int { return i }, func(i int, _ ui.ListRow) {
			p := doc.Paragraphs[i]
			row := ui.Column().Key(i).Style(s.Width(s.Fill), s.Padding(0, padPage, gapField, padPage))
			if p.Heading > 0 {
				row.Style(s.Padding(gapSection, padPage, gapField/2, padPage))
			}
			if len(p.Cells) > 0 {
				row.Style(s.Padding(0, padPage))
			}
			row.Children(func() { documentParagraph(p, file.DocumentImages) })
		}).Key("file-preview-document-body-"+suffix).TrackScroll(documentPreviewScroll(file)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
}

type limitedPreviewBuffer struct {
	bytes.Buffer
	limit int
}

func (w *limitedPreviewBuffer) Write(p []byte) (int, error) {
	remaining := w.limit - w.Len()
	if remaining <= 0 {
		return 0, errMarkupPreviewLimit
	}
	if len(p) > remaining {
		n, _ := w.Buffer.Write(p[:remaining])
		return n, errMarkupPreviewLimit
	}
	return w.Buffer.Write(p)
}

func htmlFilePreview(source string) (string, error) {
	if len(source) > maxMarkupPreviewBytes {
		return "", fmt.Errorf("%s", locales.Text("HTML 预览超过 2 MB 限制"))
	}
	// Parse before injecting policy: text search can mistake a comment or a
	// script before <head> for the document head and let active content run first.
	document, err := xhtml.Parse(strings.NewReader(source))
	if err != nil {
		return "", fmt.Errorf(locales.Text("解析 HTML 预览失败：%w"), err)
	}
	head := findHTMLHead(document)
	if head == nil {
		return "", fmt.Errorf("%s", locales.Text("HTML 预览缺少 head 节点"))
	}
	policy := "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; object-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'"
	metas := []*xhtml.Node{
		{Type: xhtml.ElementNode, Data: "meta", Attr: []xhtml.Attribute{{Key: "charset", Val: "utf-8"}}},
		{Type: xhtml.ElementNode, Data: "meta", Attr: []xhtml.Attribute{{Key: "http-equiv", Val: "Content-Security-Policy"}, {Key: "content", Val: policy}}},
		{Type: xhtml.ElementNode, Data: "meta", Attr: []xhtml.Attribute{{Key: "name", Val: "viewport"}, {Key: "content", Val: "width=device-width,initial-scale=1"}}},
	}
	first := head.FirstChild
	for _, meta := range metas {
		if first == nil {
			head.AppendChild(meta)
		} else {
			head.InsertBefore(meta, first)
		}
	}
	// The app's dark appearance reaches the web view as prefers-color-scheme and
	// a dark canvas, which repaints a document written for a browser: one that
	// sets only its text colour ends up dark-on-dark. Hold the preview to the
	// light scheme a browser gives it, unless the page asks for dark alone.
	if !documentWantsDarkOnly(document) {
		pinLightColorScheme(document)
	}
	rendered := limitedPreviewBuffer{limit: maxDocumentPreviewHTML}
	if err := xhtml.Render(&rendered, document); err != nil {
		if errors.Is(err, errMarkupPreviewLimit) {
			return "", fmt.Errorf("%s", locales.Text("HTML 预览结果超过 2 MB 限制"))
		}
		return "", fmt.Errorf(locales.Text("序列化 HTML 预览失败：%w"), err)
	}
	return rendered.String(), nil
}

func findHTMLRoot(document *xhtml.Node) *xhtml.Node {
	for node := document.FirstChild; node != nil; node = node.NextSibling {
		if node.Type == xhtml.ElementNode && node.Data == "html" && node.Namespace == "" {
			return node
		}
	}
	return nil
}

func findHTMLHead(document *xhtml.Node) *xhtml.Node {
	root := findHTMLRoot(document)
	if root == nil {
		return nil
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == xhtml.ElementNode && child.Data == "head" && child.Namespace == "" {
			return child
		}
	}
	return nil
}

// pinLightColorScheme keeps the page on the light scheme: an inline style
// outranks its own color-scheme rules, so the canvas and the default text colour
// stay those of a browser in light appearance.
func pinLightColorScheme(document *xhtml.Node) {
	root := findHTMLRoot(document)
	if root == nil {
		return
	}
	const scheme = "color-scheme:light"
	for i := range root.Attr {
		if root.Attr[i].Key != "style" || root.Attr[i].Namespace != "" {
			continue
		}
		if existing := strings.TrimSpace(root.Attr[i].Val); existing != "" {
			root.Attr[i].Val = strings.TrimSuffix(existing, ";") + ";" + scheme
		} else {
			root.Attr[i].Val = scheme
		}
		return
	}
	root.Attr = append(root.Attr, xhtml.Attribute{Key: "style", Val: scheme})
}

// documentWantsDarkOnly reports whether the page declares the dark scheme and
// nothing else: it paints its own dark canvas and keeps it.
func documentWantsDarkOnly(document *xhtml.Node) bool {
	head := findHTMLHead(document)
	if head == nil {
		return false
	}
	dark, light := false, false
	for node := head.FirstChild; node != nil; node = node.NextSibling {
		if node.Type != xhtml.ElementNode || node.Data != "meta" {
			continue
		}
		name, content := "", ""
		for _, attr := range node.Attr {
			switch attr.Key {
			case "name":
				name = strings.ToLower(strings.TrimSpace(attr.Val))
			case "content":
				content = strings.ToLower(attr.Val)
			}
		}
		if name != "color-scheme" {
			continue
		}
		for _, token := range strings.FieldsFunc(content, func(r rune) bool { return r == ' ' || r == ',' }) {
			switch token {
			case "dark":
				dark = true
			case "light":
				light = true
			}
		}
	}
	return dark && !light
}

func retitleSVGPreview(document, oldName, newName string) string {
	oldTitle := "<title>" + html.EscapeString(oldName) + "</title>"
	newTitle := "<title>" + html.EscapeString(newName) + "</title>"
	if oldTitle == newTitle {
		return document
	}
	return strings.Replace(document, oldTitle, newTitle, 1)
}

func svgPreviewHTML(name, source string) (string, error) {
	if len(source) > maxMarkupPreviewBytes {
		return "", fmt.Errorf("%s", locales.Text("SVG 预览超过 2 MB 限制"))
	}
	return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; object-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + html.EscapeString(filepath.Base(name)) + `</title><style>html,body{margin:0;min-height:100%;color-scheme:light dark;background:#fff}body{min-height:100vh;display:grid;place-items:center}svg{display:block;max-width:100%;max-height:100vh;width:auto;height:auto}@media(prefers-color-scheme:dark){html,body{background:#202020}}</style></head><body>` + source + `</body></html>`, nil
}

// toggleWorkspaceFileMarkupPreview switches one pane's document between its
// preview and its source. The pane repaints alone, unless the workspace's single
// embedded preview moves, which the other panes must see too.
func (a *desktop) toggleWorkspaceFileMarkupPreview(root string, group int, file *workspaceFile) {
	if file == nil || file.Editor == nil || file.Editor.Buffer == nil {
		return
	}
	state := a.editorStates[workspaceKey(root)]
	before := editorPreviewOwnerOf(state)
	file.MarkupPreview = !file.MarkupPreview
	file.PreviewError = ""
	if !file.MarkupPreview {
		a.releaseFilePreview()
	}
	a.prepareWorkspacePreviewSelection(root, file, group)
	if editorPreviewOwnerOf(state) != before {
		a.touchUI("active-file")
		return
	}
	a.touchUI(editorGroupRegion(root, group))
}

// editorPreviewOwner names which pane holds the workspace's embedded preview.
type editorPreviewOwner struct {
	set   bool
	group int
	file  string
}

func editorPreviewOwnerOf(state *workspaceEditorState) editorPreviewOwner {
	if state == nil {
		return editorPreviewOwner{}
	}
	return editorPreviewOwner{state.PreviewGroupSet, state.PreviewGroup, state.PreviewFile}
}

func workspaceFilePreviewHTML(file *workspaceFile) (string, error) {
	if file == nil {
		return "", fmt.Errorf("%s", locales.Text("文件不存在"))
	}
	if file.PreviewHTML != "" {
		return file.PreviewHTML, nil
	}
	if !file.MarkupPreview || file.Editor == nil || file.Editor.Buffer == nil {
		return "", fmt.Errorf("%s", locales.Text("文件没有 HTML 预览"))
	}
	if file.Editor.Buffer.Len() > maxMarkupPreviewBytes {
		return "", fmt.Errorf("%s", locales.Text("HTML 预览超过 2 MB 限制"))
	}
	source := file.Editor.Buffer.String()
	if ext := strings.ToLower(filepath.Ext(file.Path)); ext == ".html" || ext == ".htm" {
		return htmlFilePreview(source)
	}
	return "", fmt.Errorf("%s", locales.Text("此文件类型没有 WebView 预览"))
}

// markdownPreviewSource is the text a Markdown preview shows. It is copied only
// when the buffer changed: rebuilding the pane re-reads the same text.
func markdownPreviewSource(file *workspaceFile) string {
	if file.Editor == nil || file.Editor.Buffer == nil {
		return ""
	}
	buffer := file.Editor.Buffer
	// Two files opened in turn can both sit at version 1, so the buffer is part
	// of the identity, not the version alone.
	if file.mdSourceBuffer != buffer || file.mdSourceVersion != buffer.Version() {
		file.mdSourceBuffer, file.mdSourceVersion, file.mdSourceText = buffer, buffer.Version(), buffer.String()
	}
	return file.mdSourceText
}

// A markdown preview draws in the window: no web view, no HTML round trip, so
// it keeps the app theme and works where WebView2 is missing.
func (a *desktop) markdownFilePreviewView(file *workspaceFile, suffix string) {
	if file.PreviewScroll == nil {
		file.PreviewScroll = ui.NewScrollState()
	}
	scroll := ui.ScrollView().Key("file-preview-markdown-"+suffix).TrackScroll(file.PreviewScroll).
		Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	source := markdownPreviewSource(file)

	if len(source) > maxMarkdownPreviewBytes {
		ui.Box().Key("file-preview-markdown-limit-"+suffix).Style(s.Grow(1), s.MinHeight(0), s.Padding(padPage), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			fieldNote(fmt.Sprintf(locales.Text("Markdown 预览超过 %d KiB 限制，可用“系统打开”查看全文。"), maxMarkdownPreviewBytes>>10), a.secondaryInk())
		})
		return
	}
	a.configureReadingMarkdownOnce(file)
	scroll.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(padPage)).Children(func() {

			markdown.View(source, file.MD).Key("file-preview-markdown-body-" + suffix).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
		})
	})
}

type pendingWorkspaceFileLoad struct {
	workspace string
	path      string
	cancel    context.CancelFunc
}

type workspacePreviewSurface interface {
	Native() ui.NativeWebView
	IsDestroyed() bool
	Destroy()
	Reset()
	LoadHTML(string)
	LoadFile(string) error
}

type mountedWorkspacePreview struct {
	key            string
	surface        workspacePreviewSurface
	autoplay       bool
	stale          bool
	retainingImage bool
}

type scheduledWorkspacePreview struct {
	key      string
	autoplay bool
	timer    *time.Timer
}

// workspacePreviewLifecycle is the sole owner of file-preview resources.
// Resource pairs live together so a path/key cannot drift from its canceler or
// native surface. All methods run on the UI thread except timer callbacks, which
// publish their state changes through Window.Update.
type workspacePreviewLifecycle struct {
	pending   *pendingWorkspaceFileLoad
	mounted   map[string]*mountedWorkspacePreview
	videos    map[string]*mountedWorkspacePreview
	scheduled *scheduledWorkspacePreview
}

func (l *workspacePreviewLifecycle) beginLoad(workspace, path string) (context.Context, *pendingWorkspaceFileLoad) {
	l.cancelScheduled()
	l.cancelLoad("")
	l.suspendMounted(workspace, path)
	ctx, cancel := context.WithCancel(context.Background())
	load := &pendingWorkspaceFileLoad{
		workspace: workspaceKey(workspace),
		path:      normalizeExplorerPath(path),
		cancel:    cancel,
	}
	l.pending = load
	return ctx, load
}

func (l *workspacePreviewLifecycle) finishLoad(load *pendingWorkspaceFileLoad) bool {
	if load == nil || l.pending != load {
		return false
	}
	l.pending = nil
	load.cancel()
	return true
}

func (l *workspacePreviewLifecycle) cancelLoad(workspace string) {
	if l.pending == nil || workspace != "" && l.pending.workspace != workspaceKey(workspace) {
		return
	}
	load := l.pending
	l.pending = nil
	load.cancel()
}

func (l *workspacePreviewLifecycle) loadingWorkspace(workspace string) bool {
	return l.pending != nil && l.pending.workspace == workspaceKey(workspace)
}

func (l *workspacePreviewLifecycle) schedule(
	update func(func()),
	key string,
	autoplay bool,
	visible func() bool,
	create func() (workspacePreviewSurface, error),
	load func(workspacePreviewSurface) error,
	complete func(error),
) {
	if l.scheduled != nil {
		if l.scheduled.key == key && l.scheduled.autoplay == autoplay {
			return
		}
		l.cancelScheduled()
	}
	request := &scheduledWorkspacePreview{key: key, autoplay: autoplay}
	l.scheduled = request
	request.timer = time.AfterFunc(16*time.Millisecond, func() {
		update(func() {
			if l.scheduled != request {
				return
			}
			l.scheduled = nil
			if !visible() {
				return
			}
			complete(l.mount(request.key, request.autoplay, create, load))
		})
	})
}

// Each open workspace owns one surface. Changing the visible workspace does
// not retire another workspace's page or playback position.
func (l *workspacePreviewLifecycle) mount(key string, autoplay bool, create func() (workspacePreviewSurface, error), load func(workspacePreviewSurface) error) error {
	workspace, path, _ := strings.Cut(key, "\x00")
	if workspaceFileKindForPath(path) == workspaceFileVideo {
		return l.mountVideo(key, autoplay, create, load)
	}
	mounted := l.mounted[workspace]
	if l.mountedFor(key) != nil && mounted.autoplay == autoplay {
		return nil
	}
	if mounted != nil && (mounted.autoplay != autoplay || mounted.surface == nil || mounted.surface.IsDestroyed()) {
		l.releaseMountedWorkspace(workspace)
		mounted = nil
	}
	var surface workspacePreviewSurface
	if mounted != nil {
		surface = mounted.surface
		if !mounted.stale && l.retainedImageFor(key) == nil {
			surface.Reset()
		}
	} else {
		var err error
		surface, err = create()
		if err != nil {
			if surface != nil {
				surface.Destroy()
			}
			return err
		}
	}
	if surface == nil {
		return errors.New(locales.Text("预览未创建 WebView"))
	}
	if err := load(surface); err != nil {
		surface.Destroy()
		delete(l.mounted, workspace)
		return err
	}
	if l.mounted == nil {
		l.mounted = make(map[string]*mountedWorkspacePreview)
	}
	l.mounted[workspace] = &mountedWorkspacePreview{key: key, surface: surface, autoplay: autoplay}
	return nil
}

func (l *workspacePreviewLifecycle) mountVideo(key string, autoplay bool, create func() (workspacePreviewSurface, error), load func(workspacePreviewSurface) error) error {
	workspace, _, _ := strings.Cut(key, "\x00")
	entry := l.videos[workspace]
	if entry != nil && !entry.stale && entry.key == key && entry.surface != nil && !entry.surface.IsDestroyed() {
		return nil
	}
	if entry != nil && entry.surface != nil && !entry.surface.IsDestroyed() {
		entry.surface.Destroy()
	}
	delete(l.videos, workspace)
	surface, err := create()
	if err != nil {
		if surface != nil {
			surface.Destroy()
		}
		return err
	}
	if surface == nil {
		return errors.New("video preview not created")
	}
	if err := load(surface); err != nil {
		surface.Destroy()
		return err
	}
	if l.videos == nil {
		l.videos = make(map[string]*mountedWorkspacePreview)
	}
	l.videos[workspace] = &mountedWorkspacePreview{key: key, surface: surface, autoplay: autoplay}
	return nil
}

func (l *workspacePreviewLifecycle) releaseVideo(key string) {
	workspace, _, _ := strings.Cut(key, "\x00")
	entry := l.videos[workspace]
	if entry == nil || entry.key != key {
		return
	}
	if entry.surface != nil && !entry.surface.IsDestroyed() {
		entry.surface.Destroy()
	}
	delete(l.videos, workspace)
}

func (l *workspacePreviewLifecycle) mountedEntryFor(key string) *mountedWorkspacePreview {
	workspace, _, _ := strings.Cut(key, "\x00")
	mounted := l.mounted[workspace]
	_, path, _ := strings.Cut(key, "\x00")
	if workspaceFileKindForPath(path) == workspaceFileVideo {
		mounted = l.videos[workspace]
	}
	if mounted == nil || mounted.stale || mounted.key != key {
		return nil
	}
	return mounted
}

func (l *workspacePreviewLifecycle) mountedFor(key string) workspacePreviewSurface {
	mounted := l.mountedEntryFor(key)
	if mounted == nil || mounted.surface == nil || mounted.surface.IsDestroyed() {
		return nil
	}
	return mounted.surface
}

// Keep the committed image visible while its replacement is loaded. This is
// only a drawing fallback: mountedFor still rejects stale execution targets.
func (l *workspacePreviewLifecycle) retainedImageFor(key string) workspacePreviewSurface {
	workspace, path, _ := strings.Cut(key, "\x00")
	mounted := l.mounted[workspace]
	if mounted == nil || mounted.stale && !mounted.retainingImage || mounted.surface == nil || mounted.surface.IsDestroyed() {
		return nil
	}
	_, previous, _ := strings.Cut(mounted.key, "\x00")
	if workspaceFileKindForPath(path) != workspaceFileImage || workspaceFileKindForPath(previous) != workspaceFileImage {
		return nil
	}
	return mounted.surface
}

func (l *workspacePreviewLifecycle) releaseMounted() {
	for workspace := range l.mounted {
		l.releaseMountedWorkspace(workspace)
	}
	for workspace := range l.videos {
		l.releaseMountedWorkspace(workspace)
	}
	l.mounted, l.videos = nil, nil
}

// Images retain their last frame; other replacements stop the old decoder.
func (l *workspacePreviewLifecycle) suspendMounted(workspace, path string) {
	if video := l.videos[workspaceKey(workspace)]; video != nil && !video.stale {
		video.stale = true
		if video.surface != nil && !video.surface.IsDestroyed() {
			video.surface.Reset()
		}
	}
	mounted := l.mounted[workspaceKey(workspace)]
	if mounted == nil {
		return
	}
	retain := l.retainedImageFor(workspaceKey(workspace)+"\x00"+path) != nil
	if mounted.stale && (!mounted.retainingImage || retain) {
		return
	}
	mounted.stale, mounted.retainingImage = true, retain
	if !retain && mounted.surface != nil && !mounted.surface.IsDestroyed() {
		mounted.surface.Reset()
	}
}

// Keep the requested surface usable while retiring any other preview kind.
func (l *workspacePreviewLifecycle) suspendMountedExcept(workspace, path string) {
	workspace = workspaceKey(workspace)
	keepKey := workspace + "\x00" + normalizeExplorerPath(path)
	if path == "" {
		keepKey = ""
	}
	if video := l.videos[workspace]; video != nil && !video.stale && video.key != keepKey {
		video.stale = true
		if video.surface != nil && !video.surface.IsDestroyed() {
			video.surface.Reset()
		}
	}
	mounted := l.mounted[workspace]
	if mounted == nil || mounted.key == keepKey {
		return
	}
	retain := l.retainedImageFor(workspace+"\x00"+normalizeExplorerPath(path)) != nil
	if mounted.stale && (!mounted.retainingImage || retain) {
		return
	}
	mounted.stale, mounted.retainingImage = true, retain
	if !retain && mounted.surface != nil && !mounted.surface.IsDestroyed() {
		mounted.surface.Reset()
	}
}

func (l *workspacePreviewLifecycle) cancelScheduled() {
	if l.scheduled == nil {
		return
	}
	request := l.scheduled
	l.scheduled = nil
	if request.timer != nil {
		request.timer.Stop()
	}
}

func (l *workspacePreviewLifecycle) releaseMountedWorkspace(workspace string) {
	key := workspaceKey(workspace)
	for _, entries := range []map[string]*mountedWorkspacePreview{l.mounted, l.videos} {
		mounted := entries[key]
		if mounted != nil && mounted.surface != nil && !mounted.surface.IsDestroyed() {
			mounted.surface.Destroy()
		}
		delete(entries, key)
	}
}

func (l *workspacePreviewLifecycle) cancelScheduledWorkspace(workspace string) {
	if l.scheduled == nil || !strings.HasPrefix(l.scheduled.key, workspaceKey(workspace)+"\x00") {
		return
	}
	l.cancelScheduled()
}

func (l *workspacePreviewLifecycle) releaseWorkspace(workspace string) {
	key := workspaceKey(workspace)
	l.cancelLoad(key)
	l.cancelScheduledWorkspace(key)
	l.releaseMountedWorkspace(key)
}

func (l *workspacePreviewLifecycle) release() {
	l.cancelScheduled()
	l.cancelLoad("")
	l.releaseMounted()
}

func (a *desktop) workspaceFilePreviewKey(file *workspaceFile) string {
	tab := a.current()
	if tab == nil {
		return ""
	}
	return workspaceFilePreviewKeyFor(tab.Workspace, file)
}

func workspaceFilePreviewKeyFor(root string, file *workspaceFile) string {
	if file == nil || root == "" {
		return ""
	}
	return workspaceKey(root) + "\x00" + normalizeExplorerPath(file.Path)
}

func (a *desktop) requestWorkspaceFilePreview(file *workspaceFile, root string, group int) {
	if a.win == nil || a.closing || a.mainWindowHidden || a.win.IsMinimized() || !a.explorer || a.filesF.InfoOpen.Peek() || a.page != "chat" || file == nil || file.PreviewError != "" || !a.workspacePreviewFileAllowed(root, file, group) {
		return
	}
	// Markdown and Word previews draw in the window, so they never own a web view.
	switch workspaceFileKindForPath(file.Path) {
	case workspaceFileMarkdown, workspaceFileDocument:
		return
	}
	if file.PreviewPath == "" && file.PreviewHTML == "" && file.Document == nil && !file.MarkupPreview {
		return
	}
	if tab := a.current(); tab != nil && a.workspacePreview.loadingWorkspace(tab.Workspace) {
		return
	}
	key := a.workspaceFilePreviewKey(file)
	if a.workspacePreview.mountedFor(key) != nil {
		return
	}
	autoplay := previewAutoplayAllowed(workspaceFileKindForPath(file.Path).hasMediaPlayer())
	a.workspacePreview.schedule(a.win.Update, key, autoplay,
		func() bool {
			return !a.closing && !a.mainWindowHidden && !a.win.IsMinimized() && a.explorer && !a.filesF.InfoOpen.Peek() && a.page == "chat" &&
				a.workspacePreviewFileAllowed(root, file, group) &&
				(file.PreviewPath != "" || file.PreviewHTML != "" || file.Document != nil || file.MarkupPreview)
		},
		func() (workspacePreviewSurface, error) {
			if workspaceFileKindForPath(file.Path) == workspaceFileVideo {
				return &nativeVideoPreview{}, nil
			}
			return a.newNativePreview(autoplay, filePreviewBackground)
		},
		func(surface workspacePreviewSurface) error {
			if videoSurface, ok := surface.(*nativeVideoPreview); ok {
				if err := videoSurface.LoadFile(file.PreviewPath); err != nil {
					return err
				}
				state := a.workspaceMedia()
				videoSurface.player.SetLoop(a.media.mode == mediaModeSingle)
				if !state.autoplay {
					videoSurface.player.Pause()
				}
				state.playing, state.autoplay = state.autoplay, false
				a.watchWorkspaceVideo(videoSurface, file, key)
				file.PreviewError = ""
				return nil
			}
			document := file.PreviewHTML
			if file.PreviewPath == "" && document == "" {
				var err error
				document, err = workspaceFilePreviewHTML(file)
				if err != nil {
					return err
				}
			}
			switch {
			case file.PreviewPath != "":
				token := uuid.NewString()
				if options, ok := a.mediaPlayerOptions(file, token); ok {
					native, ok := surface.(*nativePreview)
					if !ok {
						return errors.New(locales.Text("预览类型不支持媒体控制"))
					}
					if workspaceFileKindForPath(file.Path) == workspaceFileImage && native.imageDocument && native.state.ready {
						native.replaceImage(options)
					} else {
						surface.LoadHTML(mediaPlayerDocument(file, options))
						native.imageDocument = workspaceFileKindForPath(file.Path) == workspaceFileImage
					}
					a.attachWorkspaceMedia(native, file, token)
				} else if err := surface.LoadFile(file.PreviewPath); err != nil {
					return err
				}
			default:
				surface.LoadHTML(document)
			}
			file.PreviewError = ""
			if native, ok := surface.(*nativePreview); ok {
				a.watchWorkspacePreviewFailure(native, file, key)
			}
			return nil
		},
		func(err error) {
			file.PreviewError = ""
			if err != nil {
				file.PreviewError = err.Error()
			}
			a.touchUI(editorGroupRegion(root, group))
		},
	)
}
func (a *desktop) watchWorkspacePreviewFailure(surface *nativePreview, file *workspaceFile, key string) {
	surface.onFailure = func(err error) {
		workspace, _, _ := strings.Cut(key, "\x00")
		mounted := a.workspacePreview.mountedEntryFor(key)
		if a.closing || !a.workspaceFileCurrent(workspace, file) || mounted == nil || mounted.surface != surface {
			return
		}
		file.PreviewError = err.Error()
		media := a.mediaForWorkspace(workspace)
		media.playing, media.autoplay = false, false
	}
}

// Explicitly closing a preview releases only the current workspace's surface.
func (a *desktop) releaseFilePreview() {
	if tab := a.current(); tab != nil {
		a.workspacePreview.releaseWorkspace(tab.Workspace)
		delete(a.mediaPlayback, workspaceKey(tab.Workspace))
	}
}

func (a *desktop) releaseAllFilePreviews() {
	a.workspacePreview.release()
	a.mediaPlayback = nil
}

// Hidden pages keep their native surface and document. Only pending creation
// is canceled; MyGo stops placing the view while its workspace is not visible.
func (a *desktop) hideFilePreview() {
	a.workspacePreview.cancelScheduled()
}

// panePreviewKey identifies one pane's document, so two panes showing a preview
// never share element keys.
func panePreviewKey(root string, group int, file *workspaceFile) string {
	return fmt.Sprintf("%s-%d-%s", workspaceKey(root), group, editorDocumentKey(file.Path))
}

func (a *desktop) workspaceFilePreviewView(file *workspaceFile, root string, group int) {
	suffix := panePreviewKey(root, group, file)
	switch workspaceFileKindForPath(file.Path) {
	case workspaceFileMarkdown:
		a.markdownFilePreviewView(file, suffix)
		return
	case workspaceFileDocument:
		a.documentFilePreviewView(file, suffix)
		return
	}
	a.requestWorkspaceFilePreview(file, root, group)
	key := workspaceFilePreviewKeyFor(root, file)
	surface := a.workspacePreview.mountedFor(key)
	if surface == nil {
		surface = a.workspacePreview.retainedImageFor(key)
	}

	if surface != nil {
		if videoSurface, ok := surface.(*nativeVideoPreview); ok {
			a.workspaceVideoView(file, videoSurface)
			return
		}
		ui.WebView(surface.Native()).Key("workspace-file-preview").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}
	ui.Box().Key("workspace-file-preview-loading-"+suffix).Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Gap(gapField)).Children(func() {
			ui.Spinner().Key("workspace-file-preview-spinner").Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Accent))

			ui.Text(locales.Text("正在加载预览…")).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		})
	})
}
