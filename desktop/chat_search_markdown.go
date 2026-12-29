// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// chatSearchMarkdownRun maps a visible UTF-8 byte range back to its source
// range. Non-exact runs (for example a soft break) map as a single unit.
type chatSearchMarkdownRun struct {
	visibleStart, visibleEnd int
	sourceStart, sourceEnd   int
	linkDest                 string
	link, linkPending        bool
	bold, italic, strike     bool
	code, softBreak          bool
}

type chatSearchMarkdownBlock struct {
	start, end           int
	visibleStart         int
	text                 string
	runs                 []chatSearchMarkdownRun
	codeBlock, tableCell bool
	tableTail            bool
}

type chatSearchMarkdown struct {
	text       string
	blocks     []chatSearchMarkdownBlock
	incomplete bool
	// sourceSorted is verified as the visible projection is appended. The
	// parser may expose a reordered source block, so keep a fallback for
	// those documents instead of assuming source order.
	sourceSorted bool
}

// chatSearchPlainParagraph recognizes a deliberately small subset of
// Markdown whose visible projection is exactly the original single line,
// excluding trailing spaces. Anything that could introduce a block, inline
// formatting, a link, an entity, or transformed whitespace uses the parser.
// This keeps cold searches of many short plain messages from constructing
// and retaining a heavyweight Markdown projection for every nonmatching row.
func chatSearchPlainParagraph(src string) (string, bool) {
	first, _ := utf8.DecodeRuneInString(src)
	if !unicode.IsLetter(first) {
		return "", false
	}
	for i, r := range src {
		// Keep every case variant of a bare WWW. link on the parser path.
		if r == '.' && i >= 3 && strings.EqualFold(src[i-3:i], "www") {
			return "", false
		}
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		case r == ' ', r == '-', r == '.', r == ',', r == '!', r == '?', r == ';', r == ':':
		case r == '。', r == '，', r == '！', r == '？', r == '；', r == '：', r == '、':
		case r >= utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)):
		default:
			return "", false
		}
	}
	return strings.TrimRight(src, " "), true
}

// chatSearchMarkdownText projects only text that the regular Markdown renderer
// shows in paragraphs, headings, table cells and code blocks. Blocks with images, HTML, math or
// footnote references are left to the native renderer rather than flattened.
// Code fences remain handled by the existing code-block path.
func chatSearchMarkdownText(src string) chatSearchMarkdown {
	doc := parser.Parse(src)
	out := chatSearchMarkdown{sourceSorted: true}
	for i := 1; i < doc.Len(); i++ {
		b := doc.Block(i)
		var block chatSearchMarkdownBlock
		var ok bool
		switch b.Kind {
		case parser.Paragraph, parser.Heading:
			block, ok = chatSearchMarkdownInlineBlock(doc, i)
			if !ok {
				out.incomplete = true
			}
		case parser.Table:
			// A single unsupported cell excludes the whole table. Roll back
			// its blocks before assigning any visible offsets.
			base := len(out.blocks)
			tail := chatSearchMarkdownTableAtTail(doc, i)
		table:
			for row := i + 1; row < b.Next; row = doc.Block(row).Next {
				for cell := row + 1; cell < doc.Block(row).Next; cell = doc.Block(cell).Next {
					block, ok = chatSearchMarkdownInlineBlock(doc, cell)
					if !ok {
						clear(out.blocks[base:])
						out.blocks = out.blocks[:base]
						out.incomplete = true
						break table
					}
					if block.text != "" {
						block.tableCell, block.tableTail = true, tail
						out.blocks = append(out.blocks, block)
					}
				}
			}
			i = b.Next - 1
			continue
		case parser.CodeBlock:
			block, ok = chatSearchMarkdownCodeBlock(doc, i)
			if !ok {
				out.incomplete = true
			}
		default:
			if b.Kind == parser.HTMLBlock || b.Kind == parser.MathBlock {
				out.incomplete = true
			}
			continue
		}
		if ok && block.text != "" {
			out.blocks = append(out.blocks, block)
		}
	}
	if len(out.blocks) == 1 {
		out.text = out.blocks[0].text
		return out
	}
	// Blocks and the searchable document share one backing string.
	size := len(out.blocks)
	for i := range out.blocks {
		size += len(out.blocks[i].text)
	}
	var text strings.Builder
	text.Grow(size)
	for i := range out.blocks {
		block := &out.blocks[i]
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		block.visibleStart = text.Len()
		text.WriteString(block.text)
		block.text = text.String()[block.visibleStart:]
		if i > 0 && out.blocks[i-1].start > block.start {
			out.sourceSorted = false
		}
	}
	out.text = text.String()
	return out
}

