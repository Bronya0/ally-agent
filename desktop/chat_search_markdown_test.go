// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestChatSearchMarkdownProjectionUsesVisibleInlineText(t *testing.T) {
	src := "**bold** and *italic* with `code` and [link label](https://hidden.invalid)\nnext"
	p := chatSearchMarkdownText(src)
	want := "bold and italic with code and link label next"
	if p.text != want {
		t.Fatalf("visible text = %q, want %q", p.text, want)
	}
	for _, hidden := range []string{"https://hidden.invalid", "**", "`"} {
		if strings.Contains(p.text, hidden) {
			t.Fatalf("projection exposed Markdown syntax or destination %q: %q", hidden, p.text)
		}
	}
	for _, query := range []string{"bold", "italic", "code", "link label"} {
		start := strings.Index(p.text, query)
		gotStart, gotEnd, ok := chatSearchMarkdownSourceRange(p, start, start+len(query))
		if !ok || src[gotStart:gotEnd] != query {
			t.Errorf("%q maps to source [%d:%d] (%q), ok=%v", query, gotStart, gotEnd, src[gotStart:gotEnd], ok)
		}
	}
	if strings.Contains(p.text, "hidden.invalid") {
		t.Fatal("link destination must not be searchable")
	}
	wantStyles := map[string]chatSearchMarkdownRun{
		"bold":   {bold: true},
		"italic": {italic: true},
		"code":   {code: true},
	}
	for _, run := range p.blocks[0].runs {
		value := p.text[run.visibleStart:run.visibleEnd]
		if want, ok := wantStyles[value]; ok && (run.bold != want.bold || run.italic != want.italic || run.code != want.code) {
			t.Errorf("%q style = %+v, want %+v", value, run, want)
		}
		if value != "code" && run.code {
			t.Errorf("%q unexpectedly inherited inline code styling", value)
		}
		if value == "link label" && run.linkDest != "https://hidden.invalid" {
			t.Errorf("link label destination = %q", run.linkDest)
		}
	}
}

func TestChatSearchMarkdownProjectionSkipsUnhighlightableBlocks(t *testing.T) {
	src := "plain needle\n\n![needle](image.png)\n\n<div>needle</div>\n\n\\(needle\\)\n\nlast needle"
	p := chatSearchMarkdownText(src)
	if strings.Contains(p.text, "![") || strings.Contains(p.text, "<div>") || strings.Contains(p.text, "\\(needle\\)") {
		t.Fatalf("unsupported syntax leaked into visible projection: %q", p.text)
	}
	if strings.Count(p.text, "needle") != 2 {
		t.Fatalf("projection contains %d needle hits, want only the two plain-text blocks: %q", strings.Count(p.text, "needle"), p.text)
	}
}

func TestChatSearchScansVisibleMarkdownAndMapsToSource(t *testing.T) {
	src := "**needle** [needle label](https://hidden.invalid)\n\n![needle image](asset.png)"
	conv := searchTranscript(searchMessage("assistant", src))
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"needle", 2}, // bold text and link label; image alt is intentionally excluded
		{"label", 1},
		{"hidden.invalid", 0},
		{"**", 0},
		{"needle image", 0},
	} {
		s := &chatSearch{Query: tc.query, MatchCase: true}
		matches := chatSearchCompute(conv, s)
		if len(matches) != tc.want {
			t.Errorf("query %q: matches=%d want=%d (%+v)", tc.query, len(matches), tc.want, matches)
		}
		if tc.query == "needle" && len(matches) > 0 && src[matches[0].Start:matches[0].End] != "needle" {
			t.Errorf("mapped match covers %q, want visible source text", src[matches[0].Start:matches[0].End])
		}
	}
}

func TestChatSearchExcludesToolCardContent(t *testing.T) {
	conv := searchTranscript(
		searchMessage("assistant", "visible needle"),
		map[string]any{"role": "tool_call", "toolCallId": "call-1", "content": "needle in tool result", "args": map[string]any{"q": "needle"}},
	)
	s := &chatSearch{Query: "needle", MatchCase: true}
	matches := chatSearchCompute(conv, s)
	if len(matches) != 1 || matches[0].Message != 0 {
		t.Fatalf("matches = %+v, want only the visible assistant message", matches)
	}
}

