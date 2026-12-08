// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestChatSearchRegexpPreservesOriginalContext(t *testing.T) {
	for _, tc := range []struct{ text, query string }{
		{"foofoo", "^foo"}, {"foofoo", `\bfoo`}, {"foofoo", "foo$"},
		{"foo\nfoo", "(?m)^foo"}, {"foo\nbar", "foo\\nbar"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			s := &chatSearch{Query: tc.query, Regexp: true, MatchCase: true}
			re := regexp.MustCompile(tc.query)
			var want [][2]int
			for _, loc := range re.FindAllStringIndex(tc.text, -1) {
				want = append(want, [2]int{loc[0], loc[1]})
			}
			if got := chatSearchSpans(tc.text, s, re, chatSearchMaxMatches); !reflect.DeepEqual(got, want) {
				t.Fatalf("matches=%v want=%v", got, want)
			}
		})
	}
}

func TestChatSearchLimitsRejectedRegexpCandidates(t *testing.T) {
	s := &chatSearch{Query: "a|$", Regexp: true, WholeWord: true}
	conv := searchTranscript(searchMessage("assistant", strings.Repeat("a", chatSearchMaxRegexCandidates+20)))
	matches, truncated := chatSearchComputeBounded(conv, s)
	if len(matches) != 0 || !truncated || !s.candidateTruncated {
		t.Fatal("candidate exhaustion was reported as a complete search")
	}
	s.Query = "z"
	if _, truncated := chatSearchComputeBounded(conv, s); truncated || s.candidateTruncated {
		t.Fatal("the next complete scan retained candidate exhaustion")
	}
}

func TestChatSearchBoundedPrefixSurvivesToolAppend(t *testing.T) {
	for _, limit := range []string{"bytes", "matches", "candidates"} {
		t.Run(limit, func(t *testing.T) {
			content := "needle " + strings.Repeat("x", chatSearchMaxBytes)
			query := chatSearch{Query: "needle"}
			switch limit {
			case "matches":
				content = strings.Repeat("needle ", chatSearchMaxMatches+1)
			case "candidates":
				content = "a " + strings.Repeat("a", chatSearchMaxRegexCandidates+20)
				query = chatSearch{Query: "a|$", Regexp: true, WholeWord: true}
			}
			conv := searchTranscript(searchMessage("assistant", content))
			conv.uiState().Search = query
			a, s := &desktop{}, &conv.uiState().Search
			first := a.chatSearchMatches(conv)
			if len(first) == 0 || (!s.scanTruncated && len(first) < chatSearchMaxMatches) {
				t.Fatal("fixture did not reach a search limit with a retained match")
			}
			truncated, candidates := s.scanTruncated, s.candidateTruncated
			a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "read-later", "name": "read"})
			s.lastCompute = time.Time{}
			got := a.chatSearchMatches(conv)
			if len(got) != len(first) || &got[0] != &first[0] || s.scanTruncated != truncated || s.candidateTruncated != candidates {
				t.Fatal("a non-searchable append rescanned or changed the bounded prefix")
			}
			conv.Messages[0]["content"] = "needle"
			invalidateChatSearch(conv)
			s.lastCompute = time.Time{}
			s.Query, s.Regexp, s.WholeWord = "needle", false, false
			got = a.chatSearchMatches(conv)
			if len(got) != 1 || got[0].Message != 0 || s.scanTruncated || s.candidateTruncated {
				t.Fatal("editing earlier text did not replace the bounded search")
			}
		})
	}
}

func TestChatSearchLiteralFoldAndNonOverlappingRanges(t *testing.T) {
	for _, tc := range []struct {
		text, query string
		want        [][2]int
	}{
		{"Μ μ µ", "µ", [][2]int{{0, 2}, {3, 5}, {6, 8}}},
		{"aaaaa", "aa", [][2]int{{0, 2}, {2, 4}}},
		{"aaab aaaB", "AAAB", [][2]int{{0, 4}, {5, 9}}},
	} {
		s := &chatSearch{Query: tc.query}
		if got := chatSearchSpans(tc.text, s, nil, 400); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%q/%q: matches=%v want=%v", tc.text, tc.query, got, tc.want)
		}
	}
}

