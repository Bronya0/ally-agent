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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/google/uuid"
	xhtml "golang.org/x/net/html"
)

const maxMarkupPreviewBytes = 2 << 20

// maxMarkdownPreviewBytes bounds work on the UI thread. In the Windows UI
// tester, 512 KiB of Markdown took about 310–455 ms to build the first frame
// from an existing buffer, excluding native screen presentation.
const maxMarkdownPreviewBytes = 512 << 10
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
	options := workspaceMediaOptions{Source: source, Token: token, Single: media.mode == mediaModeSingle, Enhance: a.media.enhance.Peek() && kind == workspaceFileImage, Start: media.autoplay}
	// Keep the pending play intent until the new player confirms play or pause.
	media.playing.Set(media.autoplay)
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

// configureReadingMarkdownOnce configures the Markdown options only when what
// they read changed: a rebuild of the pane is not a reason to rebuild them.
func (a *desktop) configureReadingMarkdownOnce(file *workspaceFile) {
	if file.MD == nil {
		file.MD = a.readingMarkdownOptions("file-preview:" + file.Path)
		file.MD.AnchorBlock = func(_ *parser.Document, anchor string) int {
			if anchor == markdownFindAnchor && file.mdFindJump != 0 {
				return file.mdFindJump
			}
			return -1
		}
	}
	key := fmt.Sprintf("%d/%t/%g/%g", a.prefs.Palette, a.currentPalette().dark, a.config.MessageFontSize, a.config.CodeFontSize)
	if file.mdThemeKey == key {
		return
	}
	a.configureReadingMarkdown(file.MD)
	file.mdThemeKey = key
}

type limitedPreviewBuffer struct {
	// Do not embed bytes.Buffer: its promoted WriteString and WriteByte
	// would let html.Render skip our Write budget.
	buf   bytes.Buffer
	limit int
}

func (w *limitedPreviewBuffer) Write(p []byte) (int, error) {
	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		return 0, errMarkupPreviewLimit
	}
	if len(p) > remaining {
		n, _ := w.buf.Write(p[:remaining])
		return n, errMarkupPreviewLimit
	}
	return w.buf.Write(p)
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
	return rendered.buf.String(), nil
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
func (a *desktop) toggleWorkspaceFileMarkupPreview(scope editorScope, group int, file *workspaceFile) {
	if file == nil || file.Editor == nil || file.Editor.Buffer == nil {
		return
	}
	state := a.editorStates[scope.key()]
	before := editorPreviewOwnerOf(state)
	file.MarkupPreview = !file.MarkupPreview
	file.PreviewError = ""
	if !file.MarkupPreview && workspaceFileKindForPath(file.Path) == workspaceFileHTML && a.workspacePreviewFileAllowed(scope, file, group) {
		a.releaseFilePreview(scope)
	}
	a.prepareWorkspacePreviewSelection(scope, file, group)
	if editorPreviewOwnerOf(state) != before {
		a.touchUI("active-file")
		return
	}
	a.touchUI(editorGroupRegion(scope, group))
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
func (a *desktop) markdownFilePreviewView(file *workspaceFile, suffix string, position *ui.ScrollState) *markdown.ViewElement {
	// The editor can contain up to 16 MiB, but the Markdown renderer is
	// capped at 512 KiB. Reject by buffer length before materializing a copy,
	// and discard any old cached source if an edit crossed the limit.
	if file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Len() > maxMarkdownPreviewBytes {
		file.mdSourceBuffer = nil
		file.mdSourceVersion = 0
		file.mdSourceText = ""
		ui.Box().Key("file-preview-markdown-limit-"+suffix).Style(s.Grow(1), s.MinHeight(0), s.Padding(padPage), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			fieldNote(fmt.Sprintf(locales.Text("Markdown 预览超过 %d KiB 限制，可用“系统打开”查看全文。"), maxMarkdownPreviewBytes>>10), a.secondaryInk())
		})
		return nil
	}
	source := markdownPreviewSource(file)
	a.configureReadingMarkdownOnce(file)
	var view *markdown.ViewElement
	ui.ScrollView().Key("file-preview-markdown-"+suffix).TrackScroll(position).
		Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(padPage)).Children(func() {
			view = markdown.View(source, file.MD)
			view.Key("file-preview-markdown-body-"+suffix).Style(s.Width(s.Fill), s.MinWidth(0))
		})
	})
	return view
}

// Build the outline from the mounted preview's own anchors, not a separate
// parser: duplicate and formatted headings must resolve just like body links.
func markdownPreviewContents(view *markdown.ViewElement) {
	isEntry := func(h markdown.Heading) bool {
		return h.Anchor != "" && strings.TrimSpace(h.Text) != ""
	}
	ui.Show(func() bool {
		for _, h := range view.Headings() {
			if isEntry(h) {
				return true
			}
		}
		return false
	}, func() {
		flat(locales.Text("目录")).Key("markdown-contents").PopoverMenuButton(func(menu *ui.Menu) {
			headings := view.Headings()
			n := 0
			for _, h := range headings {
				if isEntry(h) {
					headings[n] = h
					n++
				}
			}
			markdownContentsMenu(menu, view, headings[:n], 0)
		}, ui.PopoverMenuButtonOptions{
			Placement: ui.Placement{Align: s.End},
			Panel:     s.Of(s.MaxHeight(280), s.MaxWidth(340)),
		})
	})
}