func chatSearchMarkdownTableAtTail(doc *parser.Document, index int) bool {
	block := doc.Block(index)
	tail := doc.Source()[block.End:]
	if strings.Trim(tail, " |\t\r\n") != "" {
		return false
	}
	breaks := strings.Count(tail, "\n") + strings.Count(tail, "\r") - strings.Count(tail, "\r\n")
	return breaks < 2
}

func chatSearchMarkdownCodeBlock(doc *parser.Document, index int) (chatSearchMarkdownBlock, bool) {
	b := doc.Block(index)
	if b.End-b.Start > chatSearchCodeMaxBytes || doc.LineCount(index) > chatSearchCodeMaxLines {
		return chatSearchMarkdownBlock{}, false
	}
	block := chatSearchMarkdownBlock{start: b.Start, end: b.End, codeBlock: true}
	var text strings.Builder
	for lineIndex := 0; lineIndex < doc.LineCount(index); lineIndex++ {
		line, sourceStart := doc.Line(index, lineIndex)
		sourceStart -= chatSearchCodePad(doc.Source(), line, sourceStart)
		if lineIndex > 0 {
			text.WriteByte('\n')
		}
		start := text.Len()
		text.WriteString(line)
		if line != "" {
			block.runs = append(block.runs, chatSearchMarkdownRun{visibleStart: start, visibleEnd: text.Len(), sourceStart: sourceStart, sourceEnd: sourceStart + len(line), code: true})
		}
	}
	block.text = text.String()
	return block, true
}