func TestChatSearchHighlightsOnlyMessageMatches(t *testing.T) {
	source := "needle first\n\nneedle second"
	s := &chatSearch{Query: "^needle", Regexp: true}
	s.cache = chatSearchCompute(searchTranscript(searchMessage("assistant", source)), s)
	doc := parser.Parse(source)
	marked := 0
	for i := 0; i < doc.Len(); i++ {
		if _, spans, base, ok := chatSearchBlockSpans(doc, i, 0, s); ok {
			marked++
			if base+spans[0][0] != 0 {
				t.Fatal("a trimmed paragraph invented an anchored match")
			}
		}
	}
	if marked != 1 {
		t.Fatalf("marked %d blocks, want one", marked)
	}
}

func TestChatSearchMultilineCodeMatchProjectsOntoBothLines(t *testing.T) {
	source := "```go\nfoo\nbar\n```\n"
	doc := parser.Parse(source)
	s := &chatSearch{Query: "foo\\nbar", Regexp: true, frameDoc: doc}
	s.cache = chatSearchCompute(searchTranscript(searchMessage("assistant", source)), s)
	lines, starts, spans, ok := chatSearchCodeLines(s, 0, &markdown.CodeBlockView{Index: 1})
	if !ok || len(lines) != 2 || len(spans[0]) != 1 || len(spans[1]) != 1 || spans[0][0] != [2]int{0, 3} || spans[1][0] != [2]int{0, 3} {
		t.Fatalf("lines=%v starts=%v spans=%v drawn=%v", lines, starts, spans, ok)
	}
}

func TestChatSearchBlankCodeLinesRespectBudgets(t *testing.T) {
	for _, count := range []int{chatSearchCodeMaxLines + 1, chatSearchCodeMaxBytes + 1} {
		source := "```\nneedle\n" + strings.Repeat("\n", count) + "```\n"
		doc := parser.Parse(source)
		s := &chatSearch{Query: "needle", frameDoc: doc}
		s.cache = chatSearchCompute(searchTranscript(searchMessage("assistant", source)), s)
		if _, _, _, ok := chatSearchCodeLines(s, 0, &markdown.CodeBlockView{Index: 1}); ok {
			t.Fatal("blank lines bypassed the highlighted-code budget")
		}
	}
}

func TestChatSearchBarFitsNarrowTranscript(t *testing.T) {
	conv := &conversation{ID: "find", Workspace: t.TempDir()}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	conv.uiState().Search.Open = true
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column(c).FillWidth().Children(func() { a.chatSearchBar(c, conv) })
	}, 400, 200)
	for _, label := range []string{"上一个匹配", "下一个匹配", "关闭查找（Esc）"} {
		bounds, ok := tester.Find(label)
		if !ok || bounds.W < 24 || bounds.H < 24 {
			t.Fatalf("control %q is clipped: %+v", label, bounds)
		}
	}
}

func TestChatSearchOpeningClosesComposerPickers(t *testing.T) {
	conv := &conversation{ID: "find", Workspace: t.TempDir()}
	a := &desktop{page: "chat", tabs: []*conversation{conv}}
	st := conv.uiState()
	st.CmdOpen, st.Mention.Open, st.SessionsOpen = true, true, true
	a.openChatSearch(conv)
	if !st.Search.Open || st.CmdOpen || st.Mention.Open || st.SessionsOpen {
		t.Fatal("a composer picker retained keyboard ownership over transcript find")
	}
}

func TestChatSearchOldCodeHooksArePrunedWithMarkdown(t *testing.T) {
	conv := &conversation{ID: "find", Workspace: t.TempDir(), Messages: restoredHistory(120)}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	a.markdownOptions(conv, 0)
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatMessages(c, conv, 900)
	}, 900, 600)
	// The frame builds the rows in view; the next one prunes what they left.
	tt.Frame()
	tt.Frame()
	if conv.MD[0] != nil || conv.MDCodeBlock[0] != nil {
		t.Fatal("off-screen Markdown retained its code renderer and captured caches")
	}
}

