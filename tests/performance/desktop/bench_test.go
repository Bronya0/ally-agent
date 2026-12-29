//go:build ally_performance

// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

var performanceSnapshotSink backend.SessionSnapshot
var performanceIntSink int
var performanceStringSink string

func BenchmarkPerformancePrepareAttachmentImage(b *testing.B) {
	data := performanceAttachmentPNG(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prepared := prepareImageData(preparedAttachment{}, data)
		if prepared.input.Error != "" || prepared.preview == nil {
			b.Fatalf("prepare attachment: %s", prepared.input.Error)
		}
		if got := prepared.preview.Bounds().Size(); got.X != attachmentChipEdge || got.Y != attachmentChipEdge/2 {
			b.Fatalf("unexpected thumbnail size: %v", got)
		}
		performanceStringSink = prepared.input.DataURL
	}
}

// Refresh a real mounted tool fragment, rather than only timing argument
// parsing. A long collapsed group must not compose all its hidden previews.
func BenchmarkPerformanceToolGroupRefresh(b *testing.B) {
	for _, n := range performanceOptions(b).ToolGroupSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := &desktop{}
			conv := &conversation{ID: "tool-group-refresh"}
			for i := 0; i < n; i++ {
				conv.Messages = append(conv.Messages, map[string]any{
					"role": "tool_call", "name": "read", "toolCallId": fmt.Sprint(i),
					"status": "success", "purpose": fmt.Sprintf("Inspect configuration entry %d", i),
				})
			}
			conv.Messages[n-1]["status"] = "running"
			delete(conv.Messages[n-1], "purpose")
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Current().DisableAnimations()
				a.chatMessages(conv, 800)
			}, 800, 400)
			defer tt.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				purpose := fmt.Sprintf("Latest configuration revision %d", i)
				a.applyToolEvent(conv, "tool:update", map[string]any{
					"toolCallId": fmt.Sprint(n - 1), "name": "read", "args": fmt.Sprintf(`{"purpose":%q}`, purpose),
				})
				tt.Frame()
			}
			b.StopTimer()
			if !tt.HasText(fmt.Sprintf("Latest configuration revision %d", b.N-1)) {
				b.Fatal("tool event did not reach the mounted preview")
			}
		})
	}
}

func BenchmarkPerformanceHistoryCached(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 96)
			_ = conv.blockStarts()
			b.ReportAllocs()
			b.ResetTimer()
			// Batch tiny lookups for useful timer precision. ns/op refers to the
			// batch; ns/lookup is the single-call metric used by the report.
			const lookups = 10000
			for i := 0; i < b.N; i++ {
				for j := 0; j < lookups; j++ {
					performanceIntSink = len(conv.blockStarts())
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*lookups), "ns/lookup")
		})
	}
}

func BenchmarkPerformanceHistoryRebuild(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 96)
			_ = conv.blockStarts()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				conv.markHistory()
				performanceIntSink = len(conv.blockStarts())
			}
		})
	}
}

func BenchmarkPerformanceHistoryParentAppend(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 96)
			_ = conv.blockStarts()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				id := fmt.Sprintf("bench-parent-%d", i)
				conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "subagent", "toolCallId": id}, map[string]any{"role": "subagent", "parentToolCallId": id})
				performanceIntSink = len(conv.blockStarts())
			}
		})
	}
}

func BenchmarkPerformanceSearchToolAppend(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv, a := performanceTranscript(n, 96), &desktop{}
			s := &conv.uiState().Search
			s.Query = "needle_marker"
			_ = a.chatSearchMatches(conv)
			conv.indexTranscriptTail()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.applyToolEvent(conv, "tool:start", map[string]any{"name": "read", "toolCallId": fmt.Sprintf("bench-search-%d", i)})
				s.lastCompute, s.frameKey = time.Time{}, ""
				performanceIntSink = len(a.chatSearchMatches(conv))
			}
		})
	}
}

