// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/schemautil"
	"ally-dev/internal/tools/toolcall"

	legacyopenai "github.com/sashabaranov/go-openai"
)

// Historical relays sometimes numbered calls from zero on every turn.
// Reserve every original ID before remapping repeats, so a suffix cannot
// steal a later real call's ID or its reasoning_details. Keep this wire-only:
// saved tool cards and status metadata use the original identities.
func chatReplayMessages(messages []legacyopenai.ChatCompletionMessage) []legacyopenai.ChatCompletionMessage {
	first := make(map[string]bool)
	duplicate := false
	for _, m := range messages {
		for _, call := range m.ToolCalls {
			if id := strings.TrimSpace(call.ID); id != "" {
				duplicate = duplicate || first[id]
				first[id] = true
			}
		}
	}
	if !duplicate {
		return messages
	}
	ids := toolcall.NewCallIDFoundry()
	for id := range first {
		ids.Seed(id)
	}
	// Match results in declaration order within their own batch, exactly
	// as repairDanglingToolCalls does for old histories with reused IDs.
	out := cloneChatMessages(messages)
	pending := make(map[string][]string)
	for i := range out {
		m := &out[i]
		if m.Role != legacyopenai.ChatMessageRoleTool {
			clear(pending)
		}
		switch m.Role {
		case legacyopenai.ChatMessageRoleAssistant:
			for j := range m.ToolCalls {
				call := &m.ToolCalls[j]
				raw := call.ID
				id := strings.TrimSpace(raw)
				if id == "" {
					continue
				}
				if first[id] {
					delete(first, id)
				} else {
					call.ID, _ = ids.Claim(id)
				}
				pending[raw] = append(pending[raw], call.ID)
			}
		case legacyopenai.ChatMessageRoleTool:
			if queue := pending[m.ToolCallID]; len(queue) > 0 {
				pending[m.ToolCallID] = queue[1:]
				m.ToolCallID = queue[0]
			}
		}
	}
	return out
}