func TestFileNameDialogEnterRunsValidation(t *testing.T) {
	conv := &conversation{ID: "files", Workspace: t.TempDir()}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
	a.filesF.NewOpen = true
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.filePromptDialog(c)
	}, 700, 400)
	if err := tester.Click("文件名称"); err != nil {
		t.Fatal(err)
	}
	tester.Type("bad/name")
	tester.Key(0, ui.KeyEnter)
	if a.filesF.PromptErr == "" || !a.filesF.NewOpen || a.filesF.NewName != "bad/name" {
		t.Fatal("Enter did not submit the current name through dialog validation")
	}
}

func TestChatSearchJumpsBetweenDeepCodeMatches(t *testing.T) {
	code := "```python\n" + strings.Repeat("pass  # no match\n", 80) +
		"print(1 + 1)  # needle first\n" + strings.Repeat("pass  # no match\n", 80) +
		"print(2 + 2)  # needle second\n" + strings.Repeat("pass  # no match\n", 80) + "```\n"
	conv := &conversation{ID: "jump-many-code", Workspace: t.TempDir(), Messages: []map[string]any{
		searchMessage("assistant", code),
	}}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	st := conv.uiState()
	st.Search.Query = "needle"
	a.openChatSearch(conv)
	matches := a.chatSearchMatches(conv)
	if len(matches) != 2 {
		t.Fatalf("matches = %+v, want two code comments", matches)
	}
	var hit, viewport ui.Rect
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatColumn(c, 900)
		viewport = conv.Scroll.Bounds(c)
		if st.Search.blockHandle != nil {
			hit = st.Search.blockHandle.Bounds(c)
		}
	}, 900, 600)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[0] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("first code hit not revealed: match=%+v hit=%+v viewport=%+v", st.Search.blockMatch, hit, viewport)
	}
	a.chatSearchStep(conv, 1)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[1] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("second code hit not revealed: match=%+v hit=%+v viewport=%+v", st.Search.blockMatch, hit, viewport)
	}
}

func TestChatSearchJumpsBetweenProseAndCodeMatches(t *testing.T) {
	content := "1 + 1 = 2\n\n```python\n# 1 + 1 = 2\n```\n"
	conv := &conversation{ID: "jump-prose-code", Workspace: t.TempDir(), Messages: []map[string]any{
		searchMessage("assistant", content),
	}}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	st := conv.uiState()
	st.Search.Query = "1 + 1 = 2"
	a.openChatSearch(conv)
	matches := a.chatSearchMatches(conv)
	if len(matches) != 2 {
		t.Fatalf("matches = %+v, want one prose and one code hit", matches)
	}
	var hit, viewport ui.Rect
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatColumn(c, 900)
		viewport = conv.Scroll.Bounds(c)
		if st.Search.blockHandle != nil {
			hit = st.Search.blockHandle.Bounds(c)
		}
	}, 900, 600)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[0] {
		t.Fatalf("initial current = %+v, want prose hit %+v", st.Search.blockMatch, matches[0])
	}
	a.chatSearchStep(conv, 1)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[1] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("code hit not revealed: current=%+v hit=%+v viewport=%+v", st.Search.blockMatch, hit, viewport)
	}
	a.chatSearchStep(conv, 1)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[0] {
		t.Fatalf("wrapped current = %+v, want prose hit %+v", st.Search.blockMatch, matches[0])
	}
}