func TestChatSearchHighlightPreservesLinkInteraction(t *testing.T) {
	content := "**bold** [needle link](https://go.dev) and `code`"
	conv := &conversation{ID: "search-link", Workspace: t.TempDir(), Messages: []map[string]any{searchMessage("assistant", content)}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	conv.uiState().Search = chatSearch{Open: newViewValue(true), Query: "needle"}
	a.chatSearchMatches(conv)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		markdown.View(content, a.markdownOptions(conv, 0))
	}, 700, 300)
	if err := tester.Click("needle link"); err != nil {
		t.Fatalf("click search result: %v; rendered text=%q", err, tester.Texts())
	}
	if got := tester.OpenedURLs(); !slices.Equal(got, []string{"https://go.dev"}) {
		t.Fatalf("search-highlighted link opened %q, want https://go.dev", got)
	}
}

func TestChatSearchMarkdownProjectionIncludesTableCells(t *testing.T) {
	src := "| Name | Value |\n| --- | --- |\n| **needle** | [needle label](https://hidden.invalid) |\n"
	projection := chatSearchMarkdownText(src)
	if got := strings.Count(projection.text, "needle"); got != 2 {
		t.Fatalf("table projection contains %d needle occurrences, want 2: %q", got, projection.text)
	}
	conv := searchTranscript(searchMessage("assistant", src))
	s := &chatSearch{Query: "needle", MatchCase: true}
	matches := chatSearchCompute(conv, s)
	s.cache = matches
	if len(matches) != 2 {
		t.Fatalf("table search matches = %+v, want header/body cells", matches)
	}
	for _, match := range matches {
		if got := src[match.Start:match.End]; got != "needle" {
			t.Errorf("match maps to %q, want visible cell text", got)
		}
	}
	doc := parser.Parse(src)
	highlighted := 0
	for i := 0; i < doc.Len(); i++ {
		if doc.Block(i).Kind != parser.TableCell {
			continue
		}
		text, spans, base, ok := chatSearchBlockSpans(doc, i, 0, s)
		if !ok {
			continue
		}
		highlighted++
		if len(spans) != 1 || text[spans[0][0]:spans[0][1]] != "needle" || src[base+spans[0][0]:base+spans[0][1]] != "needle" {
			t.Errorf("table cell %d highlight = %q spans=%v base=%d", i, text, spans, base)
		}
	}
	if highlighted != 2 {
		t.Fatalf("highlighted table cells = %d, want 2", highlighted)
	}
}

func TestChatSearchOmitsMatchesThatCannotBeHighlighted(t *testing.T) {
	for _, tc := range []struct {
		name, content string
	}{
		{"mixed-table", "| value | image |\n| --- | --- |\n| needle | ![alt](image.png) |\n"},
		{"oversized-code", "```\n" + strings.Repeat("needle\n", chatSearchCodeMaxLines+1) + "```\n"},
		{"oversized-code-bytes", "```\n" + strings.Repeat("x", chatSearchCodeMaxBytes) + " needle\n```\n"},
		{"too-many-code-hits", "```\n" + strings.Repeat("needle\n", chatSearchCodeMaxSpans+1) + "```\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &chatSearch{Query: "needle", MatchCase: true}
			matches, incomplete := chatSearchComputeBounded(searchTranscript(searchMessage("assistant", tc.content)), s)
			if len(matches) != 0 || incomplete || !s.highlightSkipped {
				t.Fatalf("matches=%+v incomplete=%v highlightSkipped=%v; unhighlightable results must be omitted and reported distinctly", matches, incomplete, s.highlightSkipped)
			}
		})
	}
}