func (a *App) streamOpenAIChat(ctx context.Context, cfg ConfigState, model string, messages []legacyopenai.ChatCompletionMessage, tools []legacyopenai.Tool, onEvent func(modelStreamEvent)) (*modelStreamResult, error) {
	ctx = withModelRetryBudget(ctx, cfg)
	clientCfg := legacyopenai.DefaultConfig(cfg.APIKey)
	clientCfg.BaseURL = baseURLForAPIFormat(cfg)
	// Request rewrite: the Chat adapter always installs the rewriting transport,
	// because two of its normalizations apply to every request — `content` must
	// be a present key on tool-call/tool messages (see
	// chatRequestRewriteTransport) and OpenRouter-style sticky-session headers
	// are attached there. The reasoning backfill (an explicit, possibly empty
	// reasoning field on every assistant message) is written for every endpoint
	// except the official OpenAI API, and only while the selected level leaves
	// thinking on: without it DeepSeek V4 / Kimi K3 reject a request whose
	// assistant messages omit the field, while "off" has nothing to hand back
	// (chatReasoningBackfillKey).
	replayKey := reasoningReplayKey(cfg, model)
	var turnDetails map[string]json.RawMessage
	if payload := a.reasoningStash.get(replayKey); payload != nil {
		turnDetails = payload.chatDetailsByCallID()
	}
	reasoningKey := chatReasoningBackfillKey(cfg)
	// The plan owns both spellings of the selected level: an effort value resolved
	// against this model's vendor, and what a compatible endpoint gets for "off" —
	// the vendor's stop-thinking field, or its lowest level where the docs say the
	// model cannot stop thinking (see reasoningWireForAdapter and
	// reasoningEffortFamilies).
	reasoningWire := reasoningWireForAdapter(cfg, apiFormatOpenAIChat, model, cfg.ReasoningEffort)
	stopThinking := reasoningWire.StopThinking
	promptCacheKey := promptCacheKeyForRequest(cfg, apiFormatOpenAIChat, model)
	pinStore := promptCachePinStore(cfg)
	streamDone := &sseDoneWatcher{}
	base := modelHTTPClient(cfg, true, 0)
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}

	streamReq := legacyopenai.ChatCompletionRequest{
		Model:         model,
		Messages:      chatReplayMessages(messages),
		StreamOptions: &legacyopenai.StreamOptions{IncludeUsage: true},
	}
	if chatStreamOptionsUnsupported(cfg, model, false) {
		streamReq.StreamOptions = nil
	}
	// Route the token limit to the field the target provider accepts. Both
	// fields are `omitempty`, so only the selected one is serialized — never
	// both. "auto" automatically routes to max_completion_tokens for OpenAI
	// o-series and newer models (which reject max_tokens with a 400 error),
	// and uses max_tokens for other models. Explicit "max_tokens" or
	// "max_completion_tokens" overrides auto-detection.
	if normalizeTokenParam(cfg.TokenParam) == tokenParamOmit {
		// Let the upstream choose its output limit.
	} else if shouldUseMaxCompletionTokens(cfg.TokenParam, model) {
		streamReq.MaxCompletionTokens = cfg.MaxTokens
	} else {
		streamReq.MaxTokens = cfg.MaxTokens
	}
	// Thinking strength: the plan already resolved the level against this model's
	// vendor (see reasoningEffortFamilies) — verbatim, translated, or clamped onto
	// what the vendor declares — so a non-empty value is exactly what belongs on
	// the wire, while "auto" and a vendor that declares no effort field leave it
	// unset.
	if reasoningWire.Effort != "" {
		streamReq.ReasoningEffort = reasoningWire.Effort
	}
	if len(tools) > 0 {
		streamReq.Tools = normalizeToolsForOpenAIChat(tools)
	}
	// The rewrite transport only needs to buffer and inspect the request body
	// when one of its normalizations can actually apply. Deciding that from the
	// typed request keeps plain prompts on the SDK's original replayable body
	// instead of copying and re-parsing the encoded JSON once more.
	skipRewrite := !chatRequestRewriteNeeded(streamReq, reasoningKey, turnDetails, promptCacheKey, pinStore, stopThinking)
	base.Transport = chatSSEFramingTransport{base: &chatRequestRewriteTransport{
		base:           rt,
		reasoningKey:   reasoningKey,
		turnDetails:    turnDetails,
		headers:        sessionAffinityHeaders(cfg),
		promptCacheKey: promptCacheKey,
		pinStore:       pinStore,
		streamDone:     streamDone,
		stopThinking:   stopThinking,
		skipRewrite:    skipRewrite,
	}}
	clientCfg.HTTPClient = base
	client := legacyopenai.NewClientWithConfig(clientCfg)
	// Note: Do NOT set streamReq.ToolChoice = "none" when len(tools) == 0.
	// The official OpenAI Chat Completions API specification (and compatible
	// gateways like Azure, Groq, DeepSeek) strictly rejects requests with
	// HTTP 400 ("'tool_choice' cannot be set without 'tools'") when tools is
	// omitted or empty. When no tools are provided, models cannot execute tools anyway.

	maxRetries := effectiveLLMRetries(cfg)
	// Retry-After 捕获槽随 ctx 进入传输层（见 retryAfterCaptureTransport）：
	// sashabaranov 的错误不带响应头，Chat 兼容路径的退避只能靠这里拿到
	// 服务端建议的等待时间。每轮尝试前 reset，避免上一轮的值污染下一轮。
	retryAfterCap := &retryAfterCapture{}
	ctx = context.WithValue(ctx, retryAfterCaptureKey{}, retryAfterCap)
	result, emitted, err := a.openAIChatStreamAttempt(ctx, cfg, client, streamReq, streamDone, onEvent)
	// 只重试"尚未产出任何输出"的失败:建流失败,或消费阶段在产出内容前
	// 失败(中转常以 HTTP 200 建流,再以流内 {"error":...} 事件返回 529
	// overloaded 之类瞬时错误,错误信息只有文案、不带状态码)。此时重试
	// 无重复输出风险;已产出内容的中断交给上层 runChat 做整轮重试。
	for attempt := 1; err != nil && !emitted && ctx.Err() == nil && attempt <= maxRetries && shouldRetryLLMError(err) && !deferRetryForRecovery(ctx, err); attempt++ {
		retryNum, retryMax, ok := takeModelRetry(ctx)
		if !ok {
			break
		}
		// Prefer the Retry-After the transport captured for this attempt. This loop
		// is the only consumer that can still act on it in a single-key pool: the
		// outer policies read it off the returned error, but they do not retry a
		// request that already produced output, and on one key there is nothing to
		// fail over to. Wrapping keeps the error chain intact (retryAfterError
		// unwraps) so the classification of the next iteration is unchanged, and the
		// post-loop wrap below stays out of the way.
		if retryAfterFromError(err) == 0 {
			if d := retryAfterCap.get(); d > 0 {
				err = &retryAfterError{inner: err, after: d}
			}
		}
		wait := llmRetryDelayForError(retryNum, err)
		emitLLMRetryEvent(onEvent, retryNum, retryMax, err, wait)
		if waitErr := a.waitLLMRetry(ctx, wait); waitErr != nil {
			return nil, waitErr
		}
		retryAfterCap.reset()
		if chatStreamOptionsUnsupported(cfg, model, false) {
			streamReq.StreamOptions = nil
		}
		result, emitted, err = a.openAIChatStreamAttempt(ctx, cfg, client, streamReq, streamDone, onEvent)
	}
	if err != nil {
		// 把传输层捕获的 Retry-After 附到错误上，供上层（多 key 轮换、
		// 轮次重试）的退避决策使用。包装不改文案，分类不受影响。
		if retryAfterFromError(err) == 0 {
			if d := retryAfterCap.get(); d > 0 {
				err = &retryAfterError{inner: err, after: d}
			}
		}
		return nil, err
	}
	return result, nil
}