func BenchmarkPerformanceSearchCold(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 256)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				matches, _ := chatSearchComputeBounded(conv, &chatSearch{Query: "absent_needle_marker"})
				performanceIntSink = len(matches)
			}
		})
	}
}

func BenchmarkPerformanceSearchTruncatedAppend(b *testing.B) {
	n := performanceOptions(b).SearchRows
	// Ensure this fixture exceeds the search budget, not just the row count.
	textBytes := max(256, (2*chatSearchMaxBytes)/(n/5)+1)
	conv, a := performanceTranscript(n, textBytes), &desktop{}
	s := &conv.uiState().Search
	s.Query = "absent_needle_marker"
	_ = a.chatSearchMatches(conv)
	conv.indexTranscriptTail()
	if !s.scanTruncated {
		b.Fatal("fixture must exceed the search byte budget")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.applyToolEvent(conv, "tool:start", map[string]any{"name": "read", "toolCallId": fmt.Sprintf("truncated-append-%d", i)})
		s.lastCompute, s.frameKey = time.Time{}, ""
		performanceIntSink = len(a.chatSearchMatches(conv))
	}
}

func BenchmarkPerformanceSnapshotBuild(b *testing.B) {
	defer func() { performanceSnapshotSink = backend.SessionSnapshot{} }()
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 256)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				performanceSnapshotSink = snapshot(conv)
			}
		})
	}
}

// An idle retained tick is not the cost of a painted desktop frame. Active
// chat and code updates below are measured separately.
func BenchmarkPerformanceIdleChatTick(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 96)
			tt := performanceChatTester(performanceChatHost(conv), conv)
			defer tt.Close()
			tt.Frame()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tt.Frame()
			}
		})
	}
}

func BenchmarkPerformanceRenderChatTextDelta(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv := performanceTranscript(n, 96)
			a := performanceChatHost(conv)
			conv.Busy = true
			event := map[string]any{"sessionId": conv.ID, "content": "delta"}
			a.applyEvent("run:delta", event)
			tt := performanceChatTester(a, conv)
			defer tt.Close()
			tt.Frame()
			last := len(conv.Messages) - 1
			viewport, options := conv.mountedChatList(), conv.MD[last]
			if viewport == nil || options == nil || !tt.HasText("delta") {
				b.Fatal("streaming row not mounted")
			}
			event["content"] = " delta"
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.applyEvent("run:delta", event)
				tt.Frame()
			}
			b.StopTimer()
			if conv.mountedChatList() != viewport || conv.MD[last] != options || !tt.HasText("delta"+strings.Repeat(" delta", b.N)) {
				b.Fatal("delta did not reach the retained Markdown view")
			}
		})
	}
}

func BenchmarkPerformanceRenderOpenCodeStream(b *testing.B) {
	for _, size := range performanceOptions(b).CodeSizes {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			var stream strings.Builder
			stream.Grow(size + 32*1024)
			stream.WriteString("```go\n" + strings.Repeat("var value = 123 // synthetic code\n", size/34))
			source := ui.NewSignal(stream.String())
			a := &desktop{prefs: defaultPrefs()}
			options := a.readingMarkdownOptions()
			a.configureReadingMarkdown(options)
			options.Reveal = &transcriptStreamReveal
			// Follow the code block's source to reject a benchmark that only
			// adds bytes to a builder without updating the retained view.
			rendered := 0
			options.CodeBlock = func(block *markdown.CodeBlockView) {
				ui.Watch(func() int { return len(block.Code()) }, func(n, _ int) { rendered = n })
				markdown.DefaultCodeBlock(block)
			}
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetTheme(a.theme())
				c.DisableAnimations()
				ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					markdown.Stream(source, false, options).Style(style.Width(style.Fill))
				})
			}, 1000, 700)
			defer tt.Close()
			tt.Frame()
			before := rendered
			if before == 0 {
				b.Fatal("code block was not mounted")
			}
			const delta = "// appended\n"
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				stream.WriteString(delta)
				source.Set(stream.String())
				tt.Frame()
			}
			b.StopTimer()
			if rendered != before+b.N*len(delta) {
				b.Fatalf("code view received %d of %d appended bytes", rendered-before, b.N*len(delta))
			}
		})
	}
}

