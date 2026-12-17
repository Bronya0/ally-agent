// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"io"
	"net/http"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func consumeChatStreamCompatFixture(t *testing.T, frames, tag string) (*modelStreamResult, bool, error, []modelStreamEvent) {
	t.Helper()
	watcher := &sseDoneWatcher{}
	sdk := openai.DefaultConfig("mock-key")
	sdk.BaseURL = "https://chat-compat.invalid/v1"
	sdk.HTTPClient = &http.Client{Transport: chatSSEFramingTransport{base: &chatRequestRewriteTransport{
		base:        protocolTailTransport{body: frames, tail: io.EOF},
		streamDone:  watcher,
		skipRewrite: true,
	}}}
	cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: sdk.BaseURL, Model: "gpt-4o", ReasoningTag: tag}
	a := &App{reasoningStash: newReasoningStash()}
	var events []modelStreamEvent
	result, emitted, err := a.openAIChatStreamAttempt(t.Context(), cfg, openai.NewClientWithConfig(sdk),
		openai.ChatCompletionRequest{Model: cfg.Model}, watcher, func(event modelStreamEvent) { events = append(events, event) })
	return result, emitted, err, events
}

func TestChatStreamCompatRejectsExplicitProviderErrors(t *testing.T) {
	const charge = `{"code":429,"message":"gateway busy"}`
	for _, tc := range []struct {
		name, frames, wantError string
		wantStatus              int
	}{
		{"provider error after id", `data: {"id":"test","error":` + charge + `,"choices":[{"finish_reason":"error","delta":{}}]}` + "\n\n", "gateway busy", 429},
		{"error first", `data: {"error":` + charge + `}` + "\n\n", "gateway busy", 429},
		{"multiline provider error", "data: {\ndata: \"error\":" + charge + "\ndata: }\n\n", "gateway busy", 429},
		{"error code without message", `data: {"error":{"code":"429"}}` + "\n\n", "429", 429},
		{"error type without message", `data: {"error":{"type":"overloaded_error"}}` + "\n\n", "overloaded_error", 0},
		{"error string", `data: {"error":"provider disconnected"}` + "\n\n", "provider disconnected", 0},
		{"bare failed choice", sseChatFinishChunk("error"), "finish_reason=error", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, emitted, err, events := consumeChatStreamCompatFixture(t, sseChatChunk("partial")+tc.frames+sseDone, "")
			if result != nil || !emitted || err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("result=%+v emitted=%t err=%v; want streamed partial output followed by error %q", result, emitted, err, tc.wantError)
			}
			if got := retryHTTPStatus(err); got != tc.wantStatus {
				t.Fatalf("upstream status = %d, want %d", got, tc.wantStatus)
			}
			if len(events) != 1 || events[0].ContentDelta != "partial" {
				t.Fatalf("partial output was not preserved: %+v", events)
			}
		})
	}
}

func TestChatStreamCompatKeepsRefusalAndReasoning(t *testing.T) {
	const refused = `data: {"choices":[{"delta":{"refusal":"I can't help with that."}}]}`
	for _, tc := range []struct {
		name, tag, frames, content, reasoning string
	}{
		{"refusal only", "reasoning", refused + "\n\n", "I can't help with that.", ""},
		{"structured reasoning with named tag", "reasoning",
			`data: {"choices":[{"delta":{"reasoning":"thinking","content":"answer"}}]}` + "\n\n", "answer", "thinking"},
		{"legacy split inline tag still works", "reasoning",
			sseChatChunk("<reason") + sseChatChunk("ing>thinking</reas") + sseChatChunk("oning>answer"), "answer", "thinking"},
		{"structured wins over inline copy", "reasoning",
			`data: {"choices":[{"delta":{"reasoning_content":"thinking","reasoning":"alias","content":"<reasoning>thinking</reasoning>answer"}}]}` + "\n\n", "answer", "thinking"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, emitted, err, events := consumeChatStreamCompatFixture(t, tc.frames+sseChatFinishChunk("stop")+sseDone, tc.tag)
			if err != nil || !emitted || result == nil || result.Content != tc.content || result.Reasoning != tc.reasoning {
				t.Fatalf("result=%+v emitted=%t err=%v; want %q / %q", result, emitted, err, tc.content, tc.reasoning)
			}
			var visible, thinking strings.Builder
			for _, event := range events {
				visible.WriteString(event.ContentDelta)
				thinking.WriteString(event.ReasoningDelta)
			}
			if visible.String() != tc.content || thinking.String() != tc.reasoning {
				t.Fatalf("events transferred %q / %q, want %q / %q", visible.String(), thinking.String(), tc.content, tc.reasoning)
			}
		})
	}
}