func TestChatSearchDoesNotCountTruncatedTableOrCodeTail(t *testing.T) {
	for _, tc := range []struct {
		name, content, prefix string
	}{
		{"table", "| A |\n| --- |\n| needle |\n" + strings.Repeat("tail", 32), "| A |\n| --- |\n| needle |\n"},
		{"code", "```go\nneedle\n" + strings.Repeat("tail\n", 32) + "```\n", "```go\nneedle\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.HasPrefix(tc.content, tc.prefix) {
				t.Fatal("bad fixture prefix")
			}
			msg := searchMessage("assistant", tc.content)
			s := &chatSearch{Query: "needle", MatchCase: true}
			matches, incomplete := chatSearchScanMessage(msg, 0, s, len(tc.prefix), nil)
			if len(matches) != 0 || !incomplete {
				t.Fatalf("matches=%+v incomplete=%v; truncated tail should not contribute unhighlightable hits", matches, incomplete)
			}
		})
	}
}

func TestChatSearchMarkdownProjectionMapsSoftBreak(t *testing.T) {
	src := "alpha\nbeta"
	p := chatSearchMarkdownText(src)
	if p.text != "alpha beta" {
		t.Fatalf("soft break projection = %q, want %q", p.text, "alpha beta")
	}
	start := strings.Index(p.text, "alpha beta")
	gotStart, gotEnd, ok := chatSearchMarkdownSourceRange(p, start, start+len("alpha beta"))
	if !ok || src[gotStart:gotEnd] != src {
		t.Fatalf("cross-break range = [%d:%d] (%q), ok=%v", gotStart, gotEnd, src[gotStart:gotEnd], ok)
	}
}

// Binary range lookup must match the old full traversal, including visible
// separators with no source token, partial formatting runs and multibyte text.
func TestChatSearchIndexedMarkdownRangeMatchesLinearTraversal(t *testing.T) {
	src := "# 标题 **bold**\n\nFirst *emphasized* paragraph\nsoft break\n\n" +
		"```go\nfoo\nbar\n```\n\n| One | Two |\n| --- | --- |\n| 中 | [link](https://example.com) |\n"
	p := chatSearchMarkdownText(src)
	for start := range p.text {
		for end := start + 1; end <= len(p.text); end++ {
			if end < len(p.text) && !utf8.RuneStart(p.text[end]) {
				continue
			}
			wantStart, wantEnd, wantOK := -1, -1, false
			for _, b := range p.blocks {
				for _, r := range b.runs {
					vs, ve := b.visibleStart+r.visibleStart, b.visibleStart+r.visibleEnd
					left, right := max(start, vs), min(end, ve)
					if left >= right {
						continue
					}
					rs, re := r.sourceStart, r.sourceEnd
					if ve-vs == re-rs {
						rs, re = rs+left-vs, rs+right-vs
					}
					if wantStart < 0 || rs < wantStart {
						wantStart = rs
					}
					wantEnd = max(wantEnd, re)
				}
			}
			wantOK = wantStart >= 0 && wantEnd > wantStart
			gotStart, gotEnd, gotOK := chatSearchMarkdownSourceRange(p, start, end)
			if gotOK != wantOK || gotStart != wantStart || gotEnd != wantEnd {
				t.Fatalf("visible [%d:%d] %q: got %d,%d,%v; want %d,%d,%v", start, end, p.text[start:end], gotStart, gotEnd, gotOK, wantStart, wantEnd, wantOK)
			}
		}
	}
}

func TestChatSearchBlockLookupHandlesReorderedProjection(t *testing.T) {
	source := "first paragraph\n\nsecond paragraph\n\nthird paragraph"
	doc := parser.Parse(source)
	p := chatSearchMarkdownText(source)
	if !p.sourceSorted {
		t.Fatal("ordinary paragraphs should use indexed lookup")
	}
	s := &chatSearch{markdownCache: map[int]chatSearchMarkdownCacheEntry{0: {source: source, projection: p}}}
	for _, sorted := range []bool{true, false} {
		if !sorted {
			slices.Reverse(p.blocks)
			p.sourceSorted = false
			s.markdownCache[0] = chatSearchMarkdownCacheEntry{source: source, projection: p}
		}
		for i := 1; i < doc.Len(); i++ {
			got, ok := chatSearchBlockProjectionFor(doc, i, 0, s)
			want, wantOK := chatSearchMarkdownInlineBlock(doc, i)
			if ok != wantOK || got.text != want.text {
				t.Fatalf("sorted=%v block=%d: got %q, want %q", sorted, i, got.text, want.text)
			}
		}
	}
}