func TestChatSearchJumpsBetweenMessagesWithCodeAndText(t *testing.T) {
	messages := restoredHistory(80)
	messages[1] = searchMessage("assistant", "1 + 1 = 2")
	messages[len(messages)-1] = searchMessage("assistant", "```python\n# 1 + 1 = 2\n```\n")
	conv := &conversation{ID: "jump-multiple-messages", Workspace: t.TempDir(), Messages: messages}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	st := conv.uiState()
	st.Search.Query = "1 + 1 = 2"
	a.openChatSearch(conv)
	matches := a.chatSearchMatches(conv)
	if len(matches) != 2 || matches[0].Message != 1 || matches[1].Message != len(messages)-1 {
		t.Fatalf("matches = %+v, want prose and code in separate messages", matches)
	}
	var hit, viewport ui.Rect
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatColumn(c, 900)
		viewport = conv.Scroll.Bounds(c)
		if st.Search.blockHandle != nil {
			hit = st.Search.blockHandle.Bounds(c)
		}
	}, 900, 600)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[0] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("old prose hit not revealed: current=%+v hit=%+v viewport=%+v", st.Search.blockMatch, hit, viewport)
	}
	a.chatSearchStep(conv, 1)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[1] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("new code hit not revealed: current=%+v hit=%+v viewport=%+v", st.Search.blockMatch, hit, viewport)
	}
}

func TestChatSearchJumpsBetweenCodeBlocksInOneMessage(t *testing.T) {
	content := "```python\n# needle first\n```\n\nintervening text\n\n```\nneedle second\n```\n"
	conv := &conversation{ID: "jump-code-blocks", Workspace: t.TempDir(), Messages: []map[string]any{
		searchMessage("assistant", content),
	}}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	st := conv.uiState()
	st.Search.Query = "needle"
	a.openChatSearch(conv)
	matches := a.chatSearchMatches(conv)
	if len(matches) != 2 {
		t.Fatalf("matches = %+v, want both code blocks", matches)
	}
	var hit, viewport ui.Rect
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatColumn(c, 900)
		viewport = conv.Scroll.Bounds(c)
		if st.Search.blockHandle != nil {
			hit = st.Search.blockHandle.Bounds(c)
		}
	}, 900, 600)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[0] {
		t.Fatalf("initial current = %+v, want first code hit %+v", st.Search.blockMatch, matches[0])
	}
	a.chatSearchStep(conv, 1)
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if st.Search.blockMatch != matches[1] || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
		t.Fatalf("second code block hit not revealed: target=%+v matches=%+v current=%+v currentIndex=%d reveal=%v hit=%+v viewport=%+v codeCache=%+v", matches[1], matches, st.Search.blockMatch, st.Search.Current, st.Search.reveal, hit, viewport, st.Search.codeCache)
	}
}

func TestChatSearchJumpShowsOldMessageAndDeepCodeLine(t *testing.T) {
	for _, scenario := range []string{"old-message", "deep-code"} {
		t.Run(scenario, func(t *testing.T) {
			conv := &conversation{ID: "jump", Workspace: t.TempDir()}
			if scenario == "old-message" {
				conv.Messages = restoredHistory(150)
				conv.Messages[1]["content"] = "needle"
			} else {
				code := "```go\n" + strings.Repeat("no match\n", 150) + "needle\n" + strings.Repeat("no match\n", 150) + "```\n"
				conv.Messages = []map[string]any{searchMessage("user", "code please"), searchMessage("assistant", code)}
			}
			a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
			st := conv.uiState()
			st.Search.Query = "needle"
			a.openChatSearch(conv)
			var hit, viewport ui.Rect
			tester := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(a.theme())
				c.DisableAnimations()
				a.chatColumn(c, 900)
				viewport = conv.Scroll.Bounds(c)
				if st.Search.blockHandle != nil {
					hit = st.Search.blockHandle.Bounds(c)
				}
			}, 900, 600)
			tester.Advance(100 * time.Millisecond)
			tester.Frame()
			if st.Search.reveal || st.Follow || hit.H <= 0 || hit.Y < viewport.Y || hit.Y+hit.H > viewport.Y+viewport.H {
				t.Fatalf("jump did not show its hit: hit=%+v viewport=%+v reveal=%v follow=%v", hit, viewport, st.Search.reveal, st.Follow)
			}
		})
	}
}
