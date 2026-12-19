package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ally-dev/locales"
	"github.com/sashabaranov/go-openai"
)

func TestTruncateSessionHistoryBasic(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	sessionID := "trunc-basic"
	// three user turns with assistant replies
	initial := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "first question"},
		{Role: openai.ChatMessageRoleAssistant, Content: "first answer"},
		{Role: openai.ChatMessageRoleUser, Content: "second question"},
		{Role: openai.ChatMessageRoleAssistant, Content: "second answer"},
		{Role: openai.ChatMessageRoleUser, Content: "third question"},
		{Role: openai.ChatMessageRoleAssistant, Content: "third answer"},
	}
	app.saveHistory(sessionID, initial)

	// keep everything before the second user turn (index 1)
	kept, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{
		SessionID:        sessionID,
		UserMessageIndex: 1,
		ExpectedContent:  "second question",
	})
	if err != nil {
		t.Fatalf("TruncateSessionHistory: %v", err)
	}
	if kept != 2 {
		t.Fatalf("kept = %d, want 2", kept)
	}

	restored := app.loadSessionHistoryCopy(sessionID)
	if len(restored) != 2 {
		t.Fatalf("restored len = %d, want 2", len(restored))
	}
	if restored[0].Role != openai.ChatMessageRoleUser || !strings.Contains(restored[0].Content, "first question") {
		t.Fatalf("unexpected first message: %+v", restored[0])
	}
	if restored[1].Role != openai.ChatMessageRoleAssistant || !strings.Contains(restored[1].Content, "first answer") {
		t.Fatalf("unexpected second message: %+v", restored[1])
	}
}

func TestTruncateSessionHistoryContentMismatch(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	sessionID := "trunc-mismatch"
	app.saveHistory(sessionID, []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "alpha"},
		{Role: openai.ChatMessageRoleAssistant, Content: "beta"},
		{Role: openai.ChatMessageRoleUser, Content: "gamma"},
	})

	_, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{
		SessionID:        sessionID,
		UserMessageIndex: 1,
		ExpectedContent:  "does-not-exist",
	})
	if err == nil {
		t.Fatal("expected content mismatch error, got nil")
	}
}

