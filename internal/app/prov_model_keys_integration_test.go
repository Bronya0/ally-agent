// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

// sseChatChunk 构造一个 OpenAI 兼容的流式 chunk(data: {...}\n\n)。
func sseChatChunk(content string) string {
	return fmt.Sprintf(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}`+"\n\n", content)
}

const sseDone = "data: [DONE]\n\n"

// TestStreamModelResponseMultiKeyFailover 验证核心故障转移路径:第一个 key
// 返回 401,请求切换到第二个 key 成功;失败 key 进入冷却;retry 事件携带
// key 序号与池大小;请求顺序为 bad-key → good-key。
func TestStreamModelResponseMultiKeyFailover(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	order := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		order = append(order, auth)
		mu.Unlock()
		if strings.Contains(auth, "bad-key") {
			http.Error(w, `{"error":{"message":"invalid api key","type":"invalid_request_error","code":"invalid_api_key"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sseChatChunk("hi from k2"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	a.retryWait = func(context.Context, time.Duration) error { return nil }
	cfg := ConfigState{
		APIFormat:  apiFormatOpenAIChat,
		BaseURL:    server.URL,
		APIKeys:    []string{"bad-key", "good-key"},
		MaxTokens:  32,
		LLMRetries: 1,
	}
	var retries []*modelRetryInfo
	onEvent := func(e modelStreamEvent) {
		if e.Retry != nil {
			retries = append(retries, e.Retry)
		}
	}
	result, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, onEvent)
	if err != nil {
		t.Fatalf("streamModelResponse() error = %v", err)
	}
	if !strings.Contains(result.Content, "hi from k2") {
		t.Fatalf("result content = %q, want to contain %q", result.Content, "hi from k2")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 {
		t.Fatalf("request order = %v, want [bad-key good-key]", order)
	}
	if !strings.Contains(order[0], "bad-key") || !strings.Contains(order[1], "good-key") {
		t.Fatalf("request order = %v, want bad-key then good-key", order)
	}
	if !a.isKeyCoolingDown(cfg, "bad-key") {
		t.Fatal("bad-key should be cooling down after 401")
	}
	if a.isKeyCoolingDown(cfg, "good-key") {
		t.Fatal("good-key should not be cooling down")
	}
	if len(retries) != 1 || retries[0].KeyIndex != 0 || retries[0].TotalKeys != 2 {
		t.Fatalf("retry events = %+v, want 1 event keyIndex=0 totalKeys=2", retries)
	}
}

// TestStreamModelResponseMultiKeySkipsCoolingKey 验证已冷却的主 key 被跳过,
// 请求直接使用下一个可用 key(不会重复命中失败 key)。
func TestStreamModelResponseMultiKeySkipsCoolingKey(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	order := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		order = append(order, auth)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sseChatChunk("ok"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		APIKeys:   []string{"k1", "k2"},
		MaxTokens: 32,
	}
	a.recordKeyFailure(cfg, "k1", keyAuthCooldownDuration)
	_, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("streamModelResponse() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 || !strings.Contains(order[0], "k2") {
		t.Fatalf("request order = %v, want only k2", order)
	}
}

// TestStreamModelResponseAllCoolingProbesAndSucceeds 验证全部 key 冷却时
// 不做无期限硬拒绝:仍用最早到期的 key 探测一次,服务端已恢复则请求成功
// (回归:错误分类曾把限流 429 误判为配额失效,冷却 30 分钟内所有请求
// 立刻失败,只能重启恢复)。
func TestStreamModelResponseAllCoolingProbesAndSucceeds(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	order := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		order = append(order, auth)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sseChatChunk("recovered"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		APIKeys:   []string{"k1", "k2"},
		MaxTokens: 32,
	}
	a.recordKeyFailure(cfg, "k1", keyAuthCooldownDuration)
	a.recordKeyFailure(cfg, "k2", keyAuthCooldownDuration)
	result, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("streamModelResponse() error = %v, want probe to succeed", err)
	}
	if !strings.Contains(result.Content, "recovered") {
		t.Fatalf("result content = %q, want to contain %q", result.Content, "recovered")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 {
		t.Fatalf("request order = %v, want exactly one probe request", order)
	}
}

// TestStreamModelResponseAllCoolingProbeReturnsRealError 验证全部 key 冷却且
// 探测仍失败时,返回真实的服务端错误(而非泛化的 "all API keys are cooling
// down"),且探测有界:每次调用只发一次请求。
func TestStreamModelResponseAllCoolingProbeReturnsRealError(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		http.Error(w, `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","code":"429"}}`, http.StatusTooManyRequests)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		APIKeys:   []string{"k1", "k2"},
		MaxTokens: 32,
	}
	a.recordKeyFailure(cfg, "k1", keyAuthCooldownDuration)
	a.recordKeyFailure(cfg, "k2", keyAuthCooldownDuration)
	_, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, nil)
	if err == nil {
		t.Fatal("expected error when probe still fails")
	}
	if strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("error = %v, want real server error instead of synthetic cooling-down message", err)
	}
	if !strings.Contains(err.Error(), "429") {
		t.Fatalf("error = %v, want to contain real 429", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("requests = %d, want exactly one bounded probe", requests)
	}
}

// TestStreamModelResponseNoSwitchAfterEmit 验证已发出流内容后失败不再切换
// key(避免重复输出):第一个 key 发出一个 delta 后连接出错,请求直接失败,
// 不会用第二个 key 重试。
func TestStreamModelResponseNoSwitchAfterEmit(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	order := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		order = append(order, auth)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// 先发一个合法 delta,再发字段类型错误的 chunk 触发解码失败。
		fmt.Fprint(w, sseChatChunk("partial"))
		fmt.Fprint(w, `data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":123},"finish_reason":null}]}`+"\n\n")
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		APIKeys:   []string{"k1", "k2"},
		MaxTokens: 32,
	}
	var emitted []string
	onEvent := func(e modelStreamEvent) {
		if e.ContentDelta != "" {
			emitted = append(emitted, e.ContentDelta)
		}
	}
	_, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, onEvent)
	if err == nil {
		t.Fatal("expected decode error from malformed chunk")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 {
		t.Fatalf("request order = %v, want only one request (no switch after emit)", order)
	}
	if len(emitted) != 1 || emitted[0] != "partial" {
		t.Fatalf("emitted deltas = %v, want [partial]", emitted)
	}
}