// openAIChatStreamAttempt 执行一次完整的 OpenAI Chat 建流与消费。第二个
// 返回值报告本次尝试是否已产出输出(assistant/reasoning/toolCalls 任一非空),
// 调用方据此判定适配器内重试是否安全(无输出则重试不会造成重复)。
func (a *App) openAIChatStreamAttempt(ctx context.Context, cfg ConfigState, client *legacyopenai.Client, streamReq legacyopenai.ChatCompletionRequest, streamDone *sseDoneWatcher, onEvent func(modelStreamEvent)) (result *modelStreamResult, emitted bool, err error) {
	var usage *modelUsage
	defer func() {
		noteRunModelUsage(ctx, usage, result)
		if err != nil && usage != nil {
			a.recordLLMUsageContext(ctx, streamReq.Model, cfg.Workspace, usage, 0)
		}
	}()
	// The terminator watcher is owned by the caller and therefore survives this
	// attempt's retries. A `[DONE]` that a failed attempt read off the wire must
	// not be inherited by the next one: the retry's connection can be cut
	// mid-stream, and a stale terminator would make that truncated response pass
	// the {finish_reason, [DONE]} check and be persisted as a complete turn.
	streamDone.reset()
	stream, err := client.CreateChatCompletionStream(ctx, streamReq)
	if err != nil && streamReq.StreamOptions != nil && isStreamOptionsRejectedError(err) {
		chatStreamOptionsUnsupported(cfg, streamReq.Model, true)
		log.Printf("[llm] gateway rejected stream_options: %v", err)
	}
	if err != nil {
		return nil, false, err
	}
	defer stream.Close()

	var assistant strings.Builder
	var reasoning strings.Builder
	// mergedDetails accumulates OpenRouter-style reasoning_details across the
	// stream so the next request of this tool loop can replay them.
	mergedDetails := []map[string]any{}
	// reasoningPresent: the provider explicitly emitted a reasoning field
	// (possibly empty). go-openai unmarshals an absent field and an explicit
	// empty string identically, so this only turns true once non-empty
	// reasoning text arrives; the wire field for the next request is filled by
	// the rewrite transport instead (see chatReasoningBackfillKey).
	reasoningPresent := false
	var reasoningState struct {
		tag      string
		openTag  string
		closeTag string
		inTag    bool
		partial  string
	}
	if cfg.ReasoningTag != "" && cfg.ReasoningTag != "reasoning_content" {
		reasoningState.tag = cfg.ReasoningTag
		reasoningState.openTag = "<" + cfg.ReasoningTag + ">"
		reasoningState.closeTag = "</" + cfg.ReasoningTag + ">"
	}
	// toolAcc 把流式增量归入对应调用;它必须在整个流期间保持存活,否则只带
	// index、不带 id 的增量无法跨块匹配。id 表先由对话历史播种:中转跨回合复用
	// 同一个 id 时会被改写成唯一 id,而不是让下一个请求带上重复的 tool_call id。
	toolAcc := newToolCallAccumulator(nil)
	toolAcc.seedConversation(streamReq.Messages)
	toolCalls := []legacyopenai.ToolCall{}
	toolEventGate := newModelToolCallEventGate(func(event modelStreamEvent) {
		emitModelStreamEvent(onEvent, event)
	})
	gotFinishReason := false
	stopReason := ""
	hasOutput := func() bool {
		return assistant.Len() > 0 || reasoning.Len() > 0 || len(toolCalls) > 0
	}
	appendText := func(content, thinking string) {
		if content == "" && thinking == "" {
			return
		}
		assistant.WriteString(content)
		reasoning.WriteString(thinking)
		emitModelStreamEvent(onEvent, modelStreamEvent{ContentDelta: content, ReasoningDelta: thinking})
	}
	for {
		raw, err := stream.RecvRaw()
		if errors.Is(err, io.EOF) {
			// 终止判定与另外两个适配器一致:必须收到显式终止标记。go-openai 把
			// `[DONE]` 与"连接在帧边界被切断"归一成同一个 io.EOF,所以这里同时
			// 接受真实的 `[DONE]`(由 sseDoneReadCloser 记录)与 finish_reason;
			// 两者都没有就是半截流。已产出内容时返回 hasOutput()=true,适配器内
			// 不再重试（避免重复输出）,由上层 runChat 整轮重试。
			if !gotFinishReason && (streamDone == nil || !streamDone.Done()) {
				return nil, hasOutput(), errChatStreamNoFinishReason
			}
			streamDone.drainTail()
			break
		}
		if err != nil {
			// A finish_reason closes the choice, but the usage-only chunk may
			// follow it. Keep reading for usage; a later transport failure must
			// not regenerate a completed choice. Explicit API errors and user
			// cancellation still fail normally.
			var apiErr *legacyopenai.APIError
			if errors.As(err, &apiErr) {
				return nil, hasOutput(), newChatStreamError(apiErr, err)
			}
			var networkError net.Error
			var decodeErr *llmStreamEventDecodeError
			if gotFinishReason && ctx.Err() == nil && !errors.As(err, &decodeErr) &&
				(errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errStreamIdleTimeout) || errors.As(err, &networkError)) {
				break
			}
			return nil, hasOutput(), err
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var resp chatStreamChunk
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, hasOutput(), wrapLLMStreamEventDecode(fmt.Errorf("decode chat stream event: %w", err))
		}
		if resp.Usage != nil {
			usage = modelUsageFromLegacy(resp.Usage, raw)
		} else if len(resp.Choices) > 0 && len(raw) > 0 && chunkMentionsUsageKey(raw) {
			if choiceUsage := extractChoiceUsageFromRaw(raw); choiceUsage != nil {
				usage = modelUsageFromLegacy(choiceUsage, raw)
			}
		}
		if providerErr := chatStreamErrorFromChunk(resp.Error); providerErr != nil {
			return nil, hasOutput(), providerErr
		}
		if len(resp.Choices) == 0 {
			if gotFinishReason && resp.Usage != nil {
				streamDone.drainTail()
				break // final usage-only chunk
			}
			continue
		}
		delta := resp.Choices[0].Delta
		if resp.Choices[0].FinishReason != "" {
			gotFinishReason = true
			stopReason = string(resp.Choices[0].FinishReason)
			if strings.EqualFold(strings.TrimSpace(stopReason), "error") {
				return nil, hasOutput(), errors.New("OpenAI-compatible Chat stream ended with finish_reason=error")
			}
		}
		// Structured reasoning (OpenRouter reasoning_details, vLLM reasoning)
		// arrives in every chunk: the text feeds the thinking panel, the detail
		// objects are merged for replay on the next request of this loop.
		streamReasoningText, streamReasoningDetails := parseStreamReasoning(raw)
		for _, detail := range streamReasoningDetails {
			mergedDetails = appendChatReasoningDetail(mergedDetails, detail)
		}
		reasoningText := delta.ReasoningContent
		if reasoningText == "" {
			reasoningText = streamReasoningText
		}
		reasoningPresent = reasoningPresent || reasoningText != ""
		hasTagContent := reasoningState.tag != "" &&
			(reasoningState.inTag || reasoningState.partial != "" || strings.Contains(delta.Content, "<"))
		if hasTagContent {
			// Parse inline tags even when the relay also sends reasoning in a
			// separate delta field. Prefer the structured text for that chunk
			// so a duplicated inline copy does not render twice.
			appendText("", reasoningText)
			appendInlineReasoning := func(text string) {
				if reasoningText == "" {
					appendText("", text)
				}
			}
			text := delta.Content
			if reasoningState.partial != "" {
				text = reasoningState.partial + text
				reasoningState.partial = ""
			}
			remaining := text
			for len(remaining) > 0 {
				if reasoningState.inTag {
					// Look for close tag.
					idx := strings.Index(remaining, reasoningState.closeTag)
					if idx >= 0 {
						appendInlineReasoning(remaining[:idx])
						remaining = remaining[idx+len(reasoningState.closeTag):]
						reasoningState.inTag = false
					} else {
						// Check if remaining ends with a partial close tag.
						overlap := partialTagMatch(remaining, reasoningState.closeTag)
						if overlap > 0 {
							appendInlineReasoning(remaining[:len(remaining)-overlap])
							reasoningState.partial = remaining[len(remaining)-overlap:]
							remaining = ""
						} else {
							appendInlineReasoning(remaining)
							remaining = ""
						}
					}
				} else {
					// Look for open tag.
					idx := strings.Index(remaining, reasoningState.openTag)
					if idx >= 0 {
						if idx > 0 {
							appendText(remaining[:idx], "")
						}
						remaining = remaining[idx+len(reasoningState.openTag):]
						reasoningState.inTag = true
					} else {
						// Check if remaining ends with a partial open tag.
						overlap := partialTagMatch(remaining, reasoningState.openTag)
						if overlap > 0 && overlap < len(reasoningState.openTag) {
							appendText(remaining[:len(remaining)-overlap], "")
							reasoningState.partial = remaining[len(remaining)-overlap:]
							remaining = ""
						} else {
							appendText(remaining, "")
							remaining = ""
						}
					}
				}
			}
			// Refusal text is visible output, not an inline reasoning fragment.
			appendText(delta.Refusal, "")
		} else {
			// Keep the chunk atomic: its last reasoning must not follow its answer.
			appendText(delta.Content+delta.Refusal, reasoningText)
		}
		if len(delta.ToolCalls) > 0 {
			toolCalls = toolAcc.merge(delta.ToolCalls)
			toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
		}
	}

	// Flush any residual partial tag content left in the streaming parser.
	if reasoningState.tag != "" && reasoningState.partial != "" {
		if reasoningState.inTag {
			appendText("", reasoningState.partial)
		} else {
			appendText(reasoningState.partial, "")
		}
	}

	// Record this response's OpenRouter-style reasoning details as one turn of
	// the session ledger, keyed by the turn's tool-call ids: every later
	// request replays them on this turn's own assistant message, so the
	// message prefix stays byte-identical across agent steps (the key is
	// model-scoped). A response without details records no turn; earlier
	// turns keep theirs.
	if detailsJSON := chatReasoningDetailsJSON(mergedDetails); len(detailsJSON) > 0 && len(toolCalls) > 0 {
		a.reasoningStash.appendTurn(reasoningReplayKey(cfg, streamReq.Model), reasoningTurn{
			callIDs:     toolCallIDsOf(toolCalls),
			chatDetails: detailsJSON,
		})
	}

	if notes := toolAcc.diagnostics(); len(notes) > 0 {
		log.Printf("[toolcall] %s", strings.Join(notes, "; "))
	}

	return &modelStreamResult{
		Content:          assistant.String(),
		Reasoning:        reasoning.String(),
		ReasoningPresent: reasoningPresent || reasoning.Len() > 0,
		ToolCalls:        normalizeToolCalls(toolCalls),
		Usage:            usage,
		StopReason:       stopReason,
	}, hasOutput(), nil
}