func TestChatSearchPlainParagraphMatchesParserProjection(t *testing.T) {
	plain := []string{
		"record-123 plain text    ", "Hello, World! Is this plain? Yes.", "A: B; C -- D", "A... B --- C",
		"你好，世界！明天见。", "Été α β K ſ 123", "a\u0301 b", "Alpha beta",
	}
	for _, src := range plain {
		text, ok := chatSearchPlainParagraph(src)
		p := chatSearchMarkdownText(src)
		if !ok || p.incomplete || p.text != text {
			t.Fatalf("%q: plain=%q/%v parser=%q incomplete=%v", src, text, ok, p.text, p.incomplete)
		}
		for _, query := range []chatSearchQueryOptions{
			{query: "a"}, {query: "K"}, {query: "é"}, {query: "世界"}, {query: "beta", wholeWord: true},
			{query: "^[[:alpha:]]+", regexp: true, matchCase: true}, {query: "\\s+", regexp: true},
			{query: "text", matchCase: true, wholeWord: true},
		} {
			s := &chatSearch{Query: query.query, MatchCase: query.matchCase, WholeWord: query.wholeWord, Regexp: query.regexp}
			re, err := s.chatSearchPattern()
			if err != nil {
				t.Fatal(err)
			}
			spans, limited := chatSearchSpansBounded(p.text, s, re, chatSearchMaxMatches)
			var want []chatSearchMatch
			for _, span := range spans {
				start, end, ok := chatSearchMarkdownSourceRange(p, span[0], span[1])
				if ok {
					want = append(want, chatSearchMatch{Message: 0, Start: start, End: end})
				}
			}
			got, truncated := chatSearchScanMessage(searchMessage("assistant", src), 0, s, len(src), nil)
			if !slices.Equal(got, want) || truncated != limited || s.highlightSkipped || len(s.markdownCache) != 0 {
				t.Fatalf("plain %q query=%+v: got=%v want=%v truncated=%v", src, query, got, want, truncated)
			}
		}
	}
	for _, src := range []string{
		"# heading", "- list", "  indented", "1. list", "hello **bold**", "hello\nworld",
		"hello [link](https://example.com)", "hello www.example.com", "hello WWW.example.com", "hello WwW.example.com", "hello &amp;",
		"hello ![image](asset.png)", "hello $math$", "hello\tworld",
	} {
		if _, ok := chatSearchPlainParagraph(src); ok {
			t.Fatalf("Markdown/whitespace syntax incorrectly took fast path: %q", src)
		}
	}
}

func TestChatSearchPlainParagraphRespectsUTF8Budget(t *testing.T) {
	src := "Alpha 中文 needle  "
	for budget := range len(src) + 1 {
		if budget == 0 {
			continue
		}
		prefix := src[:budget]
		for !utf8.ValidString(prefix) {
			prefix = prefix[:len(prefix)-1]
		}
		p := chatSearchMarkdownText(prefix)
		for _, query := range []string{"Alpha", "中", "中文", "needle", "文 needle", "中文 "} {
			s := &chatSearch{Query: query, MatchCase: true}
			spans := chatSearchSpans(p.text, s, nil, chatSearchMaxMatches)
			var want []chatSearchMatch
			for _, span := range spans {
				start, end, ok := chatSearchMarkdownSourceRange(p, span[0], span[1])
				if ok {
					want = append(want, chatSearchMatch{Start: start, End: end})
				}
			}
			got, truncated := chatSearchScanMessage(searchMessage("assistant", src), 0, s, budget, nil)
			if !slices.Equal(got, want) || truncated != (budget < len(src)) {
				t.Fatalf("budget=%d query=%q: got=%v want=%v truncated=%v", budget, query, got, want, truncated)
			}
		}
	}
}
