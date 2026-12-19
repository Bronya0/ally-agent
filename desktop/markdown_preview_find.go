// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const markdownFindAnchor = "ally-preview-find"

type markdownFindBlock struct {
	index  int
	text   string // visible text, not its Markdown delimiters or link target
	folded string
}

type markdownFindHit struct {
	block  int
	text   string
	folded string
	end    int // cumulative match count; multiple occurrences can share a block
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

func (a *desktop) fileMarkdownFind(scope editorScope, group int, file *workspaceFile) *markdownPreviewFind {
	pane := a.editorState(scope).Groups[group]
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

func markdownFindFocus(scope editorScope, group int, file *workspaceFile) string {
	return "markdown-search-" + panePreviewKey(scope, group, file)
}

func (a *desktop) openMarkdownFind(scope editorScope, group int, file *workspaceFile) {
	if st := a.fileMarkdownFind(scope, group, file); st != nil {
		st.open.Set(true)
		a.focusValue().Set(markdownFindFocus(scope, group, file))
	}
}

func (a *desktop) closeMarkdownFind(scope editorScope, group int, file *workspaceFile, st *markdownPreviewFind) {
	st.open.Set(false)
	st.source, st.needle, st.blocks, st.hits, st.total = "", "", nil, nil, 0
	if key := markdownFindFocus(scope, group, file); a.focusValue().Peek() == key {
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
				st.blocks = append(st.blocks, markdownFindBlock{i, text, strings.ToLower(text)})
			}
		}
	}
	if st.needle == q {
		return
	}
	st.needle, st.hits, st.total = q, st.hits[:0], 0
	for _, b := range st.blocks {
		if n := strings.Count(b.folded, q); n > 0 {
			st.total += n
			st.hits = append(st.hits, markdownFindHit{b.index, b.text, b.folded, st.total})
		}
	}
}

// findExcerpt shows the selected occurrence in context without changing or
// reparsing the mounted Markdown. Offsets are converted through runes because
// Unicode case folding can change UTF-8 byte lengths.
func (st *markdownPreviewFind) findExcerpt(current int) (string, string, string) {
	if st.total == 0 || st.needle == "" {
		return "", "", ""
	}
	current = min(max(current, 0), st.total-1)
	j := sort.Search(len(st.hits), func(j int) bool { return st.hits[j].end > current })
	hit := st.hits[j]
	previous := 0
	if j > 0 {
		previous = st.hits[j-1].end
	}
	start := 0
	for n := previous; n <= current; n++ {
		pos := strings.Index(hit.folded[start:], st.needle)
		if pos < 0 {
			return "", "", ""
		}
		start += pos
		if n < current {
			start += len(st.needle)
		}
	}
	from := utf8.RuneCountInString(hit.folded[:start])
	to := from + utf8.RuneCountInString(st.needle)
	// Find byte boundaries without allocating a rune slice for the whole block.
	left, matchStart, matchEnd, end, right := -1, -1, -1, -1, -1
	leftRune, matchEndRune := max(0, from-35), min(to, from+80)
	for i, n := 0, 0; ; n++ {
		if n == leftRune {
			left = i
		}
		if n == from {
			matchStart = i
		}
		if n == matchEndRune {
			matchEnd = i
		}
		if n == to {
			end = i
		}
		if n == to+35 || i == len(hit.text) {
			right = i
			break
		}
		_, size := utf8.DecodeRuneInString(hit.text[i:])
		i += size
	}
	if matchStart < 0 || matchEnd < 0 || end < 0 {
		return "", "", ""
	}
	before, after := hit.text[left:matchStart], hit.text[end:right]
	if leftRune > 0 {
		before = "…" + before
	}
	if right < len(hit.text) {
		after += "…"
	}
	match := hit.text[matchStart:matchEnd]
	if matchEndRune < to {
		match += "…"
	}
	oneLine := func(text string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return ' '
			}
			return r
		}, text)
	}
	return oneLine(before), oneLine(match), oneLine(after)
}

func (a *desktop) markdownFindBar(st *markdownPreviewFind, file *workspaceFile, scope editorScope, group int, view *markdown.ViewElement) {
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
		closeFind := func() { a.closeMarkdownFind(scope, group, file, st) }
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
				FocusBind(a.focusValue(), markdownFindFocus(scope, group, file))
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
		ui.Dynamic(func() {
			st.match(source, st.query.Get(), file.MD.Extensions)
			before, match, after := st.findExcerpt(st.current.Get())
			if match == "" {
				return
			}
			ui.Spans([]ui.Span{
				{Text: before},
				{Text: match, Style: s.Of(s.Background(s.Palette.Accent), s.TextColor(s.Palette.Background))},
				{Text: after},
			}).Key("markdown-find-excerpt").Style(s.Width(s.Fill), s.Padding(2, 8, 5, 8), s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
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