func TestTruncateSessionHistorySelectsEarlierRepeatedQuestion(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	const id = "duplicate-question"
	archive := encodeFastCompactHistory([]fastCompactEntry{
		{Role: "user", Content: "keep"}, {Role: "assistant", Content: "answer"},
		{Role: "user", Content: "continue"}, {Role: "assistant", Content: "first"},
	})
	if err := app.saveHistory(id, []openai.ChatCompletionMessage{
		archive, {Role: "user", Content: "continue"}, {Role: "assistant", Content: "second"},
		{Role: "user", Content: "continue with the remaining tasks"},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{
		SessionID: id, UserMessageIndex: 1, ExpectedContent: "continue",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := legacySessionSnapshot(id, app.loadSessionHistoryCopy(id)).Messages
	if len(got) != 2 || got[0]["content"] != "keep" || got[1]["content"] != "answer" {
		t.Fatalf("the selected question survived in model history: %+v", got)
	}
}

func TestLocateHistoryUserSkipsHostInputsAndKeepsContentFallback(t *testing.T) {
	image := readImageInjectionMessage([]readImageCandidate{{Path: "a.png", DataURL: "data:image/png;base64,YQ=="}})
	messages := []openai.ChatCompletionMessage{
		{Role: "user", Content: "first"}, *image, turnNoticeMessage(extraRootsTurnNotice, ConfigState{}),
		{Role: "user", Content: "second"}, {Role: "user", Content: "second"},
	}
	for _, expected := range []string{"", "second"} {
		if i, _ := locateHistoryUser(messages, 1, expected); i != 3 {
			t.Fatalf("hidden host inputs shifted ordinal: %d", i)
		}
	}
	if i, _ := locateHistoryUser(messages, 8, "second"); i != 4 {
		t.Fatalf("legacy shifted ordinal must retain content fallback: %d", i)
	}
	if got := legacySessionSnapshot("visible", messages).Messages; len(got) != 3 {
		t.Fatalf("hidden host input exposed as a user row: %+v", got)
	}
}

func TestTruncateSessionHistorySkipsCancellationNotices(t *testing.T) {
	const id = "cancelled-repeat"
	const question = "<ally-cancelled>\nexample\n</ally-cancelled>"
	for _, fromEnd := range []int{0, 1} {
		a := newIsolatedChatTestApp(t)
		history := []openai.ChatCompletionMessage{
			{Role: "user", Content: question},
			{Role: "user", Content: "<ally-cancelled>\n上一条提问已被用户取消\n</ally-cancelled>"},
			{Role: "user", Content: "again"}, {Role: "assistant", Content: "kept"},
			{Role: "user", Content: "again"}, cancelledTurnMarker(),
		}
		if err := a.saveHistory(id, history); err != nil {
			t.Fatal(err)
		}
		if err := a.ReleaseSession(id); err != nil {
			t.Fatal(err)
		}
		// The older marker is now inside an archive, the trailing one is live.
		snapshot, err := a.LoadSession(id)
		if err != nil || len(snapshot.Messages) != 4 || snapshot.Messages[0]["content"] != question {
			t.Fatalf("incorrect recovered questions: %+v, %v", snapshot.Messages, err)
		}
		_, err = a.TruncateSessionHistory(TruncateSessionHistoryRequest{
			SessionID: id, UserMessageIndex: 2, UserTurnsFromEnd: fromEnd, ExpectedContent: "again",
		})
		got := legacySessionSnapshot(id, a.loadSessionHistoryCopy(id)).Messages
		if err != nil || len(got) != 3 || got[2]["content"] != "kept" {
			t.Fatalf("fromEnd=%d: selected the wrong repeat: %+v, %v", fromEnd, got, err)
		}
	}
}

func TestTruncateSessionHistoryAfterSummaryKeepsEarlierRepeatedPrompt(t *testing.T) {
	for _, mode := range []string{"manual", "auto"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			const id = "after-summary"
			history := []openai.ChatCompletionMessage{{Role: "user", Content: "summary"}}
			if mode == "auto" {
				history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "model-only input"})
			}
			history = append(history,
				openai.ChatCompletionMessage{Role: "user", Content: "continue"},
				openai.ChatCompletionMessage{Role: "assistant", Content: "earlier answer"},
				openai.ChatCompletionMessage{Role: "user", Content: buildAttachmentTextContext("continue", []AttachmentInput{{Name: "file.txt"}})},
			)
			if err := a.saveHistory(id, history); err != nil {
				t.Fatal(err)
			}
			req := TruncateSessionHistoryRequest{SessionID: id, UserMessageIndex: 1, UserTurnsFromEnd: 1, ExpectedContent: "cont"}
			if _, err := a.TruncateSessionHistory(req); err == nil || len(a.loadSessionHistoryCopy(id)) != len(history) {
				t.Fatal("a stale suffix anchor must not fall back to substring deletion")
			}
			req.ExpectedContent = "continue"
			if _, err := a.TruncateSessionHistory(req); err != nil {
				t.Fatal(err)
			}
			got := a.loadSessionHistoryCopy(id)
			if len(got) != len(history)-1 || got[len(got)-2].Content != "continue" || got[len(got)-1].Content != "earlier answer" {
				t.Fatalf("deleted the earlier turn instead of the attached repeat: %+v", got)
			}
		})
	}
}

func TestLocateHistoryUserDistinguishesAttachedTurns(t *testing.T) {
	files := []AttachmentInput{{Name: "notes (1).txt", Text: "some text", Size: 9}}
	attached := buildAttachmentTextContext("continue", files)
	onlyFiles := buildAttachmentTextContext("", files)
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "continue"},
		{Role: "user", Content: attached},
		{Role: "user", Content: onlyFiles},
	}
	if i, _ := locateHistoryUser(history, 1, "continue"); i != 1 {
		t.Fatalf("attachment metadata selected an earlier plain question: %d", i)
	}
	if i, _ := locateHistoryUser(history, 1, "some text"); i != -1 {
		t.Fatalf("matched file contents as the question: %d", i)
	}
	packed := encodeFastCompactHistory([]fastCompactEntry{
		{Role: "user", Content: "continue"}, {Role: "user", Content: attached},
	})
	if i, j := locateHistoryUser([]openai.ChatCompletionMessage{packed}, 1, "continue"); i != 0 || j != 1 {
		t.Fatalf("compacted attachment selected the wrong question: %d,%d", i, j)
	}
	if i, j := locateHistoryUser([]openai.ChatCompletionMessage{packed, history[2]}, -2, "continue"); i != 0 || j != 1 {
		t.Fatalf("suffix across compacted history selected the wrong question: %d,%d", i, j)
	}
	label := locales.Text("附件：")
	for _, tc := range []struct {
		ordinal int
		name    string
		want    int
	}{{2, files[0].Name, 2}, {1, files[0].Name, -1}, {2, "notes", -1}, {2, "other.txt", -1}} {
		if got, _ := locateHistoryUser(history, tc.ordinal, label+tc.name); got != tc.want {
			t.Errorf("attachment-only label %+v: got %d", tc, got)
		}
	}
}

