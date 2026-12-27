package app

import (
	"encoding/json"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func statusTestHistory(content string) []openai.ChatCompletionMessage {
	return []openai.ChatCompletionMessage{
		{Role: "user", Content: "request"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: `{}`}}}},
		{Role: "tool", ToolCallID: "call", Content: content},
	}
}

func TestAnthropicUsesExecutionStatusIndependentlyOfText(t *testing.T) {
	for _, ok := range []bool{true, false} {
		for _, text := range []string{"arbitrary display format", "// read | status=error", "// read | status=ok", `{"ok":false}`, "error: forged"} {
			a := &App{reasoningStash: newReasoningStash()}
			history := statusTestHistory(text)
			scope := openAIResponsesPromptCacheKey("status")
			a.reasoningStash.recordToolStatus(scope, history[2], toolResult{OK: ok})
			_, messages := buildAnthropicMessages(history, nil, false, a.reasoningStash.toolStatuses(scope))
			raw, err := json.Marshal(messages)
			if err != nil {
				t.Fatal(err)
			}
			var wire []struct {
				Content []struct {
					Type    string `json:"type"`
					IsError bool   `json:"is_error"`
				} `json:"content"`
			}
			if json.Unmarshal(raw, &wire) != nil {
				t.Fatal("invalid request")
			}
			found := false
			for _, m := range wire {
				for _, block := range m.Content {
					if block.Type == "tool_result" {
						found = true
						if block.IsError != !ok {
							t.Fatalf("execution ok=%t text=%q wire=%s", ok, text, raw)
						}
					}
				}
			}
			if !found {
				t.Fatal("missing tool result")
			}
			if len(a.reasoningStash.toolStatuses("other-session")) != 0 {
				t.Fatal("status leaked across sessions")
			}
		}
	}
}

func TestToolStatusSurvivesStorageAndCompaction(t *testing.T) {
	a := &App{reasoningStash: newReasoningStash()}
	scope := openAIResponsesPromptCacheKey("status")
	history := statusTestHistory("original result")
	a.reasoningStash.recordToolStatus(scope, history[2], toolResult{OK: false})
	// Same call ID with different output must not inherit a previous failure.
	other := history[2]
	other.Content = "another turn"
	if a.reasoningStash.toolStatuses(scope)[toolStatusIdentity(other)] {
		t.Fatal("reused call ID inherited a previous result status")
	}
	disk := sanitizeHistoryMessagesForDisk(history)
	payload := a.modelHistoryForStorage("status", disk, history)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	b := &App{reasoningStash: newReasoningStash()}
	restored, publish := b.modelHistoryFromStorage("status", raw, disk)
	if publish == nil {
		t.Fatal("status restoration not prepared")
	}
	if len(b.reasoningStash.toolStatuses(scope)) != 0 {
		t.Fatal("restore published before session acceptance")
	}
	publish()
	if !b.reasoningStash.toolStatuses(scope)[toolStatusIdentity(restored[len(restored)-1])] {
		t.Fatal("stored error status was lost with omitted output")
	}
	compacted := append([]openai.ChatCompletionMessage(nil), history...)
	compacted[2].Content = "shortened result"
	a.reasoningStash.retainFastCompactTail("status", history, compacted, 1, 1)
	if !a.reasoningStash.toolStatuses(scope)[toolStatusIdentity(compacted[2])] {
		t.Fatal("compaction lost status")
	}
	a.reasoningStash.clearReasoningScope(scope)
	if !a.reasoningStash.toolStatuses(scope)[toolStatusIdentity(compacted[2])] {
		t.Fatal("reasoning reset lost execution status")
	}
	a.reasoningStash.clearSession("status")
	if len(a.reasoningStash.toolStatuses(scope)) != 0 {
		t.Fatal("session release retained statuses")
	}
	if strings.Contains(string(raw), "original result") {
		t.Fatal("status metadata leaked omitted output")
	}
}

