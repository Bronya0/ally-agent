// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

type auditTailErrorReader struct{}

func (auditTailErrorReader) Read([]byte) (int, error) { return 0, errors.New("unexpected EOF") }

func auditStream(s string, failAfterCompletion bool) *openAIResponsesSSEStream {
	var reader io.Reader = strings.NewReader(s)
	if failAfterCompletion {
		reader = io.MultiReader(reader, auditTailErrorReader{})
	}
	return &openAIResponsesSSEStream{decoder: newResponsesSSEDecoder(&http.Response{Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(reader)})}
}

// A valid terminal event is sufficient; connection-tail errors cannot discard
// already completed output or its usage.
func TestResponsesCompletedThenTransportFailure(t *testing.T) {
	s := auditStream("data: {\"type\":\"response.output_text.delta\",\"delta\":\"private-prompt-sentinel\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":100,\"input_tokens_details\":{\"cached_tokens\":80},\"output_tokens\":20,\"output_tokens_details\":{\"reasoning_tokens\":15},\"total_tokens\":120}}}\n\n", true)
	a := &App{reasoningStash: newReasoningStash()}
	result, emitted, err := a.consumeOpenAIResponsesStream(ConfigState{}, buildOpenAIResponsesRequest(ConfigState{}, "gpt-5", nil, nil, nil), s, nil)
	if err != nil || result == nil || !emitted || result.Usage == nil || result.Usage.CompletionTokens != 20 {
		t.Fatalf("completed response lost: result=%v emitted=%v err=%v", result, emitted, err)
	}
}

func TestResponsesPlainAnswerKeepsNativeReasoning(t *testing.T) {
	cfg := ConfigState{APIFormat: apiFormatOpenAIResponses, Model: "gpt-5", responsesPromptCacheKey: "mock-session"}
	a := &App{reasoningStash: newReasoningStash()}
	s := auditStream("data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"reasoning\",\"id\":\"rs_mock\",\"encrypted_content\":\"opaque\",\"summary\":[]}}\n\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"type\":\"message\",\"id\":\"msg_mock\",\"role\":\"assistant\",\"phase\":\"final_answer\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\",\"annotations\":[]}]}}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n", false)
	result, _, err := a.consumeOpenAIResponsesStream(cfg, buildOpenAIResponsesRequest(cfg, cfg.Model, nil, nil, nil), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.captureResponsesOutput(cfg, cfg.Model, nil, result)
	if !result.ReasoningPresent {
		t.Fatal("reasoning presence lost")
	}
	_, input := buildOpenAIResponsesInput([]openai.ChatCompletionMessage{{Role: "assistant", Content: result.Content}}, a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)))
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "phase") || !strings.Contains(string(raw), "encrypted_content") {
		t.Fatalf("native replay lost: %s", raw)
	}
}
