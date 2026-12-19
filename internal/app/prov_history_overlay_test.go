// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestProtectedModelOverlayStoresOnlyReplayDeltas(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	protector := oauthTestProtector{gcm}
	a.modelHistoryCodec = &modelHistoryCodec{protector: protector}
	const sid = "protected-overlay"
	cfg := protocolConfig("https://provider.invalid", apiFormatOpenAIResponses)
	cfg.responsesPromptCacheKey = openAIResponsesPromptCacheKey(sid)

	answerA, answerB := strings.Repeat("ordinary assistant prose A ", 1000), strings.Repeat("ordinary assistant prose B ", 1000)
	call := openai.ToolCall{ID: "call_overlay", Type: "function", Function: openai.FunctionCall{Name: "edit", Arguments: `{"path":"new.txt","replacement":"ordinary call data"}`}}
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: strings.Repeat("ordinary user prose ", 1000)},
		{Role: "assistant", Content: answerA + answerB, ReasoningContent: "reasoning only", ToolCalls: []openai.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "raw stale mutation output which must not survive"},
	}
	native := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_safe","encrypted_content":"opaque-keychain-only","summary":[]}`),
		marshalNativeTestItem(t, map[string]any{
			"type": "message", "id": "msg_safe", "role": "assistant", "phase": "commentary",
			"content": []any{
				map[string]any{"type": "output_text", "text": answerA, "annotations": []any{map[string]string{"type": "anchor", "ref": "native-only"}}},
				map[string]any{"type": "output_text", "text": answerB, "annotations": []any{}},
			},
		}),
		marshalNativeTestItem(t, map[string]any{
			"type": "function_call", "id": "fc_safe", "call_id": call.ID, "name": call.Function.Name,
			"arguments": call.Function.Arguments, "namespace": "keep-native-namespace",
		}),
	}
	scope := reasoningReplayKey(cfg, cfg.Model)
	a.reasoningStash.appendResponses(scope, responsesMessageKey(0, history[1]), native)
	disk := sanitizeHistoryMessagesForDisk(history)
	raw, err := json.Marshal(a.modelHistoryForStorage(sid, disk, history))
	if err != nil {
		t.Fatal(err)
	}
	// Reparse actual disk rows: the protected payload is bound to their
	// text-only profile, not the richer in-memory snapshot.
	// The storage row has a custom marshaler; read its metadata independently
	// of the SDK's custom message decoder.
	var metadata []modelHistoryMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil || len(metadata) == 0 || len(metadata[0].ProtectedState) == 0 {
		t.Fatalf("missing encrypted overlay: %v", err)
	}
	plain, err := protector.Open(metadata[0].ProtectedState)
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{`"history"`, "ordinary user prose", "ordinary assistant prose", "ordinary call data", "raw stale mutation output", "call_overlay", `"role":"assistant"`} {
		if strings.Contains(string(plain), unwanted) {
			t.Fatalf("encrypted overlay duplicated disk content or retained stale tool output: %q", unwanted)
		}
	}
	if len(plain) > 4096 || !strings.Contains(string(plain), "opaque-keychain-only") || !strings.Contains(string(plain), "native-only") {
		t.Fatalf("unexpected encrypted overlay size or missing native fields: %d bytes", len(plain))
	}
	var overlay protectedModelOverlay
	if err := json.Unmarshal(plain, &overlay); err != nil || overlay.Version != 2 || overlay.Reasoning[1] != "reasoning only" {
		t.Fatalf("wrong overlay format: %+v (%v)", overlay, err)
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	a.reasoningStash.clearSession(sid)
	restored, publish := a.modelHistoryFromStorage(sid, raw, disk)
	if publish == nil || len(restored) != 3 || restored[1].ReasoningContent != "reasoning only" || restored[2].Content != toolResultPlaceholder {
		t.Fatalf("overlay restored wrong replay state: %d rows", len(restored))
	}
	publish()
	replayed := a.reasoningStash.get(scope).nativeResponses(0, restored[1])
	if len(replayed) != len(native) {
		t.Fatalf("native items lost: %d", len(replayed))
	}
	for i := range native {
		var got, want any
		_ = json.Unmarshal(replayed[i], &got)
		_ = json.Unmarshal(native[i], &want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("native item %d changed during replay reconstruction", i)
		}
	}

	tampered := append([]openai.ChatCompletionMessage(nil), disk...)
	tampered[1].Content = "different turn"
	unbound, publish := a.modelHistoryPayloadFromStorage(sid, raw, tampered)
	if publish != nil || unbound[1].ReasoningContent != "" {
		t.Fatal("encrypted delta was applied to a different disk history")
	}
}

func marshalNativeTestItem(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