// Bound the number of native menu rows mounted at once, without dropping
// headings from large documents. Common documents stay in a single list.
func markdownContentsMenu(menu *ui.Menu, view *markdown.ViewElement, headings []markdown.Heading, offset int) {
	const pageSize = 80
	menu.MaxWidth(340)
	if len(headings) > pageSize {
		stride := max(pageSize, (len(headings)+pageSize-1)/pageSize)
		for start := 0; start < len(headings); start += stride {
			end := min(start+stride, len(headings))
			label := fmt.Sprintf("%d–%d", offset+start+1, offset+end)
			menu.Submenu(label, func(child *ui.Menu) {
				markdownContentsMenu(child, view, headings[start:end], offset+start)
			}).Tooltip(short(headings[start].Text, 200))
		}
		return
	}
	for _, h := range headings {
		text := short(h.Text, 80)
		label := strings.Repeat("\u00a0\u00a0", h.Level-1) + text
		item := menu.Item(label).ID(h.Anchor).OnClick(func() { view.ScrollToAnchor(h.Anchor) })
		if text != h.Text {
			item.Tooltip(short(h.Text, 200))
		}
	}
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
	run      func()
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
	run := func() {
		if visible() {
			complete(l.mount(key, autoplay, create, load))
		}
	}
	if l.scheduled != nil {
		if l.scheduled.key == key && l.scheduled.autoplay == autoplay {
			// The same file may move panes while its mount is queued.
			// Keep the deadline, but publish only to the latest owner.
			l.scheduled.run = run
			return
		}
		l.cancelScheduled()
	}
	request := &scheduledWorkspacePreview{key: key, autoplay: autoplay, run: run}
	l.scheduled = request
	request.timer = time.AfterFunc(16*time.Millisecond, func() {
		update(func() {
			if l.scheduled != request {
				return
			}
			l.scheduled = nil
			request.run()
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
	releasePreviewSlot(l.videos, workspace)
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
	releasePreviewSlot(l.videos, workspace)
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
		releasePreviewSlot(entries, key)
	}
}

func releasePreviewSlot(entries map[string]*mountedWorkspacePreview, workspace string) {
	if entry := entries[workspace]; entry != nil && entry.surface != nil && !entry.surface.IsDestroyed() {
		entry.surface.Destroy()
	}
	delete(entries, workspace)
}

// Closing a tab releases its own slot, including an already reset page.
// A different tab may still be using the other kind of surface.
func (l *workspacePreviewLifecycle) releaseDocument(key string, owner bool) bool {
	workspace, path, _ := strings.Cut(key, "\x00")
	if l.scheduled != nil && l.scheduled.key == key {
		l.cancelScheduled()
	}
	if l.pending != nil && l.pending.workspace == workspace && l.pending.path == path {
		l.cancelLoad(workspace)
	}
	retained := owner && l.retainedImageFor(key) != nil
	released := retained || l.mountedFor(key) != nil
	if entry := l.mounted[workspace]; retained || entry != nil && entry.key == key && !entry.retainingImage {
		releasePreviewSlot(l.mounted, workspace)
	}
	l.releaseVideo(key)
	return released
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
	return workspaceFilePreviewKeyFor(editorScopeForTab(tab), file)
}

func workspaceFilePreviewKeyFor(scope editorScope, file *workspaceFile) string {
	if file == nil || scope == (editorScope{}) {
		return ""
	}
	return scope.key() + "\x00" + normalizeExplorerPath(file.Path)
}

func (a *desktop) requestWorkspaceFilePreview(file *workspaceFile, scope editorScope, group int) {
	if a.win == nil || a.closing || a.mainWindowHidden || a.win.IsMinimized() || !a.explorer || a.filesF.InfoOpen.Peek() || a.page != "chat" || file == nil || file.PreviewError != "" || !a.isCurrentEditorScope(scope) || !a.workspacePreviewFileAllowed(scope, file, group) {
		return
	}
	kind := workspaceFileKindForPath(file.Path)
	if kind == workspaceFileMarkdown {
		return
	}
	if file.PreviewPath == "" && file.PreviewHTML == "" && !file.MarkupPreview {
		return
	}
	if a.workspacePreview.loadingWorkspace(scope.key()) {
		return
	}
	key := workspaceFilePreviewKeyFor(scope, file)
	if a.workspacePreview.mountedFor(key) != nil {
		return
	}
	autoplay := previewAutoplayAllowed(workspaceFileKindForPath(file.Path).hasMediaPlayer())
	a.workspacePreview.schedule(a.win.Update, key, autoplay,
		func() bool {
			return !a.closing && !a.mainWindowHidden && !a.win.IsMinimized() && a.explorer && !a.filesF.InfoOpen.Peek() && a.page == "chat" &&
				a.isCurrentEditorScope(scope) && a.workspacePreviewFileAllowed(scope, file, group) &&
				(file.PreviewPath != "" || file.PreviewHTML != "" || file.MarkupPreview)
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
				state.playing.Set(state.autoplay)
				state.autoplay = false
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
			case kind.isOfficeDocument():
				native, ok := surface.(*nativePreview)
				if !ok {
					return errors.New(locales.Text("预览未创建 WebView"))
				}
				if err := native.loadOfficeDocument(document); err != nil {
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
			a.touchUI(editorGroupRegion(scope, group))
		},
	)
}
func (a *desktop) watchWorkspacePreviewFailure(surface *nativePreview, file *workspaceFile, key string) {
	surface.onFailure = func(err error) {
		workspace, _, _ := strings.Cut(key, "\x00")
		mounted := a.workspacePreview.mountedEntryFor(key)
		if a.closing || !a.workspaceFileCurrent(editorScopeForKey(workspace), file) || mounted == nil || mounted.surface != surface {
			return
		}
		file.PreviewError = err.Error()
		// A healthy but reset WebView shows about:blank. It can be reused
		// on retry, but must no longer count as the loaded document.
		mounted.stale, mounted.retainingImage = true, false
		media := a.mediaForWorkspace(workspace)
		media.stopPlayback()
		if state := a.editorStates[workspace]; state != nil {
			for group, pane := range state.Groups {
				if pane != nil && a.editorDocument(editorScopeForKey(workspace), pane.Active) == file {
					a.touchUI(editorGroupRegion(editorScopeForKey(workspace), group))
				}
			}
		}
	}
}

// Explicitly closing a preview releases only the current editor tab's surface.
func (a *desktop) releaseFilePreview(scope editorScope) {
	a.workspacePreview.releaseWorkspace(scope.key())
	delete(a.mediaPlayback, scope.key())
}

func (a *desktop) releaseAllFilePreviews() {
	a.workspacePreview.release()
	a.mediaPlayback = nil
}

// Preserve existing media/browser behavior; Office previews can be remounted
// from their bounded snapshot without keeping a hidden WebView.
func (a *desktop) hideFilePreview() {
	a.workspacePreview.cancelScheduled()
	a.workspacePreview.releaseOfficeSurfaces()
}

// Neither window visibility nor a modal close remounts retained editor panes.
// Rebuild only a missing preview, never a surviving player or a failed page.
func (a *desktop) resumeWorkspaceFilePreview() {
	t := a.current()
	if t == nil || a.closing || a.mainWindowHidden || a.win != nil && a.win.IsMinimized() || !a.explorer || a.page != "chat" || a.filesF.InfoOpen.Peek() {
		return
	}
	state := a.editorStates[editorScopeForTab(t).key()]
	if state == nil || state.ChatOnly && !state.ChatVisible {
		return
	}
	group := state.ActiveGroup
	if state.PreviewGroupSet {
		group = state.PreviewGroup
	}
	pane := state.Groups[group]
	if pane == nil {
		return
	}
	file := a.editorDocument(editorScopeForTab(t), pane.Active)
	if !fileNeedsWebView(file) || file.PreviewError != "" || !a.workspacePreviewFileAllowed(editorScopeForTab(t), file, group) {
		return
	}
	if a.workspacePreview.mountedFor(a.workspaceFilePreviewKey(file)) == nil {
		a.touchUI(editorGroupRegion(editorScopeForTab(t), group))
	}
}

// panePreviewKey identifies one pane's document, so two panes showing a preview
// never share element keys.
func panePreviewKey(scope editorScope, group int, file *workspaceFile) string {
	return fmt.Sprintf("%s-%d-%s", scope.key(), group, editorDocumentKey(file.Path))
}

func (a *desktop) workspaceFilePreviewView(file *workspaceFile, scope editorScope, group int) *markdown.ViewElement {
	suffix := panePreviewKey(scope, group, file)
	switch workspaceFileKindForPath(file.Path) {
	case workspaceFileMarkdown:
		var position *ui.ScrollState
		if tab := a.fileMarkdownFind(scope, group, file); tab != nil {
			position = tab.scroll
		}
		return a.markdownFilePreviewView(file, suffix, position)
	}
	a.requestWorkspaceFilePreview(file, scope, group)
	key := workspaceFilePreviewKeyFor(scope, file)
	surface := a.workspacePreview.mountedFor(key)
	if surface == nil {
		surface = a.workspacePreview.retainedImageFor(key)
	}

	if surface != nil {
		if videoSurface, ok := surface.(*nativeVideoPreview); ok {
			a.workspaceVideoView(file, videoSurface)
			return nil
		}
		ui.WebView(surface.Native()).Key("workspace-file-preview").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return nil
	}
	ui.Box().Key("workspace-file-preview-loading-"+suffix).Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Gap(gapField)).Children(func() {
			ui.Spinner().Key("workspace-file-preview-spinner").Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Accent))

			ui.Text(locales.Text("正在加载预览…")).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		})
	})
	return nil
}