func chatSearchMarkdownInlineBlock(doc *parser.Document, index int) (chatSearchMarkdownBlock, bool) {
	b := doc.Block(index)
	in := doc.Inlines(index)
	var text strings.Builder
	var runs []chatSearchMarkdownRun
	var walk func(int, int, chatSearchMarkdownRun) bool
	walk = func(from, to int, style chatSearchMarkdownRun) bool {
		for k := from; k < to; k = in[k].Next {
			n := &in[k]
			switch n.Kind {
			case parser.Text, parser.Mention, parser.Reference:
				if n.Start < 0 || n.End < n.Start || n.End > len(doc.Source()) {
					return false
				}
				// These tokens are visible literally only when their source is the
				// same bytes. Refuse transformed entities rather than guess offsets.
				if doc.Source()[n.Start:n.End] != n.Text {
					return false
				}
				appendSearchMarkdownRun(&text, &runs, n.Text, n.Start, n.End, style)
			case parser.Code:
				if n.Start < 0 || n.End > len(doc.Source()) || n.End < n.Start {
					return false
				}
				raw := doc.Source()[n.Start:n.End]
				open := 0
				for open < len(raw) && raw[open] == '`' {
					open++
				}
				if open == 0 || open+len(n.Text) > len(raw) || raw[open:open+len(n.Text)] != n.Text {
					return false
				}
				codeStyle := style
				codeStyle.code = true
				appendSearchMarkdownRun(&text, &runs, n.Text, n.Start+open, n.Start+open+len(n.Text), codeStyle)
			case parser.SoftBreak:
				breakStyle := style
				breakStyle.softBreak = true
				appendSearchMarkdownRun(&text, &runs, " ", n.Start, n.End, breakStyle)
			case parser.LineBreak:
				appendSearchMarkdownRun(&text, &runs, "\n", n.Start, n.End, style)
			case parser.Emphasis, parser.Strong, parser.Strikethrough, parser.Link:
				childStyle := style
				switch n.Kind {
				case parser.Emphasis:
					childStyle.italic = true
				case parser.Strong:
					childStyle.bold = true
				case parser.Strikethrough:
					childStyle.strike = true
				case parser.Link:
					childStyle.linkDest, childStyle.link, childStyle.linkPending = n.Dest, true, n.Pending
				}
				if !walk(k+1, n.Next, childStyle) {
					return false
				}
			case parser.Image, parser.HTML, parser.Math, parser.FootnoteRef:
				// Keep the native block when its inline content cannot be recreated
				// faithfully by the overlay.
				return false
			default:
				return false
			}
		}
		return true
	}
	if !walk(0, len(in), chatSearchMarkdownRun{}) {
		return chatSearchMarkdownBlock{}, false
	}
	visible := text.String()
	lead := 0
	for lead < len(visible) {
		r, size := utf8.DecodeRuneInString(visible[lead:])
		if !unicode.IsSpace(r) {
			break
		}
		lead += size
	}
	end := len(visible)
	for end > lead {
		r, size := utf8.DecodeLastRuneInString(visible[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	if lead > 0 || end < len(visible) {
		trimmed := runs[:0]
		for _, run := range runs {
			left, right := max(lead, run.visibleStart), min(end, run.visibleEnd)
			if left >= right {
				continue
			}
			if run.visibleEnd-run.visibleStart == run.sourceEnd-run.sourceStart {
				run.sourceStart += left - run.visibleStart
				run.sourceEnd = run.sourceStart + right - left
			}
			run.visibleStart, run.visibleEnd = left-lead, right-lead
			trimmed = append(trimmed, run)
		}
		clear(runs[len(trimmed):])
		runs = trimmed
		visible = visible[lead:end]
	}
	return chatSearchMarkdownBlock{start: b.Start, end: b.End, text: visible, runs: runs}, true
}

func appendSearchMarkdownRun(text *strings.Builder, runs *[]chatSearchMarkdownRun, visible string, srcStart, srcEnd int, style chatSearchMarkdownRun) {
	if visible == "" {
		return
	}
	start := text.Len()
	text.WriteString(visible)
	style.visibleStart, style.visibleEnd = start, text.Len()
	style.sourceStart, style.sourceEnd = srcStart, srcEnd
	*runs = append(*runs, style)
}

// filterMarkdownHits compacts one message's bounded matches in place. Count
// against the original set: a multiline hit may belong to more than one block.
func filterMarkdownHits(hits []chatSearchMatch, blocks []chatSearchMarkdownBlock, size int, truncated bool) int {
	ordered := true
	for i := 1; i < len(hits); i++ {
		if hits[i].Start < hits[i-1].Start || hits[i].End < hits[i-1].End {
			ordered = false
			break
		}
	}
	var skip [chatSearchMaxMatches]bool
	for i := range blocks {
		b := &blocks[i]
		tail := truncated && ((b.codeBlock && b.end >= size-2) || (b.tableCell && b.tableTail))
		if !tail && (!b.codeBlock || len(hits) <= chatSearchCodeMaxSpans) {
			continue
		}
		if ordered {
			lo := sort.Search(len(hits), func(j int) bool { return hits[j].End > b.start })
			hi := sort.Search(len(hits), func(j int) bool { return hits[j].Start >= b.end })
			if tail || hi-lo > chatSearchCodeMaxSpans {
				for j := lo; j < hi; j++ {
					skip[j] = true
				}
			}
			continue
		}
		// Reordered source ranges cannot be searched by either endpoint.
		var overlap [chatSearchMaxMatches]int
		n := 0
		for j, hit := range hits {
			if hit.End > b.start && hit.Start < b.end {
				overlap[n] = j
				n++
			}
		}
		if tail || n > chatSearchCodeMaxSpans {
			for _, j := range overlap[:n] {
				skip[j] = true
			}
		}
	}
	kept := hits[:0]
	for i, hit := range hits {
		if !skip[i] {
			kept = append(kept, hit)
		}
	}
	return len(kept)
}

// chatSearchMarkdownSourceRange maps a visible match to the enclosing source
// range. A match may cross formatting boundaries; its source range then includes
// hidden delimiters, which are never themselves searchable.
func chatSearchMarkdownSourceRange(p chatSearchMarkdown, start, end int) (int, int, bool) {
	if start < 0 || end <= start || end > len(p.text) || !utf8.RuneStart(p.text[start]) || (end < len(p.text) && !utf8.RuneStart(p.text[end])) {
		return 0, 0, false
	}
	sourceStart, sourceEnd := -1, -1
	// The projected blocks and runs are appended in visible-text order.
	// Locate the first overlapping block and run rather than walking the
	// whole document for every match in a long answer.
	first := sort.Search(len(p.blocks), func(i int) bool {
		b := p.blocks[i]
		return b.visibleStart+len(b.text) > start
	})
	for _, b := range p.blocks[first:] {
		if b.visibleStart >= end {
			break
		}
		at := sort.Search(len(b.runs), func(i int) bool {
			return b.visibleStart+b.runs[i].visibleEnd > start
		})
		for _, r := range b.runs[at:] {
			r.visibleStart += b.visibleStart
			r.visibleEnd += b.visibleStart
			if r.visibleStart >= end {
				break
			}
			// Exact visible/source runs may be sliced to the matching subsection;
			// synthesized whitespace maps to its complete source token.
			left, right := max(start, r.visibleStart), min(end, r.visibleEnd)
			rs, re := r.sourceStart, r.sourceEnd
			if r.visibleEnd-r.visibleStart == r.sourceEnd-r.sourceStart {
				rs += left - r.visibleStart
				re = r.sourceStart + right - r.visibleStart
			}
			if sourceStart < 0 || rs < sourceStart {
				sourceStart = rs
			}
			if re > sourceEnd {
				sourceEnd = re
			}
		}
	}
	return sourceStart, sourceEnd, sourceStart >= 0 && sourceEnd > sourceStart
}
