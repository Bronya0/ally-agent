// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChatSearchPreservesMessageLineBreaks(t *testing.T) {
	for _, source := range []string{
		"第一项\n第二项",
		"第一项\r\n第二项",
		"**第一项\n第二项**",
		"[第一项\n第二项](https://example.com)",
	} {
		projection := chatSearchMarkdownText(source)
		if len(projection.blocks) != 1 {
			t.Fatalf("%q: expected one paragraph, got %d", source, len(projection.blocks))
		}
		block := projection.blocks[0]
		for _, preserve := range []bool{false, true} {
			var rendered strings.Builder
			breaks := 0
			for _, run := range block.runs {
				text := block.text[run.visibleStart:run.visibleEnd]
				span := chatSearchStyledSpan(text, run, markdownColors{}, "", 14, ui.Span{}, preserve)
				rendered.WriteString(span.Text)
				if run.softBreak {
					breaks++
					if !strings.Contains(source[run.sourceStart:run.sourceEnd], "\n") {
						t.Fatalf("%q: break mapped to non-newline source", source)
					}
				}
			}
			want := "第一项 第二项"
			if preserve {
				want = "第一项\n第二项"
			}
			if got := rendered.String(); got != want || breaks != 1 {
				t.Fatalf("%q preserve=%v: got %q (%d breaks), want %q", source, preserve, got, breaks, want)
			}
		}
		start := strings.Index(block.text, "第二项")
		from, to, ok := chatSearchMarkdownSourceRange(projection, start, start+len("第二项"))
		if !ok || source[from:to] != "第二项" {
			t.Fatalf("%q: search offsets changed: [%d:%d], valid=%v", source, from, to, ok)
		}
	}
}