// Remember an explicit capability rejection briefly, across tool rounds. This
// prevents paying one known-invalid 400 per request on compatible gateways.
// The bounded process-local cache contains only hashes and expiry timestamps.
var chatStreamOptionsCache = struct {
	sync.Mutex
	entries map[[32]byte]time.Time
}{entries: make(map[[32]byte]time.Time)}

func chatStreamOptionsUnsupported(cfg ConfigState, model string, rejected bool) bool {
	headers, _ := json.Marshal(normalizeCustomHeaders(cfg.CustomHeaders))
	key := sha256.Sum256([]byte(baseURLForAPIFormat(cfg) + "\x00" + model + "\x00" + cfg.APIKey + "\x00" + string(headers)))
	now := time.Now()
	chatStreamOptionsCache.Lock()
	defer chatStreamOptionsCache.Unlock()
	if until := chatStreamOptionsCache.entries[key]; until.After(now) {
		return true
	}
	delete(chatStreamOptionsCache.entries, key)
	if !rejected {
		return false
	}
	if len(chatStreamOptionsCache.entries) >= 64 {
		var oldest [32]byte
		var oldestAt time.Time
		for k, v := range chatStreamOptionsCache.entries {
			if oldestAt.IsZero() || v.Before(oldestAt) {
				oldest, oldestAt = k, v
			}
		}
		delete(chatStreamOptionsCache.entries, oldest)
	}
	chatStreamOptionsCache.entries[key] = now.Add(10 * time.Minute)
	return true
}