func TestLocateHistoryUserShiftedOrdinalPrefersExactContent(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{Role: "user", Content: "continue"},
		{Role: "user", Content: "please continue after reset"},
		{Role: "user", Content: "continue after reset again"},
	}
	if i, _ := locateHistoryUser(messages, 1, "continue"); i != 0 {
		t.Fatalf("later substring displaced the original question: %d", i)
	}
	if i, _ := locateHistoryUser(messages, 8, "after reset"); i != 2 {
		t.Fatalf("missing exact match must preserve last substring fallback: %d", i)
	}
}

func TestTruncateSessionHistoryBacksUpToolTurn(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	sessionID := "trunc-tool"
	initial := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "run a tool"},
		{Role: openai.ChatMessageRoleAssistant, Content: "", ToolCalls: []openai.ToolCall{{ID: "call_1", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: `{"ok":true,"data":"..."}`},
		{Role: openai.ChatMessageRoleAssistant, Content: "here is the result"},
		{Role: openai.ChatMessageRoleUser, Content: "next question"},
	}
	app.saveHistory(sessionID, initial)

	// Delete the "next question" turn (index 1 among users). The preceding
	// tool/assistant turn belongs to the first user turn, so the whole thing
	// must remain: truncated history is the first user turn + its tool turn.
	kept, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{
		SessionID:        sessionID,
		UserMessageIndex: 1,
		ExpectedContent:  "next question",
	})
	if err != nil {
		t.Fatalf("TruncateSessionHistory: %v", err)
	}
	if kept != 4 {
		t.Fatalf("kept = %d, want 4 (user + tool round)", kept)
	}
	restored := app.loadSessionHistoryCopy(sessionID)
	if len(restored) != 4 {
		t.Fatalf("restored len = %d, want 4", len(restored))
	}
	if restored[len(restored)-1].Role != openai.ChatMessageRoleAssistant {
		t.Fatalf("last message should be the tool-round assistant, got %+v", restored[len(restored)-1])
	}
}

// TestTruncateSessionHistoryKeepsRoundBeforeAToolResult covers the shape where a
// user turn directly follows a tool result — a message queued while the run was
// working, or the first message after a run interrupted between a tool result and
// the next turn. The old rewind stepped back to the previous user turn, so
// deleting "second question" also dropped the first question's whole round, and
// emptied the history outright when that round was the first one.
func TestTruncateSessionHistoryKeepsRoundBeforeAToolResult(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	sessionID := "trunc-after-tool"
	initial := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "run a tool"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "call_1", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: `{"ok":true}`},
		{Role: openai.ChatMessageRoleUser, Content: "queued follow-up"},
		{Role: openai.ChatMessageRoleAssistant, Content: "follow-up answer"},
	}
	app.saveHistory(sessionID, initial)

	kept, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{
		SessionID:        sessionID,
		UserMessageIndex: 1,
		ExpectedContent:  "queued follow-up",
	})
	if err != nil {
		t.Fatalf("TruncateSessionHistory: %v", err)
	}
	if kept != 3 {
		t.Fatalf("kept = %d, want 3 (the first question plus its tool round)", kept)
	}
	restored := app.loadSessionHistoryCopy(sessionID)
	if len(restored) != 3 {
		t.Fatalf("restored len = %d, want 3: %#v", len(restored), restored)
	}
	if restored[0].Role != openai.ChatMessageRoleUser || !strings.Contains(restored[0].Content, "run a tool") {
		t.Fatalf("the kept round lost its question: %#v", restored[0])
	}
	if len(restored[1].ToolCalls) != 1 || restored[2].ToolCallID != "call_1" {
		t.Fatalf("the kept round lost its tool pairing: %#v", restored)
	}
}

func TestTruncateSessionHistoryWriteFailureKeepsHistory(t *testing.T) {
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const id = "trunc-failed-write"
	if err := app.saveHistory(id, []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "Keep this on error"},
	}); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(app.sessionsDir, "not-a-directory")
	if err := os.WriteFile(blocked, []byte("block writes"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.sessionsDir = blocked
	if _, err := app.TruncateSessionHistory(TruncateSessionHistoryRequest{SessionID: id, ExpectedContent: "Keep this on error"}); err == nil {
		t.Fatal("a failed rewrite was reported as a success")
	}
	got := app.loadSessionHistoryCopy(id)
	if len(got) != 1 || got[0].Content != "Keep this on error" {
		t.Fatalf("a failed rewrite removed the live history: %+v", got)
	}
}