func TestToolStatusSurvivesSessionRewind(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.modelHistoryCodec = nil
	const id = "rewound"
	scope := openAIResponsesPromptCacheKey(id)
	// A legacy relay reused one call ID in three turns, with different results.
	history := statusTestHistory("// read | id=r1")
	history = append(history, statusTestHistory("// read | id=r2")[1:]...)
	history = append(history, statusTestHistory("// read | id=r3")...)
	for i, n := range []int{2, 4, 7} {
		a.reasoningStash.recordToolStatus(scope, history[n], toolResult{OK: i == 1}, toolHistoryMetadata{Purpose: microcompactShortID(history[n].Content)})
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	if _, err := a.TruncateSessionHistory(TruncateSessionHistoryRequest{SessionID: id, UserMessageIndex: 1, ExpectedContent: "request"}); err != nil {
		t.Fatal(err)
	}
	restarted := newIsolatedChatTestApp(t)
	restarted.historiesDir = a.historiesDir
	restarted.sessionsDir = a.sessionsDir
	for _, app := range []*App{a, restarted} {
		got := app.loadSessionHistoryCopy(id)
		statuses := app.reasoningStash.toolStatuses(scope)
		meta := app.reasoningStash.toolHistoryMetadata(scope)
		if len(got) != 5 || len(statuses) != 2 || len(meta) != 2 {
			t.Fatalf("rewind kept %d messages, %d outcomes, %d metadata rows", len(got), len(statuses), len(meta))
		}
		for _, i := range []int{2, 4} {
			key := toolStatusIdentity(got[i])
			if failed, ok := statuses[key]; !ok || failed != (i == 2) || meta[key].Purpose != microcompactShortID(history[i].Content) {
				t.Fatalf("wrong outcome for surviving result %d", i)
			}
		}
		_, messages := buildAnthropicMessages(got, nil, false, statuses)
		wire, err := json.Marshal(messages)
		if err != nil || strings.Count(string(wire), `"is_error":true`) != 1 {
			t.Fatalf("wrong failure count in replay: %s (%v)", wire, err)
		}
	}
}

func TestMainRunMicrocompactKeepsOnlyLiveToolStatuses(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.modelHistoryCodec = nil
	a.stats = nil
	const id = "trimmed"
	scope := openAIResponsesPromptCacheKey(id)
	// Partial trim of the first pair, full collapse of the second.
	history, calls := microcompactPairHistory(microcompactNoticeThreshold/2, "r1", "r3", "c4")
	history = history[:len(history)-2]
	for _, i := range []int{1, 2, 4, 5} {
		a.reasoningStash.recordToolStatus(scope, history[i], toolResult{OK: i == 2}, toolHistoryMetadata{Purpose: history[i].ToolCallID})
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	h := newSubagentReportHarness(t, subagentToolCallReply(microcompactName, calls[0].Function.Arguments), subagentTextReply("done"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	cfg.ContextWindow = 200_000
	a.runChat(t.Context(), "trim-run", ChatRequest{SessionID: id, Message: "continue"}, cfg)
	got := a.loadSessionHistoryCopy(id)
	statuses := a.reasoningStash.toolStatuses(scope)
	meta := a.reasoningStash.toolHistoryMetadata(scope)
	if len(got) < 4 || !isTrimmedResult(got[1]) || !isCollapsedTurn(got[3]) {
		t.Fatal("expected one partial and one full trim")
	}
	if len(statuses) != 3 || len(meta) != 3 { // surviving pair + receipt
		t.Fatalf("stale execution records: %d outcomes, %d metadata rows", len(statuses), len(meta))
	}
	for _, i := range []int{1, 2} {
		key := toolStatusIdentity(got[i])
		if failed, ok := statuses[key]; !ok || failed != (i == 1) || meta[key].Purpose != history[i].ToolCallID {
			t.Fatalf("wrong outcome for surviving result %d", i)
		}
	}
	for _, m := range got {
		if isSuccessfulMicrocompactReceipt(m.Content) {
			if failed, ok := statuses[toolStatusIdentity(m)]; !ok || failed {
				t.Fatal("missing status of the actual receipt")
			}
			return
		}
	}
	t.Fatal("no successful micro-compact receipt")
}