func TestChatStreamCompatMultilineAndLegacyFraming(t *testing.T) {
	large := strings.Repeat("z", 5000)
	multi := "event: message\r\ndata: {\"choices\":[{\"delta\":\r\n" +
		": a heartbeat between data lines\r\ndata: {\"content\":\"multiline\"}}]}\r\n\r\n"
	noBlank := `data: {"choices":[{"delta":{"content":" and "}}]}` + "\n" +
		`data: {"choices":[{"delta":{"content":"` + large + `"}}]}` + "\n"
	t.Run("short and long lines with no blank separators; DONE without newline", func(t *testing.T) {
		result, _, err, _ := consumeChatStreamCompatFixture(t, multi+noBlank+"data:[DONE]", "")
		if err != nil || result == nil || result.Content != "multiline and "+large {
			t.Fatalf("mixed single/multiline framing failed: result is nil=%t err=%v", result == nil, err)
		}
	})
	t.Run("final usage after finish", func(t *testing.T) {
		usageFrame := "data: {\"choices\":[],\ndata: \"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"total_tokens\":10}}\n\n"
		result, _, err, _ := consumeChatStreamCompatFixture(t, multi+sseChatFinishChunk("stop")+usageFrame+sseDone, "")
		if err != nil || result == nil || result.Content != "multiline" || result.Usage == nil || result.Usage.TotalTokens != 10 {
			t.Fatalf("trailing usage lost: result=%+v err=%v", result, err)
		}
	})
	t.Run("bad multiline does not turn into a completed turn", func(t *testing.T) {
		result, _, err, _ := consumeChatStreamCompatFixture(t, sseChatChunk("partial")+"data: {\"choices\":[\n\n"+sseDone, "")
		if err == nil || result != nil {
			t.Fatalf("broken multiline accepted: result=%+v err=%v", result, err)
		}
	})
}

func TestChatStreamCompatIgnoresEmptyErrorPlaceholders(t *testing.T) {
	for _, placeholder := range []string{"null", `""`, "{}"} {
		t.Run(placeholder, func(t *testing.T) {
			frames := `data: {"error":` + placeholder + `,"choices":[{"delta":{"content":"ok"}}]}` + "\n\n"
			result, _, err, _ := consumeChatStreamCompatFixture(t, frames+sseChatFinishChunk("custom_done")+sseDone, "")
			if err != nil || result == nil || result.Content != "ok" || modelResponseStopError(ConfigState{APIFormat: apiFormatOpenAIChat}, result) != nil {
				t.Fatalf("healthy chunk with empty error field was rejected: result=%+v err=%v", result, err)
			}
		})
	}
}

func TestChatStreamCompatFinalObjectWithoutNewline(t *testing.T) {
	done := `data: {"choices":[{"delta":{"content":"!"},"finish_reason":"stop"}]}`
	result, _, err, _ := consumeChatStreamCompatFixture(t, sseChatChunk("hello")+done, "")
	if err != nil || result == nil || result.Content != "hello!" || result.StopReason != "stop" {
		t.Fatalf("final answer or finish reason lost: %+v, %v", result, err)
	}
	usage := `data: {"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`
	result, _, err, _ = consumeChatStreamCompatFixture(t, done+"\n\n"+usage, "")
	if err != nil || result == nil || result.Usage == nil || result.Usage.TotalTokens != 10 {
		t.Fatalf("final usage lost: %+v, %v", result, err)
	}
	failure := `data: {"error":{"code":429,"message":"busy"}}`
	if _, _, err, _ := consumeChatStreamCompatFixture(t, done+"\n\n"+failure, ""); retryHTTPStatus(err) != 429 {
		t.Fatalf("explicit final error ignored: %v", err)
	}
	if _, _, err, _ := consumeChatStreamCompatFixture(t, strings.TrimSpace(sseChatChunk("unfinished")), ""); err == nil {
		t.Fatal("a final line is not itself a completion signal")
	}
}