func BenchmarkPerformanceToolsMCPEvent(b *testing.B) {
	for _, size := range []int{64 << 10, performanceOptions(b).PayloadBytes} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			body := strings.Repeat("x", size)
			payload := map[string]any{"name": "mcp__synthetic__query", "toolCallId": "mcp-event", "result": map[string]any{"ok": true, "data": map[string]any{"content": body, "elapsedMs": 10}}}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				wire, err := json.Marshal(toolEventForDisplay("tool:result", payload))
				if err != nil {
					b.Fatal(err)
				}
				performanceIntSink = len(wire)
			}
		})
	}
}

func BenchmarkPerformanceToolsCreatePreview(b *testing.B) {
	for _, size := range []int{64 << 10, performanceOptions(b).PayloadBytes} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			body := strings.Repeat("中", size/3)
			args, _ := json.Marshal(map[string]any{"path": "synthetic.txt", "content": body})
			encoded := string(args)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m := map[string]any{"name": "create", "status": "success", "args": encoded}
				retainCreateDisplayPreview(m)
				performanceStringSink = str(m, "args")
			}
		})
	}
}

func BenchmarkPerformanceLifecycleCycle(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				performanceLifecycleCycle(n)
			}
		})
	}
}

func BenchmarkPerformanceToolsProgressEvent(b *testing.B) {
	for _, n := range performanceSizes(b) {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			conv, a := performanceTranscript(n, 96), &desktop{}
			a.applyToolEvent(conv, "tool:start", map[string]any{"name": "read", "toolCallId": "progress"})
			conv.indexTranscriptTail()
			payload := map[string]any{"name": "read", "toolCallId": "progress", "args": `{"path":"synthetic.go"}`}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.applyToolEvent(conv, "tool:update", payload)
			}
		})
	}
}

// BenchmarkPerformanceSearchLongMarkdown measures a warm-cache query edited on
// a long assistant reply, with frequent hits intermixed among paragraphs.
func BenchmarkPerformanceSearchLongMarkdown(b *testing.B) {
	var content strings.Builder
	for i := range performanceOptions(b).Sizes[1] {
		if i%25 == 0 {
			content.WriteString("A **needle** within the paragraph.\n\n")
		} else {
			content.WriteString("An ordinary paragraph with a little **formatting**.\n\n")
		}
	}
	conv := searchTranscript(searchMessage("assistant", content.String()))
	s := &chatSearch{Query: "needle", MatchCase: true}
	first := chatSearchCompute(conv, s)
	if len(first) != 400 {
		b.Fatalf("matches=%d", len(first))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if got := chatSearchCompute(conv, s); len(got) != len(first) {
			b.Fatal(len(got))
		}
	}
}

// BenchmarkPerformanceSearchLongMarkdownHighlight measures the per-block projection
// lookups used by the Markdown renderer when the message has active hits.
func BenchmarkPerformanceSearchLongMarkdownHighlight(b *testing.B) {
	content := strings.Repeat("A **needle** within the paragraph.\n\nAn ordinary paragraph with a little **formatting**.\n\n", performanceOptions(b).Sizes[1]/4)
	conv := searchTranscript(searchMessage("assistant", content))
	s := &chatSearch{Query: "needle", MatchCase: true}
	s.cache = chatSearchCompute(conv, s)
	doc := parser.Parse(content)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		marked := 0
		for i := 1; i < doc.Len(); i++ {
			if _, _, _, _, _, ok := chatSearchBlockProjection(doc, i, 0, s); ok {
				marked++
			}
		}
		if marked != len(s.cache) {
			b.Fatalf("marked=%d hits=%d", marked, len(s.cache))
		}
	}
}
