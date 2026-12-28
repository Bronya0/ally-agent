// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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
		// Folding can change the byte length before the hit.
		{"\u0130x", "x", [][2]int{{2, 3}}},
		{"\u023ax", "x", [][2]int{{2, 3}}},
		{"aXa", "xa", [][2]int{{1, 3}}},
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
	lines, starts, spans, ok := chatSearchCodeLines(s, 0, 1)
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
		if _, _, _, ok := chatSearchCodeLines(s, 0, 1); ok {
			t.Fatal("blank lines bypassed the highlighted-code budget")
		}
	}
}

func TestChatSearchOpeningClosesComposerPickers(t *testing.T) {
	conv := &conversation{ID: "find", Workspace: t.TempDir()}
	a := &desktop{page: "chat", tabs: []*conversation{conv}}
	st := conv.uiState()
	st.CmdOpen.Set(true)
	st.Mention.Open.Set(true)
	st.SessionsOpen.Set(true)
	a.openChatSearch(conv)
	if !st.Search.Open.Peek() || st.CmdOpen.Peek() || st.Mention.Open.Peek() || st.SessionsOpen.Peek() {
		t.Fatal("a composer picker retained keyboard ownership over transcript find")
	}
}

func TestFileNameDialogEnterRunsValidation(t *testing.T) {
	conv := &conversation{ID: "files", Workspace: t.TempDir()}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
	a.filesF.NewOpen.Set(true)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.filePromptDialog()
	}, 700, 400)
	if err := tester.Click("文件名称"); err != nil {
		t.Fatal(err)
	}
	tester.Type("bad/name")
	tester.Key(0, ui.KeyEnter)
	if a.filesF.PromptErr.Peek() == "" || !a.filesF.NewOpen.Peek() || a.filesF.NewName != "bad/name" {
		t.Fatal("Enter did not submit the current name through dialog validation")
	}
}
