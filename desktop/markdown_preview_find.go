// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"sort"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const markdownFindAnchor = "ally-preview-find"

type markdownFindBlock struct {
	index int
	text  string // folded visible text, not its Markdown delimiters or link target
}

type markdownFindHit struct {
	block int
	end   int // cumulative match count; multiple occurrences can share a block
}

type markdownPreviewFind struct {
	scroll  *ui.ScrollState // reading position is local to this copy of the tab
	open    *ui.Signal[bool]
	query   *ui.Signal[string]
	current *ui.Signal[int]
	source  string
	ext     parser.Extensions
	blocks  []markdownFindBlock
	needle  string
	hits    []markdownFindHit
	total   int
}

func markdownFindAvailable(file *workspaceFile) bool {
	return file != nil && file.MarkupPreview && !file.loadFailed && file.PreviewError == "" &&
		workspaceFileKindForPath(file.Path) == workspaceFileMarkdown && file.Editor != nil &&
		file.Editor.Buffer != nil && file.Editor.Buffer.Len() <= maxMarkdownPreviewBytes
}

func (a *desktop) fileMarkdownFind(root string, group int, file *workspaceFile) *markdownPreviewFind {
	pane := a.editorState(root).Groups[group]
	if pane == nil {
		return nil
	}
	if pane.markdownFind == nil {
		pane.markdownFind = map[string]*markdownPreviewFind{}
	}
	key := editorDocumentKey(file.Path)
	st := pane.markdownFind[key]
	if st == nil {
		st = &markdownPreviewFind{open: ui.NewSignal(false), query: ui.NewSignal(""), current: ui.NewSignal(0), scroll: ui.NewScrollState()}
		pane.markdownFind[key] = st
	}
	return st
}

func markdownFindFocus(root string, group int, file *workspaceFile) string {
	return "markdown-search-" + panePreviewKey(root, group, file)
}

func (a *desktop) openMarkdownFind(root string, group int, file *workspaceFile) {
	if st := a.fileMarkdownFind(root, group, file); st != nil {
		st.open.Set(true)
		a.focusValue().Set(markdownFindFocus(root, group, file))
	}
}

func (a *desktop) closeMarkdownFind(root string, group int, file *workspaceFile, st *markdownPreviewFind) {
	st.open.Set(false)
	st.source, st.needle, st.blocks, st.hits, st.total = "", "", nil, nil, 0
	if key := markdownFindFocus(root, group, file); a.focusValue().Peek() == key {
		a.focusValue().Set("")
	}
}

func markdownFindText(doc *parser.Document, i int) string {
	switch b := doc.Block(i); b.Kind {
	case parser.Paragraph, parser.Heading, parser.TableCell:
		in := doc.Inlines(i)
		// The native view renders inline formatting tags, not their spelling.
		var text strings.Builder
		for _, token := range in {
			switch token.Kind {
			case parser.Text, parser.Code, parser.Math, parser.Mention, parser.Reference:
				text.WriteString(token.Text)
			case parser.SoftBreak, parser.LineBreak:
				text.WriteByte(' ')
			}
		}
		return text.String()
	case parser.CodeBlock:
		if strings.EqualFold(b.Info(), "mermaid") {
			return ""
		}
		fallthrough
	case parser.HTMLBlock, parser.MathBlock:
		return doc.Lines(i)
	}
	return ""
}

func (st *markdownPreviewFind) match(source, query string, ext parser.Extensions) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		st.needle, st.hits, st.total = "", nil, 0
		return
	}
	if ext == 0 {
		ext = parser.Default
	}
	if st.blocks == nil || st.source != source || st.ext != ext {
		doc := parser.New(ext)
		doc.Set(source)
		st.source, st.ext, st.needle = source, ext, ""
		st.blocks = make([]markdownFindBlock, 0)
		for i := 1; i < doc.Len(); i++ {
			if text := markdownFindText(doc, i); text != "" {
				st.blocks = append(st.blocks, markdownFindBlock{i, strings.ToLower(text)})
			}
		}
	}
	if st.needle == q {
		return
	}
	st.needle, st.hits, st.total = q, st.hits[:0], 0
	for _, b := range st.blocks {
		if n := strings.Count(b.text, q); n > 0 {
			st.total += n
			st.hits = append(st.hits, markdownFindHit{b.index, st.total})
		}
	}
}

func (a *desktop) markdownFindBar(st *markdownPreviewFind, file *workspaceFile, root string, group int, view *markdown.ViewElement) {
	ui.Show(st.open.Get, func() {
		source := markdownPreviewSource(file)
		step := func(delta int) {
			st.match(source, st.query.Peek(), file.MD.Extensions)
			if st.total == 0 {
				st.current.Set(0)
				return
			}
			i := 0
			if delta != 0 {
				i = (min(st.current.Peek(), st.total-1) + delta + st.total) % st.total
			}
			st.current.Set(i)
			block := st.hits[sort.Search(len(st.hits), func(j int) bool { return st.hits[j].end > i })].block
			// Only this synchronous jump may resolve the synthetic anchor;
			// normal document links still use the renderer's real anchors.
			file.mdFindJump = block
			view.ScrollToAnchor(markdownFindAnchor)
			file.mdFindJump = 0
		}
		closeFind := func() { a.closeMarkdownFind(root, group, file, st) }
		count := func() string {
			st.match(source, st.query.Get(), file.MD.Extensions)
			n := st.total
			if n == 0 {
				return "0/0"
			}
			return fmt.Sprintf("%d/%d", min(st.current.Get()+1, n), n)
		}
		ui.Row().Key("markdown-find-bar").Style(s.Align(s.Center), s.Gap(4), s.Padding(3, 8), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
			label := locales.Text("搜索")
			input := uikit.InputSignal(st.query).Placeholder(label)
			input.Key("markdown-find-query").Label(label).Style(s.MinWidth(0), s.Grow(1), s.Height(26)).
				FocusBind(a.focusValue(), markdownFindFocus(root, group, file))
			input.OnChange(func() { step(0) }).OnTextKey(func(key ui.TextKey) bool {
				switch key.Key {
				case ui.KeyEscape:
					closeFind()
				case ui.KeyEnter:
					if key.Mods&ui.Shift != 0 {
						step(-1)
					} else {
						step(1)
					}
				default:
					return false
				}
				return true
			})
			ui.Text(count).Style(s.FontSize(fsTiny), s.NoShrink(true))
			flat("↑").Label(locales.Text("上一个")).KeepFocus().OnClick(func() { step(-1) })
			flat("↓").Label(locales.Text("下一个")).KeepFocus().OnClick(func() { step(1) })
			iconAction("markdown-find-close", locales.Text("关闭"), "close", 22, closeFind)
		})
	})
}

func moveMarkdownFind(source, target *editorGroupState, path string, targetHadTab bool) {
	key := editorDocumentKey(path)
	st := source.markdownFind[key]
	delete(source.markdownFind, key)
	if st != nil && !targetHadTab {
		if target.markdownFind == nil {
			target.markdownFind = map[string]*markdownPreviewFind{}
		}
		target.markdownFind[key] = st
	}
}