// isStreamOptionsRejectedError 判定建流失败是否因为网关不支持 stream_options
// 参数。这类网关在 400 报错文本里转述被拒绝的参数名；判定收紧为：400 语义
// + 文本提及该字段名。纯文本命中而没有任何 400 语义时不再降级，避免把无关
// 报错误判为参数被拒。文本来自 provider/中继，无法完全脱离字符串匹配。
func isStreamOptionsRejectedError(err error) bool {
	if err == nil || !isProvider400Error(err) {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "stream_options")
}

func normalizeToolsForOpenAIChat(tools []legacyopenai.Tool) []legacyopenai.Tool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]legacyopenai.Tool, len(tools))
	for i, t := range tools {
		out[i] = t
		if t.Function == nil {
			continue
		}
		// A function tool must always carry a parameters object: the field is
		// required by the API, and the Anthropic / Responses converters build the
		// same default through schemautil.Map. Routing all three adapters through
		// one path means a tool declared without parameters can never serialize
		// into a request that omits the key (schemautil.Map maps nil to
		// {"type":"object","properties":{}}).
		fn := *t.Function
		fn.Parameters = schemautil.Map(t.Function.Parameters)
		out[i].Function = &fn
	}
	return out
}

// chunkMentionsUsageKey reports whether a chunk's raw bytes mention the "usage"
// key at all. choices[0].usage is the only thing extractChoiceUsageFromRaw can
// find, so a chunk without the literal key always decoded to nil; the scan saves
// that second decode on every content-only chunk. A provider that escaped the
// key as \u0075sage would slip past — no JSON encoder escapes ASCII letters.
func chunkMentionsUsageKey(raw []byte) bool {
	return bytes.Contains(raw, []byte(`"usage"`))
}