// TestStreamModelResponseSingleKeyNoFailover 验证单 key 路径完全不触发切换:
// 配置重试次数为 0 时，401 直接失败，请求只发生一次。
func TestStreamModelResponseSingleKeyNoFailover(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	order := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		order = append(order, auth)
		mu.Unlock()
		http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat:  apiFormatOpenAIChat,
		BaseURL:    server.URL,
		APIKeys:    []string{"only"},
		MaxTokens:  32,
		LLMRetries: 0,
	}
	retries := 0
	onEvent := func(e modelStreamEvent) {
		if e.Retry != nil {
			retries++
		}
	}
	_, err := a.streamModelResponse(context.Background(), cfg, "test-model",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, onEvent)
	if err == nil {
		t.Fatal("expected error for single bad key")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 {
		t.Fatalf("request order = %v, want single request", order)
	}
	if retries != 0 {
		t.Fatalf("retry events = %d, want 0 for single key", retries)
	}
}

// TestStreamOpenAIChatPreservesMaxReasoningEffort verifies that the selected
// max level reaches the OpenAI-compatible request body unchanged for a model that
// accepts the parameter. The effort is written only for a target whose vendor
// declares the field — see reasoningEffortFamilies — because an endpoint rejects
// an effort its model does not accept.
func TestStreamOpenAIChatPreservesMaxReasoningEffort(t *testing.T) {
	t.Parallel()
	var request map[string]any
	var decodeErr error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decodeErr = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sseChatChunk("ok"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	cfg := ConfigState{
		APIFormat:       apiFormatOpenAIChat,
		BaseURL:         server.URL,
		APIKeys:         []string{"test-key"},
		MaxTokens:       32,
		ReasoningEffort: reasoningEffortMax,
	}
	_, err := a.streamModelResponse(context.Background(), cfg, "gpt-5.1",
		[]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("streamModelResponse() error = %v", err)
	}
	if decodeErr != nil {
		t.Fatalf("decode request body: %v", decodeErr)
	}
	if got, _ := request["reasoning_effort"].(string); got != reasoningEffortMax {
		t.Fatalf("request reasoning_effort = %v, want %q", request["reasoning_effort"], reasoningEffortMax)
	}
}

// TestAnthropicToolsSchemaTypeObject verifies every tool sent on the
// anthropic_messages path serializes input_schema with a concrete
// "type":"object" — a missing type makes gateways/proxies reject the whole
// request with 400 "tools.N.custom.input_schema.type: Field required".
func TestAnthropicToolsSchemaTypeObject(t *testing.T) {
	tools := convertToolsToAnthropic(chatTools())
	if len(tools) == 0 {
		t.Fatal("chatTools() returned no tools")
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for i, tool := range decoded {
		toolObj, ok := tool["tool"].(map[string]any)
		if !ok {
			toolObj = tool
		}
		schema, ok := toolObj["input_schema"].(map[string]any)
		if !ok {
			t.Fatalf("tool[%d] missing input_schema", i)
		}
		if typ, _ := schema["type"].(string); typ != "object" {
			t.Fatalf("tool[%d] input_schema.type = %q, want object", i, typ)
		}
		// The Messages API refuses a top-level oneOf / anyOf / allOf outright, and
		// the 400 it answers with fails the whole request: one such declaration
		// makes every tool of the session unusable.
		for _, keyword := range []string{"oneOf", "anyOf", "allOf"} {
			if variants, ok := schema[keyword]; ok {
				t.Fatalf("tool[%d] input_schema.%s = %#v, want the top level flattened", i, keyword, variants)
			}
		}
	}
}

// TestAnthropicMcpRootCompositeFlattened pins the MCP path: an external tool may
// state its whole shape in a root oneOf (parameters declared only inside the
// branches). Every tool goes through the same Anthropic boundary, so the root
// must reach the wire without the composite keyword and with the branch
// parameters still named — otherwise the model cannot see what to send, and one
// root composite fails the whole request with 400.
func TestAnthropicMcpRootCompositeFlattened(t *testing.T) {
	tools := convertToolsToAnthropic([]openai.Tool{{
		Type: openai.ToolTypeFunction,
		Function: &openai.FunctionDefinition{
			Name:        "mcp__files__locate",
			Description: "locate a file or a url",
			Parameters: map[string]any{
				"type": "object",
				"oneOf": []any{
					map[string]any{"properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []any{"path"}},
					map[string]any{"properties": map[string]any{"url": map[string]any{"type": "string"}}, "required": []any{"url"}},
				},
			},
		},
	}})
	if len(tools) != 1 {
		t.Fatalf("convertToolsToAnthropic returned %d tools, want 1", len(tools))
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	toolObj, ok := decoded[0]["tool"].(map[string]any)
	if !ok {
		toolObj = decoded[0]
	}
	schema, ok := toolObj["input_schema"].(map[string]any)
	if !ok {
		t.Fatalf("missing input_schema in %s", raw)
	}
	for _, keyword := range []string{"oneOf", "anyOf", "allOf"} {
		if _, ok := schema[keyword]; ok {
			t.Fatalf("root %s reached the Anthropic wire: %s", keyword, raw)
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"path", "url"} {
		if _, ok := properties[name]; !ok {
			t.Fatalf("branch parameter %q was dropped; the model cannot see it: %s", name, raw)
		}
	}
	if required, _ := schema["required"].([]any); len(required) != 0 {
		t.Fatalf("required = %v, want none: each branch demands a different field", required)
	}
}

// TestOpenAIChatToolsParametersTypeObject verifies the openai chat path keeps a
// top-level "type":"object" on every tool's parameters, so proxies that
// convert chat->anthropic do not reject the request the same way.
func TestOpenAIChatToolsParametersTypeObject(t *testing.T) {
	raw, err := json.Marshal(chatTools())
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for i, tool := range decoded {
		fn, ok := tool["function"].(map[string]any)
		if !ok {
			t.Fatalf("tool[%d] missing function", i)
		}
		params, ok := fn["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("tool[%d] missing parameters", i)
		}
		if typ, _ := params["type"].(string); typ != "object" {
			t.Fatalf("tool[%d] parameters.type = %q, want object", i, typ)
		}
	}
}

// TestKeylessModelRequestSkipsAuthorization 锁住“API Key 可留空”：本地推理
// （Ollama、LM Studio）没有密钥池时照样发请求，且不带 Authorization 头。
// 之前这里直接返回 "API key is required"，Ollama 连测试连接都跑不起来。
func TestKeylessModelRequestSkipsAuthorization(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sawAuth bool
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		if _, ok := r.Header["Authorization"]; ok {
			sawAuth = true
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseChatChunk("ok"))
		fmt.Fprint(w, sseChatFinishChunk("stop"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	a := newModelTestApp(t)
	result, err := a.streamModelResponse(context.Background(), ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		Model:     "llama3",
		MaxTokens: 32,
	}, "llama3", nil, nil, nil)
	if err != nil {
		t.Fatalf("keyless request error = %v", err)
	}
	if got := strings.TrimSpace(result.Content); got != "ok" {
		t.Fatalf("keyless stream content = %q, want ok", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests == 0 {
		t.Fatal("keyless request never reached the endpoint")
	}
	if sawAuth {
		t.Fatal("a request without a key must not send an Authorization header")
	}
}

// TestKeylessAnthropicRequestSkipsCredentials covers the adapter whose SDK refuses
// a request with no credential at all ("run ant auth login"). A keyless local
// endpoint must still be reached, with no key header on the wire.
func TestKeylessAnthropicRequestSkipsCredentials(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	var mu sync.Mutex
	var sawCredential bool
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		_, hasKey := r.Header["X-Api-Key"]
		if hasKey || r.Header.Get("Authorization") != "" {
			sawCredential = true
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":1,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`)
	}))
	defer server.Close()

	result, err := newModelTestApp(t).streamAnthropicMessages(context.Background(), ConfigState{
		APIFormat: apiFormatAnthropicMessages,
		BaseURL:   server.URL,
		Model:     "local-claude",
		MaxTokens: 32,
	}, "local-claude", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("keyless anthropic request error = %v", err)
	}
	if result == nil {
		t.Fatal("keyless anthropic stream returned no result")
	}
	if content := strings.TrimSpace(result.Content); content != "OK" {
		t.Fatalf("keyless anthropic stream content = %q, want OK", content)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests == 0 {
		t.Fatal("keyless request never reached the endpoint")
	}
	if sawCredential {
		t.Fatal("a keyless anthropic request must not send a key header")
	}
}