func extractChoiceUsageFromRaw(raw []byte) *legacyopenai.Usage {
	var chunk struct {
		Choices []struct {
			Usage *legacyopenai.Usage `json:"usage"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &chunk) == nil && len(chunk.Choices) > 0 && chunk.Choices[0].Usage != nil {
		return chunk.Choices[0].Usage
	}
	return nil
}

// modelUsageFromLegacy maps the OpenAI-compatible usage struct. DeepSeek returns
// cache counters as top-level prompt_cache_{hit,miss}_tokens (not parsed by the
// sashabaranov struct), and Moonshot (Kimi) returns top-level cached_tokens (or
// choices[0].usage.cached_tokens in streaming chunks), so raw is re-scanned to
// recover them when present; OpenAI/MiMo carry them nested under
// prompt_tokens_details.cached_tokens.
func modelUsageFromLegacy(usage *legacyopenai.Usage, raw []byte) *modelUsage {
	if usage == nil {
		return nil
	}
	hit, miss := 0, 0
	if usage.PromptTokensDetails != nil {
		hit = usage.PromptTokensDetails.CachedTokens
	}
	// DeepSeek 与 Moonshot 顶层字段（sashabaranov 不解析，从原始 JSON 补取）。
	// 支持顶层 usage 与 choices[0].usage（Moonshot 流式专有格式）。
	var extra struct {
		Usage *struct {
			PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
			PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
			CachedTokens          int `json:"cached_tokens"`
		} `json:"usage"`
		Choices []struct {
			Usage *struct {
				PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
				PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
				CachedTokens          int `json:"cached_tokens"`
			} `json:"usage"`
		} `json:"choices"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &extra) == nil {
		target := extra.Usage
		if target == nil && len(extra.Choices) > 0 {
			target = extra.Choices[0].Usage
		}
		if target != nil {
			if target.PromptCacheHitTokens > 0 || target.PromptCacheMissTokens > 0 {
				hit = target.PromptCacheHitTokens
				miss = target.PromptCacheMissTokens
			} else if target.CachedTokens > 0 {
				hit = target.CachedTokens
			}
		}
	}
	if miss == 0 && usage.PromptTokens > hit {
		miss = usage.PromptTokens - hit
	}
	result := &modelUsage{
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
		CacheHitTokens:   hit,
		CacheMissTokens:  miss,
	}
	if usage.CompletionTokensDetails != nil {
		result.ReasoningTokens = usage.CompletionTokensDetails.ReasoningTokens
	}
	return result
}
