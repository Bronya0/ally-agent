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
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"

	"ally-dev/internal/tools/schemautil"
	"ally-dev/internal/tools/toolcall"

	legacyopenai "github.com/sashabaranov/go-openai"
)

func (a *App) streamOpenAIResponses(ctx context.Context, cfg ConfigState, model string, messages []legacyopenai.ChatCompletionMessage, tools []legacyopenai.Tool, onEvent func(modelStreamEvent)) (*modelStreamResult, error) {
	ctx = withModelRetryBudget(ctx, cfg)
	// Replay the reasoning items captured from every tool-loop turn of this
	// session: OpenAI requires them around function calls, and under
	// store=false the encrypted_content is the only carrier. Each turn's items
	// are replayed right before that turn's own function_call outputs — on
	// every request, not just the trailing turn's — so the model resumes its
	// reasoning instead of starting over (quality) and the input prefix stays
	// byte-identical across agent steps (prompt cache).
	replayKey := reasoningReplayKey(cfg, model)
	replay := a.reasoningStash.get(replayKey)
	if skips := responsesReplaySkips(messages, replay); len(skips) > 0 && endpointRequiresReasoningReplay(cfg) {
		// 该端点要求每个工具回合把思考交回，而这一回合发的是“没有思考”的形状：
		// 请求会被服务商回 400（DeepSeek: "The `reasoning_text` in the thinking
		// mode must be passed back to the API"）。记一行，否则这种拒绝只表现为
		// “模型忽然报 400”，看不出是回放没命中。
		a.logAppError("responses reasoning replay did not cover a tool turn",
			"route", cfg.responsesPromptCacheKey, "model", model,
			"skips", strings.Join(skips, " "), "messageCount", len(messages))
	}
	body := buildOpenAIResponsesRequest(cfg, model, messages, tools, replay)

	maxRetries := effectiveLLMRetries(cfg)
	result, emitted, err := a.openAIResponsesStreamAttempt(ctx, cfg, body, onEvent)
	// 只重试"尚未产出任何输出"的失败:建流失败,或消费阶段在产出内容前
	// 失败(流内 error/response.failed 事件等)。此时重试无重复输出风险;
	// 已产出内容的中断交给上层 runChat 做整轮重试。
	for attempt := 1; err != nil && !emitted && ctx.Err() == nil && attempt <= maxRetries && shouldRetryLLMError(err) && !deferRetryForRecovery(ctx, err); attempt++ {
		retryNum, retryMax, ok := takeModelRetry(ctx)
		if !ok {
			break
		}
		wait := llmRetryDelayForError(retryNum, err)
		notePerfRetry(ctx, err, wait)
		emitLLMRetryEvent(onEvent, retryNum, retryMax, err, wait)
		if waitErr := a.waitLLMRetry(ctx, wait); waitErr != nil {
			return nil, waitErr
		}
		result, emitted, err = a.openAIResponsesStreamAttempt(ctx, cfg, body, onEvent)
	}
	if err != nil {
		return nil, err
	}
	a.captureResponsesOutput(cfg, model, messages, result)
	return result, nil
}

// openAIResponsesStreamAttempt 执行一次完整的 Responses 建流与消费。第二个
// 返回值报告本次尝试是否已产出输出(文本/推理/工具调用/图片任一非空),
// 调用方据此判定适配器内重试是否安全(无输出则重试不会造成重复)。
func (a *App) openAIResponsesStreamAttempt(ctx context.Context, cfg ConfigState, body legacyopenai.CreateResponseRequest, onEvent func(modelStreamEvent)) (result *modelStreamResult, emitted bool, err error) {
	diagnostic := beginPerfAttempt(ctx, cfg, string(body.Model))
	defer func() { diagnostic.finish(err) }()
	if diagnostic != nil {
		ctx = context.WithValue(ctx, perfAttemptKey{}, diagnostic)
	}
	stream, err := newOpenAIResponsesSSEStream(ctx, cfg, body)
	if err != nil {
		noteRunModelUsage(ctx, nil, nil)
		return nil, false, err
	}
	defer func() {
		noteRunModelUsage(ctx, stream.observedUsage, result)
		if err != nil && stream.observedUsage != nil {
			a.recordLLMUsageContext(ctx, string(body.Model), cfg.Workspace, stream.observedUsage, 0)
		}
	}()
	stream.diagnostic = diagnostic
	return a.consumeOpenAIResponsesStream(cfg, body, stream, onEvent)
}

func (a *App) consumeOpenAIResponsesStream(cfg ConfigState, body legacyopenai.CreateResponseRequest, stream *openAIResponsesSSEStream, onEvent func(modelStreamEvent)) (*modelStreamResult, bool, error) {
	defer stream.Close()

	var assistant strings.Builder
	var reasoning strings.Builder
	// reasoningItems captures completed reasoning items (with encrypted
	// content) for replay on the next request of this tool loop.
	reasoningItems := []responsesReasoningItem{}
	toolCalls := []legacyopenai.ToolCall{}
	var argumentBuffers streamTextBuffers
	toolIndexByOutput := map[int64]int{}
	toolIndexByItemID := map[string]int{}
	toolEventGate := newModelToolCallEventGate(func(event modelStreamEvent) {
		emitModelStreamEvent(onEvent, event)
	})
	var usage *modelUsage
	finalOutputText := ""
	var streamErr error
	gotTerminalEvent := false
	var outputCapture responsesOutputCapture
	// stopReason is the Responses equivalent of a finish_reason: it is derived
	// from the terminal event so the run reports truncation / filtering the same
	// way the Chat and Anthropic adapters do (see modelResponseStopError).
	stopReason := ""
	images := []modelImage{}
	imageIndexes := map[string]int{}
	emitImage := func(id, b64 string, partial bool) {
		const dataPrefix = "data:image/png;base64,"
		id = strings.TrimSpace(id)
		b64 = strings.TrimSpace(b64)
		if id == "" || b64 == "" {
			return
		}
		idx, exists := imageIndexes[id]
		// Do not let a late preview replace a final image. item.done and
		// completed can also carry the same final image; keep changed finals
		// but do not persist a duplicate of the existing one.
		if exists && !images[idx].Partial && (partial || images[idx].DataURL[len(dataPrefix):] == b64) {
			return
		}
		img := modelImage{ID: id, DataURL: dataPrefix + b64, MimeType: "image/png", Partial: partial}
		if !exists {
			imageIndexes[id] = len(images)
			images = append(images, img)
		} else {
			images[idx] = img
		}
		emitModelStreamEvent(onEvent, modelStreamEvent{Image: &img})
	}
	hasOutput := func() bool {
		return assistant.Len() > 0 || reasoning.Len() > 0 || len(toolCalls) > 0 || len(images) > 0
	}

	for stream.Next() {
		event, rawEvent, err := stream.Event()
		stream.diagnostic.event(string(event.Type), rawEvent)
		if err != nil {
			if cfg.AuthType != authChatGPTOAuth && isIncompleteStreamJSON(err) && len(toolCalls) == 0 && (assistant.Len() > 0 || reasoning.Len() > 0) {
				break
			}
			return nil, hasOutput(), wrapLLMStreamEventDecode(fmt.Errorf("decode responses stream event: %w", err))
		}
		outputCapture.observe(string(event.Type), rawEvent)
		switch event.Type {
		case "response.output_text.delta":
			if event.Delta != "" {
				assistant.WriteString(event.Delta)
				emitModelStreamEvent(onEvent, modelStreamEvent{ContentDelta: event.Delta})
			}
		case "response.reasoning_summary_text.delta":
			if event.Delta != "" {
				reasoning.WriteString(event.Delta)
				emitModelStreamEvent(onEvent, modelStreamEvent{ReasoningDelta: event.Delta})
			}
		case "response.reasoning_text.delta":
			// Raw reasoning text, streamed when the request asks for it instead
			// of (or in addition to) the summarized form (pi
			// openai-responses-shared.ts:623-632 handles both).
			if event.Delta != "" {
				reasoning.WriteString(event.Delta)
				emitModelStreamEvent(onEvent, modelStreamEvent{ReasoningDelta: event.Delta})
			}
		case "response.reasoning_summary_part.done":
			// Summary parts are separate paragraphs: pi closes each one with a
			// blank line (openai-responses-shared.ts:613-622) instead of letting
			// consecutive parts run together in the thinking panel. A separator is
			// only written when there is something to separate, so an empty part
			// cannot turn into the response's only "output".
			if reasoning.Len() > 0 {
				reasoning.WriteString("\n\n")
				emitModelStreamEvent(onEvent, modelStreamEvent{ReasoningDelta: "\n\n"})
			}
		case "response.refusal.delta":
			// A refusal is user-visible answer text: dropping it left the panel
			// empty even though the model answered.
			if event.Delta != "" {
				assistant.WriteString(event.Delta)
				emitModelStreamEvent(onEvent, modelStreamEvent{ContentDelta: event.Delta})
			}
		case "response.output_item.added":
			if event.Item != nil && event.Item.Type == "function_call" {
				idx := ensureResponsesToolCall(&toolCalls, toolIndexByOutput, toolIndexByItemID, int64(event.OutputIndex), event.Item.ID)
				updateToolCallFromResponsesItem(&toolCalls[idx], *event.Item)
				toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
			}
		case "response.function_call_arguments.delta":
			idx := ensureResponsesToolCall(&toolCalls, toolIndexByOutput, toolIndexByItemID, int64(event.OutputIndex), event.ItemID)
			args := &toolCalls[idx].Function.Arguments
			*args = argumentBuffers.append(idx, *args, event.Delta)
			toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
		case "response.function_call_arguments.done":
			idx := ensureResponsesToolCall(&toolCalls, toolIndexByOutput, toolIndexByItemID, int64(event.OutputIndex), event.ItemID)
			// The done event carries the authoritative full arguments, but a
			// non-compliant relay may omit the field: an empty overwrite would
			// wipe the accumulated deltas and the tool would silently run with
			// "{}". Keep the accumulated value instead (kimi requires the field
			// outright, openai-responses.ts:973-980; pi falls back to the
			// terminal item, openai-responses-shared.ts:711). A non-empty final
			// value always wins, exactly like pi's overwrite.
			if strings.TrimSpace(event.Arguments) != "" {
				toolCalls[idx].Function.Arguments = event.Arguments
			}
			toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
		case "response.output_item.done":
			if event.Item != nil && event.Item.Type == "function_call" {
				idx := ensureResponsesToolCall(&toolCalls, toolIndexByOutput, toolIndexByItemID, int64(event.OutputIndex), event.Item.ID)
				updateToolCallFromResponsesItem(&toolCalls[idx], *event.Item)
				toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
			} else if event.Item != nil && event.Item.Type == "reasoning" {
				// Capture the completed reasoning item (its encrypted_content is
				// only complete at output_item.done) for stateless replay on the
				// next request of this tool loop. Every documented field is kept so
				// the next request can send back a copy of the item the API
				// produced.
				if captured, ok := captureResponsesReasoningItem(responsesEventItem(rawEvent)); ok {
					reasoningItems = append(reasoningItems, captured)
				}
			} else if event.Item != nil && event.Item.Type == "image_generation_call" {
				imageCall := responsesEventItem(rawEvent)
				emitImage(imageCall.ID, imageCall.Result, false)
			}
		case "response.image_generation_call.partial_image":
			emitImage(event.ItemID, event.PartialImageB64, true)
		case "error":
			// code/message/param formatting matches kimi-code
			// (openai-responses.ts:228-236, 1004-1012) so the text keeps the
			// markers ("insufficient_quota", "429", "rate_limit") the retry and
			// key classifiers match on, instead of degrading to ": message".
			streamErr = errors.New("OpenAI Responses stream error: " + responsesErrorText(event.Code, event.Message, responsesErrorParam(event.Param)))
		case "response.failed":
			usage = modelUsageFromResponsesEvent(rawEvent)
			response := responsesTerminal(rawEvent)
			code := string(response.Error.Code)
			message := response.Error.Message
			if strings.TrimSpace(code) == "" && strings.TrimSpace(message) == "" {
				// No error object: fall back to incomplete_details.reason the way
				// kimi (openai-responses.ts:323-350) and pi
				// (openai-responses.ts:742-752) do.
				if reason := response.IncompleteDetails.Reason; reason != "" {
					code = "response.incomplete"
					message = string(reason)
				}
			}
			streamErr = errors.New("OpenAI Responses response.failed: " + responsesErrorText(code, message, ""))
		case "response.completed", "response.incomplete":
			gotTerminalEvent = true
			response := responsesTerminal(rawEvent)
			if len(toolCalls) > 0 && len(response.Output) > 0 {
				if indexes := responsesTerminalToolIndexes(response.Output, toolCalls, toolIndexByItemID); indexes != nil {
					toolIndexByOutput = indexes
				}
			}
			usage = modelUsageFromResponses(response.Usage)
			// Read the original event for compatible providers' additional usage
			// counters and field-presence semantics.
			if rawUsage := modelUsageFromResponsesEvent(rawEvent); rawUsage != nil {
				usage = rawUsage
			}
			// Some gateways omit deltas. The SDK aggregate excludes refusal
			// parts, so preserve their order before emitting a terminal suffix.
			finalOutputText = responsesTerminalText(response)
			shown := assistant.String()
			missing, matches := strings.CutPrefix(finalOutputText, shown)
			if !matches {
				// A relay may have streamed only text, even though its final
				// parts interleave a refusal. Recover the known text suffix
				// without inserting any content before the displayed prefix.
				missing, matches = strings.CutPrefix(response.GetOutputText(), shown)
			}
			if matches && missing != "" {
				assistant.WriteString(missing)
				emitModelStreamEvent(onEvent, modelStreamEvent{ContentDelta: missing})
			}
			for _, imageCall := range responsesTerminalImages(rawEvent) {
				emitImage(imageCall.ID, imageCall.Result, false)
			}
			if event.Type == "response.completed" {
				stopReason = "stop"
				break
			}
			reason := response.IncompleteDetails.Reason
			// "max_output_tokens" is the Responses API equivalent of
			// finish_reason: "length". It is a normal terminal state of the
			// response rather than a broken stream, so it is reported through
			// StopReason — modelResponseStopError turns that into the same
			// actionable Max Tokens message the other two adapters produce —
			// instead of as a stream error that would be retried.
			switch reason {
			case "":
				// A relay may omit the reason, but this is still not a
				// successful turn. Keep the partial output for the caller.
				stopReason = "incomplete"
			case "max_output_tokens":
				stopReason = "length"
			case "content_filter":
				stopReason = "content_filter"
				streamErr = errors.New("OpenAI Responses was stopped by the content filter")
			default:
				streamErr = fmt.Errorf("response incomplete: %s", reason)
			}
		default:
			// Unknown-but-typed events stay ignored (kimi: "unknown future event
			// types carry no data we currently consume"). Only payloads WITHOUT a
			// type field are examined: some gateways forward their error object
			// that way ({"message":"..."}), which the SDK decodes with an empty
			// Type — dropping it silently ended runs with a misleading "stream
			// ended without terminal event". Kimi surfaces these and unpacks the
			// nested gateway JSON (openai-responses.ts:884-892, 270-321).
			if event.Type == "" {
				if msg := untypedResponsesErrorMessage(rawEvent); msg != "" {
					streamErr = errors.New(msg)
				}
			}
		}
		if cfg.AuthType == authChatGPTOAuth && (event.Type == "error" || event.Type == "response.failed") {
			streamErr = fmt.Errorf("%w (request ID %s)", chatGPTStreamError(rawEvent, stream.authorization), stream.requestID)
		}
		stream.observedUsage = usage
		if streamErr != nil || gotTerminalEvent {
			break
		}
	}
	if streamErr != nil {
		return nil, hasOutput(), streamErr
	}
	if !gotTerminalEvent {
		if err := stream.Err(); err != nil {
			return nil, hasOutput(), err
		}
	}
	if !gotTerminalEvent {
		return nil, hasOutput(), errors.New("stream ended without terminal event")
	}
	stream.tail.drainCompletedTail()
	// The terminal output is authoritative and can fill in missing item.done
	// events from compatible gateways. Reconcile by item id, never by index
	// alone, before the result is executed or stored for replay.
	nativeOutput, nativeIndexes := outputCapture.indexedOutput()
	nativeCallSlots := make(map[int]int)
	if len(nativeOutput) > 0 {
		reasoningItems = nil
		var finalText strings.Builder
		for i, raw := range nativeOutput {
			var item responsesOutputItem
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			switch item.Type {
			case "function_call":
				idx := ensureResponsesToolCall(&toolCalls, toolIndexByOutput, toolIndexByItemID, nativeIndexes[i], item.ID)
				updateToolCallFromResponsesItem(&toolCalls[idx], item.ResponseOutputItem)
				nativeCallSlots[i] = idx
			case "reasoning":
				if captured, ok := captureResponsesReasoningItem(item); ok {
					reasoningItems = append(reasoningItems, captured)
				}
			case "message":
				appendResponsesMessageText(&finalText, raw)
			}
		}
		if text := finalText.String(); text != "" && strings.HasPrefix(text, assistant.String()) {
			missing := text[assistant.Len():]
			if missing != "" {
				assistant.WriteString(missing)
				emitModelStreamEvent(onEvent, modelStreamEvent{ContentDelta: missing})
			}
		}
	}
	// Claim ids regardless of replay scope, terminal status or native output.
	// Do this before recording either replay ledger, so both use execution ids.
	if stream.callIDs == nil {
		stream.callIDs = toolcall.NewCallIDFoundry()
	}
	toolCalls = normalizeToolCalls(toolCalls)
	for i := range toolCalls {
		toolCalls[i].ID = claimWireCallID(stream.callIDs, toolCalls[i].ID, toolcall.ForResponsesCall)
	}
	// Item identity disambiguates multiple calls with the same provider call_id.
	toolItemIDs := make(map[string]string)
	for itemID, index := range toolIndexByItemID {
		call := toolCalls[index]
		captureResponsesToolItemID(toolItemIDs, call, legacyopenai.ResponseOutputItem{ID: itemID, CallID: call.ID})
	}
	bindResponsesOutputCalls(nativeOutput, nativeCallSlots, toolCalls)
	if len(toolCalls) > 0 {
		toolEventGate.emit(modelStreamEvent{ToolCalls: toolCalls})
	}
	if len(reasoningItems) > 0 && len(toolCalls) > 0 {
		a.reasoningStash.appendTurn(reasoningReplayKey(cfg, string(body.Model)), reasoningTurn{
			callIDs:        toolCallIDsOf(toolCalls),
			responses:      reasoningItems,
			responsesItems: toolItemIDs,
		})
	}
	content := assistant.String()
	if content == "" && finalOutputText != "" {
		content = finalOutputText
	}
	emitted := hasOutput()
	// Previews are streamed to the UI, but never make an otherwise empty
	// terminal response a success: no usable image was delivered.
	finalImages := slices.DeleteFunc(images, func(image modelImage) bool { return image.Partial })
	return &modelStreamResult{
		responsesOutput:  nativeOutput,
		Content:          content,
		Reasoning:        reasoning.String(),
		ReasoningPresent: len(reasoningItems) > 0,
		ToolCalls:        toolCalls,
		Images:           finalImages,
		Usage:            usage,
		StopReason:       stopReason,
	}, emitted, nil
}

// Interleave refusals only when the terminal text parts match the SDK
// aggregate exactly. Keep a divergent gateway aggregate authoritative and
// avoid copying the usual answer (without refusals) into another buffer.
func responsesTerminalText(response legacyopenai.CreateResponseResponse) string {
	text := response.GetOutputText()
	var visible strings.Builder
	start, offset := 0, 0
	for _, raw := range response.Output {
		item, _ := raw.(map[string]any)
		if item["type"] != "message" {
			continue
		}
		parts, _ := item["content"].([]any)
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			switch part["type"] {
			case "refusal":
				if value, _ := part["refusal"].(string); value != "" {
					visible.WriteString(text[start:offset])
					visible.WriteString(value)
					start = offset
				}
			case "output_text":
				value, _ := part["text"].(string)
				if !strings.HasPrefix(text[offset:], value) {
					return text
				}
				offset += len(value)
			}
		}
	}
	if visible.Len() == 0 || offset != len(text) {
		return text
	}
	visible.WriteString(text[start:])
	return visible.String()
}

// responsesErrorText formats a Responses error the way kimi-code does
// (openai-responses.ts:228-236): `code: message (param: X)` with placeholders
// for missing fields, so the text never degrades to ": msg" and always keeps
// the code markers the retry/key classifiers match on.
func responsesErrorText(code, message, param string) string {
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	if code == "" {
		code = "unknown"
	}
	if message == "" {
		message = "no message"
	}
	if p := strings.TrimSpace(param); p != "" {
		return fmt.Sprintf("%s: %s (param: %s)", code, message, p)
	}
	return fmt.Sprintf("%s: %s", code, message)
}

// untypedResponsesErrorMessage extracts an error from a Responses stream
// payload that carries no "type" field (some gateways forward their error
// object that way). A nested gateway error embedded as JSON after the literal
// "received error while streaming:" marker is unpacked first so its code
// (numeric codes included) reaches the retry classifiers. Returns "" when the
// payload is not an error shape.
func untypedResponsesErrorMessage(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	if payload.Type != "" || strings.TrimSpace(payload.Message) == "" {
		return ""
	}
	code, message, param := "", payload.Message, ""
	if c, m, p, ok := parseNestedGatewayStreamError(payload.Message); ok {
		code, message, param = c, m, p
	}
	return "OpenAI Responses stream error: " + responsesErrorText(code, message, param)
}

// parseNestedGatewayStreamError unpacks the JSON object some gateways append
// after the literal "received error while streaming:" marker (kimi-code
// openai-responses.ts:270-302). Numeric codes are stringified so markers like
// "429" survive. ok is false when the remainder is not a JSON object carrying
// a message.
func parseNestedGatewayStreamError(message string) (code, msg, param string, ok bool) {
	const marker = "received error while streaming:"
	idx := strings.Index(message, marker)
	if idx < 0 {
		return "", "", "", false
	}
	var nested struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
		Param   string `json:"param"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(message[idx+len(marker):])), &nested); err != nil {
		return "", "", "", false
	}
	if strings.TrimSpace(nested.Message) == "" {
		return "", "", "", false
	}
	switch v := nested.Code.(type) {
	case string:
		code = v
	case float64:
		code = fmt.Sprintf("%v", v)
	}
	return code, nested.Message, nested.Param, true
}

// openAIResponsesPromptCacheKey keeps cache routing session-local without
// exposing the caller-provided session ID to the provider.
func openAIResponsesPromptCacheKey(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(sessionID))
	return fmt.Sprintf("ally:%x", sum[:16])
}

func buildOpenAIResponsesRequest(cfg ConfigState, model string, messages []legacyopenai.ChatCompletionMessage, tools []legacyopenai.Tool, replay *sessionReasoningPayload) legacyopenai.CreateResponseRequest {
	instructions, inputItems := buildOpenAIResponsesInput(messages, replay)
	cacheKey := promptCacheKeyForRequest(cfg, apiFormatOpenAIResponses, model)
	body := legacyopenai.CreateResponseRequest{
		Model: model,
		Input: inputItems,
	}
	if normalizeTokenParam(cfg.TokenParam) != tokenParamOmit {
		body.MaxOutputTokens = clampResponsesMaxOutputTokens(cfg.MaxTokens)
	}
	// Keep the existing implicit-cache wire shape and provider-default retention.
	// The tested ChatGPT subscription model rejects both prompt_cache_options
	// and content-block prompt_cache_breakpoint, despite the public API model
	// documentation. Keep the frozen prefix in instructions; model names alone
	// are not evidence that this route accepts explicit-cache controls.
	// Store and Include stay gated to official endpoints; compatible gateways
	// may reject these fields. Tool selection and parallel calls use defaults.
	if isOfficialOpenAIEndpoint(cfg) {
		body.Store = new(false)
		// Retain the encrypted-reasoning hint for older model/route compatibility.
		// Native reasoning items must still be replayed with store=false.
		body.Include = append(body.Include, legacyopenai.ResponseIncludeReasoningEncryptedContent)
	}
	// Thinking strength for the Responses API (reasoning.effort): the level is
	// resolved against this model's vendor first — DeepSeek accepts low/high/max
	// with its own translations, while a vendor that declares no effort field
	// sends nothing — and "off" arrives as an effort value: "none" where the docs
	// name it (DeepSeek documents "none" as 关闭思考模式), the vendor's lowest level
	// where they say the model cannot stop thinking. The SDK type is string-backed,
	// so the resolved value goes out unchanged. Generated reasoning summaries
	// are optional display output; omit reasoning.summary on every Responses
	// route while preserving effort and native reasoning-item replay.
	reasoningWire := reasoningWireForAdapter(cfg, apiFormatOpenAIResponses, model, cfg.ReasoningEffort)
	if reasoningWire.Effort != "" {
		body.Reasoning = &legacyopenai.ResponseReasoning{Effort: reasoningWire.Effort}
	}
	if strings.TrimSpace(instructions) != "" {
		body.Instructions = instructions
	}
	body.Tools = convertToolsToOpenAIResponses(tools)
	// The session routing key travels to the endpoints that document it
	// (promptCacheKeyForRequest): the official API and 智谱 / Kimi / MiniMax, whose
	// Responses docs each declare prompt_cache_key — 用于集群路由，以提高缓存命中率 /
	// 同会话使用相同取值提升缓存命中率 / Prompt 缓存路由标识. A relay of another vendor
	// has no such field (DeepSeek answers 不支持), and an unknown top-level key can
	// come back as a 400 while omitting it only costs the sticky route; routing a
	// gateway does document travels in its own header instead (sessionAffinityHeaders).
	if cacheKey != "" {
		body.PromptCacheKey = cacheKey
	}
	return body
}

type openAIResponsesSSEStream struct {
	tail          *idleTimeoutReader
	callIDs       *toolcall.CallIDFoundry
	observedUsage *modelUsage
	diagnostic    *perfAttempt
	authorization string // only used to redact error events; never exposed
	requestID     string
	decoder       *responsesSSEDecoder
}

// openAIResponsesMinOutputTokens is the documented floor for max_output_tokens:
// the Responses API rejects smaller values, so a small Max Tokens setting is
// raised instead of failing the request (pi: OPENAI_RESPONSES_MIN_OUTPUT_TOKENS,
// openai-responses.ts Math.max(options.maxTokens, 16)).
const openAIResponsesMinOutputTokens = 16

func clampResponsesMaxOutputTokens(maxTokens int) int {
	if maxTokens < openAIResponsesMinOutputTokens {
		return openAIResponsesMinOutputTokens
	}
	return maxTokens
}

// ensureResponsesReasoningSummaries guarantees the summary key on replayed
// reasoning items. The SDK declares summary as required but tags it omitzero, so
// an item captured without summary text would drop the key entirely — and the
// API only accepts an exact copy of the reasoning item it produced, key
// included. An empty array is a valid replay value
// (openai-go ResponseReasoningItemParam: json:"summary,omitzero" api:"required").
func ensureResponsesReasoningSummaries(body map[string]any) bool {
	input, ok := body["input"].([]any)
	if !ok {
		return false
	}
	changed := false
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok || item["type"] != "reasoning" {
			continue
		}
		if _, exists := item["summary"]; exists {
			continue
		}
		item["summary"] = []any{}
		changed = true
	}
	return changed
}

func newOpenAIResponsesSSEStream(ctx context.Context, cfg ConfigState, body legacyopenai.CreateResponseRequest) (*openAIResponsesSSEStream, error) {
	return newOpenAIResponsesSSEStreamWithClient(ctx, cfg, body, proxyHTTPClient(cfg, true, 0))
}

// Explicit client also permits isolated mock HTTP tests of the OAuth wire path.
func newOpenAIResponsesSSEStreamWithClient(ctx context.Context, cfg ConfigState, body legacyopenai.CreateResponseRequest, client *http.Client) (*openAIResponsesSSEStream, error) {
	normalizeModelAuth(&cfg)
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var requestBody map[string]any
	if err := json.Unmarshal(payload, &requestBody); err != nil {
		return nil, err
	}
	requestBody["stream"] = true
	if cfg.AuthType == authChatGPTOAuth {
		if err := chatGPTResponsesRequest(requestBody); err != nil {
			return nil, err
		}
	}
	// Replayed reasoning items must carry their required summary key; the SDK
	// drops it when it is empty (see ensureResponsesReasoningSummaries).
	ensureResponsesReasoningSummaries(requestBody)
	payload, err = json.Marshal(requestBody)
	if err != nil {
		return nil, err
	}

	// Capture the Retry-After this attempt's response carries: the error returned
	// below is a plain string, so without the capture no outer policy — the
	// multi-key failover or the chat loop's turn retry — can see the wait the
	// provider asked for, and the backoff falls back to the local schedule.
	retryAfterCap := &retryAfterCapture{}
	ctx = context.WithValue(ctx, retryAfterCaptureKey{}, retryAfterCap)

	endpoint := strings.TrimRight(baseURLForAPIFormat(cfg), "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	diagnostic, _ := ctx.Value(perfAttemptKey{}).(*perfAttempt)
	if diagnostic != nil {
		diagnostic.request(cfg, requestBody)
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), diagnostic.trace()))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if apiKey := strings.TrimSpace(cfg.APIKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for key, value := range sessionAffinityHeaders(cfg) {
		req.Header.Set(key, value)
	}
	// 自定义头在适配器内置头之后应用，可覆盖 Authorization / User-Agent。
	applyModelHeaders(req, cfg)

	clientCopy := *client
	client = &clientCopy
	client.Transport = &retryAfterCaptureTransport{base: client.Transport}
	var resp *http.Response
	if cfg.AuthType == authChatGPTOAuth {
		if cfg.chatGPTManager == nil {
			return nil, errors.New("ChatGPT account manager unavailable")
		}
		resp, err = cfg.chatGPTManager.Do(client, cfg.OAuthAccountID, req)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, err
	}
	if diagnostic != nil {
		diagnostic.run.mu.Lock()
		diagnostic.row["request_id"] = resp.Header.Get("x-request-id")
		diagnostic.row["http_status"] = resp.StatusCode
		diagnostic.run.mu.Unlock()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxToolOutput))
		msg := strings.TrimSpace(string(raw))
		// 错误信息必须携带状态码(resp.Status 形如 "429 Too Many Requests"):
		// 重试/切换分类(shouldRetryLLMError 等)基于 "429"/"too many requests"
		// 等关键词做字符串匹配。部分中转返回体只有 "Rate exceeded." 之类的
		// 文案、不含状态码,丢弃状态码会让限流错误绕过所有重试机制直接失败。
		if msg == "" {
			msg = resp.Status
		} else {
			msg = resp.Status + ": " + msg
		}
		var failure error = fmt.Errorf("responses request failed: %s", msg)
		if cfg.AuthType == authChatGPTOAuth {
			failure = chatGPTResponseError(resp, raw)
		}
		failure = &responseHTTPError{inner: failure, status: resp.StatusCode}
		// The provider's own advice rides along as retryAfterError; the message is
		// unchanged, so classification (retryable / not) is unaffected.
		if d := retryAfterCap.get(); d > 0 {
			return nil, &retryAfterError{inner: failure, after: d}
		}
		return nil, failure
	}
	resp.Body = newIdleTimeoutReader(resp.Body, defaultStreamIdleTimeout)
	decoder := newResponsesSSEDecoder(resp)
	if decoder == nil {
		resp.Body.Close()
		return nil, errors.New("responses stream was empty")
	}
	authorization := ""
	if cfg.AuthType == authChatGPTOAuth && resp.Request != nil {
		authorization = resp.Request.Header.Get("Authorization")
	}
	// Seed the IDs actually sent, not the old local IDs. Several different
	// historical IDs can normalize to the same value on the Responses wire.
	callIDs := toolcall.NewCallIDFoundry()
	if items, ok := requestBody["input"].([]any); ok {
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			id, _ := item["call_id"].(string)
			callIDs.Seed(id)
		}
	}
	return &openAIResponsesSSEStream{decoder: decoder, tail: reusableSSETail(resp), authorization: authorization, requestID: resp.Header.Get("x-request-id"), callIDs: callIDs}, nil
}

func responseInputItemParamOfFunctionCallOutput(callID, output string) legacyopenai.ResponseFunctionCallOutput {
	return legacyopenai.ResponseFunctionCallOutput{Type: "function_call_output", CallID: callID, Output: output}
}

func (s *openAIResponsesSSEStream) Next() bool {
	if s == nil || s.decoder == nil {
		return false
	}
	return s.decoder.Next()
}

func (s *openAIResponsesSSEStream) Event() (legacyopenai.ResponseStreamEvent, []byte, error) {
	var event legacyopenai.ResponseStreamEvent
	if s == nil || s.decoder == nil {
		return event, nil, io.EOF
	}
	raw := bytes.TrimSpace(s.decoder.Event().Data)
	if len(raw) == 0 || bytes.Equal(raw, []byte("[DONE]")) {
		return event, raw, nil
	}
	// The SDK common event struct assigns types to fields shared by many
	// variants. Future/ignored variants may use different shapes for those
	// fields; inspect only their discriminator instead of failing the run.
	var header struct {
		Type legacyopenai.ResponseStreamEventType `json:"type"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return event, raw, err
	}
	event.Type = header.Type
	switch header.Type {
	case "response.output_text.delta", "response.reasoning_summary_text.delta",
		"response.reasoning_text.delta", "response.refusal.delta",
		"response.output_item.added", "response.output_item.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.image_generation_call.partial_image",
		"response.completed", "response.failed", "response.incomplete", "error":
		// Decode fields consumed by the adapter below. Untyped gateway errors
		// and all other events are handled directly from their raw payload.
	default:
		return event, raw, nil
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return event, raw, err
	}
	return event, raw, nil
}

func (s *openAIResponsesSSEStream) Err() error {
	if s == nil || s.decoder == nil {
		return nil
	}
	return s.decoder.Err()
}

func (s *openAIResponsesSSEStream) Close() error {
	if s == nil || s.decoder == nil {
		return nil
	}
	return s.decoder.Close()
}

// responsesTurnItemsComplete reports whether every tool call of the turn has
// its captured Responses item id. OpenAI pairs a replayed reasoning item with
// the id of the item that follows it: when a follower id is unknown the pair
// cannot be completed, and replaying the items would risk the documented
// "reasoning item was provided without its required following item"
// rejection — so the whole turn replays without ids, exactly like a fresh
// turn.
func responsesTurnItemsComplete(turn *reasoningTurn, calls []legacyopenai.ToolCall) bool {
	if turn == nil || len(turn.responses) == 0 {
		return false
	}
	seen := make(map[string]bool, len(calls))
	for _, call := range calls {
		id := strings.TrimSpace(turn.responsesItems[responsesCallID(call)])
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// responsesTurnReplay returns the reasoning items to replay on one assistant turn,
// or nil when the turn cannot be replayed at all. The all-or-nothing rule is
// OpenAI's: a replayed reasoning item is paired by id with the item that follows it,
// so a turn with an unknown follower id must replay nothing rather than a dangling
// item (see responsesTurnItemsComplete).
//
// The request builder and the replay diagnostic both ask this one function, so "was
// this turn replayed?" has a single answer instead of two walks that can drift apart.
func responsesTurnReplay(turn *reasoningTurn, calls []legacyopenai.ToolCall) []responsesReasoningItem {
	if !responsesTurnItemsComplete(turn, calls) {
		return nil
	}
	return turn.responses
}

// responsesReplaySkips reports the tool turns of a request whose reasoning will not be
// replayed, one entry per turn: the turn's tool-call ids, whether a captured turn was
// found, and how much reasoning text the history message still carries (that text is
// what a fallback carrier would have to send). Empty means every such turn replays.
//
// It exists to name the one failure that is otherwise invisible from the outside: a
// provider that requires thinking to be handed back refuses the request, and all the
// user sees is a 400 on a request that looks well-formed.
func responsesReplaySkips(messages []legacyopenai.ChatCompletionMessage, replay *sessionReasoningPayload) []string {
	var skips []string
	for i := range messages {
		m := messages[i]
		if m.Role != legacyopenai.ChatMessageRoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		ids := toolCallIDsOf(m.ToolCalls)
		turn := replay.turnForAny(ids)
		if len(responsesTurnReplay(turn, m.ToolCalls)) > 0 {
			continue
		}
		skips = append(skips, fmt.Sprintf("%s(captured=%v,historyText=%d)",
			strings.Join(ids, ","), turn != nil, len(strings.TrimSpace(m.ReasoningContent))))
	}
	return skips
}

// claimWireCallID reserves the wire representation, so distinct raw IDs
// that normalize to the same value (including compound IDs) cannot alias. A
// duplicate suffix can exceed the protocol limit; claim its shortened form too.
func claimWireCallID(foundry *toolcall.CallIDFoundry, raw string, normalize func(string) string) string {
	if strings.TrimSpace(raw) != "" {
		raw = normalize(raw)
	}
	for {
		id, _ := foundry.Claim(raw)
		raw = normalize(id)
		if id == raw {
			return id
		}
	}
}

func responsesCallID(call legacyopenai.ToolCall) string {
	return toolcall.ForResponsesCall(toolcall.Effective(call.ID, call.Function.Name))
}

func buildOpenAIResponsesInput(messages []legacyopenai.ChatCompletionMessage, replay *sessionReasoningPayload) (string, []any) {
	instructions, conversation := splitLeadingSystemMessage(messages)
	input := []any{}
	foundry := toolcall.NewCallIDFoundry()
	// Assign IDs in declaration order, without looking at later turns. Extending
	// history cannot change the cached prefix or detach a result from its call.
	pending := make(map[string][]string)
	assistantOrdinal := 0
	for _, m := range conversation {
		role := strings.TrimSpace(m.Role)
		switch role {
		case legacyopenai.ChatMessageRoleUser, legacyopenai.ChatMessageRoleAssistant:
			clear(pending)
			if role == legacyopenai.ChatMessageRoleAssistant {
				wireIDs := make([]string, len(m.ToolCalls))
				for i, call := range m.ToolCalls {
					raw := strings.TrimSpace(toolcall.Effective(call.ID, call.Function.Name))
					wireIDs[i] = claimWireCallID(foundry, raw, toolcall.ForResponsesCall)
					pending[raw] = append(pending[raw], wireIDs[i])
				}
				native := replay.nativeResponses(assistantOrdinal, m)
				assistantOrdinal++
				if output := responsesOutputForReplay(native, m, wireIDs); len(output) > 0 {
					for _, item := range output {
						input = append(input, item)
					}
					continue
				}
				if len(m.ToolCalls) > 0 {
					if text := messageText(m); text != "" {
						input = append(input, legacyopenai.ResponseInputMessage{Type: "message", Role: "assistant", Content: text})
					}
					// Retain the reasoning and follower IDs together, or
					// replay the calls without IDs as on another endpoint.
					turn := replay.turnForAny(toolCallIDsOf(m.ToolCalls))
					var itemIDs map[string]string
					if items := responsesTurnReplay(turn, m.ToolCalls); len(items) > 0 {
						for _, item := range items {
							input = append(input, responsesReasoningInputItem(item))
						}
						itemIDs = turn.responsesItems
					}
					for i, call := range m.ToolCalls {
						item := responseInputItemParamOfFunctionCall(call, itemIDs)
						item.CallID = wireIDs[i]
						input = append(input, item)
					}
					continue
				}
			}
			if len(m.MultiContent) > 0 {
				content := openAIResponsesContentFromMulti(m)
				if len(content) > 0 {
					input = append(input, legacyopenai.ResponseInputMessage{Type: "message", Role: role, Content: content})
				}
			} else if text := strings.TrimSpace(m.Content); text != "" {
				input = append(input, legacyopenai.ResponseInputMessage{Type: "message", Role: role, Content: text})
			}
		case legacyopenai.ChatMessageRoleTool:
			raw := strings.TrimSpace(m.ToolCallID)
			if raw == "" {
				continue
			}
			id := toolcall.ForResponsesCall(raw)
			if queue := pending[raw]; len(queue) > 0 {
				id = queue[0]
				pending[raw] = queue[1:]
			}
			input = append(input, responseInputItemParamOfFunctionCallOutput(id, m.Content))
		}
	}
	return instructions, input
}

func responseInputItemParamOfFunctionCall(call legacyopenai.ToolCall, toolItemIDs map[string]string) legacyopenai.ResponseOutputItem {
	args := strings.TrimSpace(call.Function.Arguments)
	if args == "" {
		args = "{}"
	}
	callID := responsesCallID(call)
	p := legacyopenai.ResponseOutputItem{Type: "function_call", Arguments: args, CallID: callID, Name: call.Function.Name}
	// A replayed reasoning item is paired with its follower BY ID: sending the
	// reasoning item's id back without the id of the function_call it precedes
	// is rejected ("Item 'rs_…' of type 'reasoning' was provided without its
	// required following item"), which is why pi keeps the fc_* item id for the
	// same model (openai-responses-shared.ts:247-292). The id is only replayed
	// when it came from the current model's last response (model-scoped stash),
	// so a foreign or stale id can never be sent.
	if id := strings.TrimSpace(toolItemIDs[callID]); id != "" && toolcall.IsSafeResponsesItemID(id) {
		p.ID = id
	}
	return p
}

func openAIResponsesContentFromMulti(m legacyopenai.ChatCompletionMessage) []any {
	content := []any{}
	hasMultiText := false
	for _, part := range m.MultiContent {
		if part.Type == legacyopenai.ChatMessagePartTypeText && strings.TrimSpace(part.Text) != "" {
			hasMultiText = true
			break
		}
	}
	if !hasMultiText && strings.TrimSpace(m.Content) != "" {
		content = append(content, legacyopenai.ResponseInputText{Type: "input_text", Text: m.Content})
	}
	for _, part := range m.MultiContent {
		switch part.Type {
		case legacyopenai.ChatMessagePartTypeText:
			if strings.TrimSpace(part.Text) != "" {
				content = append(content, legacyopenai.ResponseInputText{Type: "input_text", Text: part.Text})
			}
		case legacyopenai.ChatMessagePartTypeImageURL:
			if part.ImageURL != nil && validImageDataURL(part.ImageURL.URL) {
				img := legacyopenai.ResponseInputImage{Type: "input_image", Detail: "auto", ImageURL: part.ImageURL.URL}
				content = append(content, img)
			}
		}
	}
	return content
}

func convertToolsToOpenAIResponses(tools []legacyopenai.Tool) []legacyopenai.ResponseTool {
	out := make([]legacyopenai.ResponseTool, 0, len(tools))
	for _, tool := range tools {
		if tool.Function == nil {
			continue
		}
		params := schemautil.Map(tool.Function.Parameters)
		next := legacyopenai.NewResponseFunctionTool(legacyopenai.FunctionDefinition{Name: tool.Function.Name, Parameters: params})
		next.Parameters["strict"] = false
		if strings.TrimSpace(tool.Function.Description) != "" {
			next.Parameters["description"] = tool.Function.Description
		}
		out = append(out, next)
	}
	return out
}

// A relay missing item IDs may compact sparse output indexes in its final
// array. Rebind only if that array repeats the exact same set of calls, once
// each. A call_id alone is not unique on all relays; when in doubt keep the
// original stream bindings. Never reorder the calls already shown to the user.
func responsesTerminalToolIndexes(output []any, calls []legacyopenai.ToolCall, byItemID map[string]int) map[int64]int {
	// The ordinary fully identified stream needs no index repair.
	if len(byItemID) == len(calls) && !slices.ContainsFunc(output, func(raw any) bool {
		item, _ := raw.(map[string]any)
		id, _ := item["id"].(string)
		return item["type"] == "function_call" && strings.TrimSpace(id) == ""
	}) {
		return nil
	}
	slots := make(map[string]int, len(calls))
	for i, call := range calls {
		if _, seen := slots[call.ID]; seen || strings.TrimSpace(call.ID) == "" {
			return nil
		}
		slots[call.ID] = i
	}
	indexes := make(map[int64]int, len(calls))
	seen := make(map[string]bool)
	for i, raw := range output {
		item, _ := raw.(map[string]any)
		itemID, _ := item["id"].(string)
		itemID = strings.TrimSpace(itemID)
		if itemID != "" {
			if seen[itemID] {
				return nil
			}
			seen[itemID] = true
		}
		if item["type"] != "function_call" {
			continue
		}
		id, _ := item["call_id"].(string)
		slot, ok := slots[id]
		if !ok {
			return nil
		}
		// A final item ID can name an unnamed slot, never rename a
		// different one or steal an existing ID from another slot.
		if itemID != "" {
			if known, found := byItemID[itemID]; found {
				if known != slot {
					return nil
				}
			} else if responsesSlotHasItemID(byItemID, slot) {
				return nil
			}
		}
		fn := calls[slot].Function
		args, _ := item["arguments"].(string)
		if item["name"] != fn.Name || strings.TrimSpace(args) != strings.TrimSpace(fn.Arguments) {
			return nil
		}
		delete(slots, id)
		indexes[int64(i)] = slot
	}
	if len(slots) != 0 {
		return nil
	}
	return indexes
}

// ensureResponsesToolCall resolves the tool call a Responses event belongs to. The
// item id is the call's identity — a function_call item is never renamed — and the
// output index is only a locator for the events that carry no item id (an
// arguments delta without item_id). The index must therefore never win over a
// differing item id, which is what the original lookup did: a relay that reuses
// one output_index for two items had the second item merged into the first call,
// and the item table was poisoned with the second id pointing at the first call.
func ensureResponsesToolCall(toolCalls *[]legacyopenai.ToolCall, byOutput map[int64]int, byItemID map[string]int, outputIndex int64, itemID string) int {
	itemID = strings.TrimSpace(itemID)
	if itemID != "" {
		if idx, ok := byItemID[itemID]; ok {
			// Keep an alias for an index this item has not been seen on yet, but
			// never overwrite the newest start binding: an id-less event has to keep
			// resolving to the call that most recently started on that index.
			if _, bound := byOutput[outputIndex]; !bound {
				byOutput[outputIndex] = idx
			}
			return idx
		}
		// An index whose call has no item id yet belongs to this event: the relay
		// opened the call without one and names it now. An index whose call already
		// has an item id is a different item reusing that index.
		if idx, ok := byOutput[outputIndex]; ok && !responsesSlotHasItemID(byItemID, idx) {
			byItemID[itemID] = idx
			return idx
		}
	} else if idx, ok := byOutput[outputIndex]; ok {
		return idx
	}
	idx := len(*toolCalls)
	*toolCalls = append(*toolCalls, legacyopenai.ToolCall{Type: legacyopenai.ToolTypeFunction})
	byOutput[outputIndex] = idx
	if itemID != "" {
		byItemID[itemID] = idx
	}
	return idx
}

// responsesSlotHasItemID reports whether an already resolved call was named by an
// item id. The item table holds one entry per call in the response, so a scan
// keeps the caller from maintaining a third lookup table.
func responsesSlotHasItemID(byItemID map[string]int, slot int) bool {
	for _, mapped := range byItemID {
		if mapped == slot {
			return true
		}
	}
	return false
}

// captureResponsesToolItemID records the item id (fc_…) the model assigned to a
// function call, keyed by the call id its result is replayed with. A replayed
// reasoning item must be paired with the id of the item that follows it, so the
// next request needs this id (see responseInputItemParamOfFunctionCall).
func captureResponsesToolItemID(ids map[string]string, call legacyopenai.ToolCall, item legacyopenai.ResponseOutputItem) {
	if ids == nil || item.ID == "" || item.CallID == "" {
		return
	}
	// Only ids that can be echoed back verbatim are kept
	// (toolcall.IsSafeResponsesItemID), and the key is the same sanitized call id the
	// replay path looks up, so a compound or over-long call id still pairs with
	// its item id.
	if !toolcall.IsSafeResponsesItemID(item.ID) {
		return
	}
	ids[responsesCallID(call)] = item.ID
}

func updateToolCallFromResponsesItem(call *legacyopenai.ToolCall, item legacyopenai.ResponseOutputItem) {
	if item.CallID != "" {
		call.ID = item.CallID
	} else if call.ID == "" {
		call.ID = item.ID
	}
	call.Type = legacyopenai.ToolTypeFunction
	if item.Name != "" {
		call.Function.Name = item.Name
	}
	if args := strings.TrimSpace(item.Arguments); args != "" {
		call.Function.Arguments = args
	}
}

// modelUsageFromResponses maps the Responses usage counters. input_tokens is
// inclusive of the cached and cache-write subsets (pi: openai-responses-shared
// derives input = input_tokens - cached - cache_write), so the uncached share —
// the denominator of the cache hit rate — is derived from input - cached instead
// of being read from cache_write_tokens, which would under-count the miss side
// and inflate the hit rate.
func modelUsageFromResponses(usage *legacyopenai.ResponseUsage) *modelUsage {
	if usage == nil {
		return nil
	}
	var cached, write int
	if usage.InputTokensDetails != nil {
		cached = usage.InputTokensDetails.CachedTokens
		write = usage.InputTokensDetails.CacheWriteTokens
	}
	result := modelUsageFromResponseTokenCounts(int64(usage.InputTokens), int64(usage.OutputTokens), int64(cached), 0, int64(write))
	if result != nil {
		if usage.OutputTokensDetails != nil {
			result.ReasoningTokens = usage.OutputTokensDetails.ReasoningTokens
		}
		result.TotalTokens = usage.TotalTokens
	}
	return result
}

func modelUsageFromResponseTokenCounts(input, output, hit, miss, write int64) *modelUsage {
	if input <= 0 && output <= 0 && hit <= 0 && miss <= 0 {
		return nil
	}
	if input < 0 {
		input = 0
	}
	if output < 0 {
		output = 0
	}
	if hit < 0 {
		hit = 0
	}
	if miss < 0 {
		miss = 0
	}
	if write < 0 {
		write = 0
	}
	if input <= 0 {
		input = hit + miss
	}
	if miss <= 0 && input > hit {
		miss = input - hit
	}
	return &modelUsage{
		PromptTokens:     int(input),
		CompletionTokens: int(output),
		CacheHitTokens:   int(hit),
		CacheMissTokens:  int(miss),
		CacheWriteTokens: int(write),
	}
}

type responsesUsageTokenDetails struct {
	CachedTokens     *int64 `json:"cached_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
}

type responsesUsageWire struct {
	TotalTokens         int64 `json:"total_tokens"`
	OutputTokensDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	InputTokens           int64                       `json:"input_tokens"`
	PromptTokens          int64                       `json:"prompt_tokens"`
	OutputTokens          int64                       `json:"output_tokens"`
	CompletionTokens      int64                       `json:"completion_tokens"`
	InputTokensDetails    *responsesUsageTokenDetails `json:"input_tokens_details"`
	PromptTokensDetails   *responsesUsageTokenDetails `json:"prompt_tokens_details"`
	CachedInputTokens     *int64                      `json:"cached_input_tokens"`
	CacheReadInputTokens  *int64                      `json:"cache_read_input_tokens"`
	CacheWriteInputTokens int64                       `json:"cache_write_input_tokens"`
	PromptCacheHitTokens  *int64                      `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens *int64                      `json:"prompt_cache_miss_tokens"`
	CachedTokens          *int64                      `json:"cached_tokens"`
}

// modelUsageFromResponsesEvent parses usage from a Responses JSON payload:
// either the response.completed event carrying a nested response object, or a
// bare usage object. It intentionally uses small local structs instead of the
// SDK's response union because that union currently loses the nested response
// object during stream-event decoding. The wire struct carries fallback field
// names so OpenAI-Responses-compatible relays (cached/cache_read/prompt_cache_*)
// are all recognized.
func modelUsageFromResponsesEvent(raw []byte) *modelUsage {
	var payload struct {
		Response *struct {
			Usage *responsesUsageWire `json:"usage"`
		} `json:"response"`
		Usage *responsesUsageWire `json:"usage"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	usage := payload.Usage
	if payload.Response != nil && payload.Response.Usage != nil {
		usage = payload.Response.Usage
	}
	if usage == nil {
		return nil
	}
	input := usage.InputTokens
	if input <= 0 {
		input = usage.PromptTokens
	}
	output := usage.OutputTokens
	if output <= 0 {
		output = usage.CompletionTokens
	}
	hit := int64(0)
	if usage.InputTokensDetails != nil {
		hit = responsesUsageCount(usage.InputTokensDetails.CachedTokens)
	}
	if hit <= 0 && usage.PromptTokensDetails != nil {
		hit = responsesUsageCount(usage.PromptTokensDetails.CachedTokens)
	}
	if hit <= 0 {
		for _, candidate := range []*int64{
			usage.CachedInputTokens,
			usage.CacheReadInputTokens,
			usage.PromptCacheHitTokens,
			usage.CachedTokens,
		} {
			if value := responsesUsageCount(candidate); value > 0 {
				hit = value
				break
			}
		}
	}
	// The cache-write counter is recorded as an observation on top of the derived
	// miss (see modelUsage.CacheWriteTokens), read with the same field-name
	// fallbacks as the hit side because compatible relays spell it differently.
	write := int64(0)
	if usage.InputTokensDetails != nil {
		write = usage.InputTokensDetails.CacheWriteTokens
	}
	if write <= 0 && usage.PromptTokensDetails != nil {
		write = usage.PromptTokensDetails.CacheWriteTokens
	}
	if write <= 0 {
		write = usage.CacheWriteInputTokens
	}
	miss := responsesUsageCount(usage.PromptCacheMissTokens)
	if input <= 0 && miss <= 0 {
		if usage.InputTokensDetails != nil {
			miss = usage.InputTokensDetails.CacheWriteTokens
		}
		if miss <= 0 && usage.PromptTokensDetails != nil {
			miss = usage.PromptTokensDetails.CacheWriteTokens
		}
		if miss <= 0 {
			miss = usage.CacheWriteInputTokens
		}
	}
	result := modelUsageFromResponseTokenCounts(input, output, hit, miss, write)
	if result != nil {
		result.TotalTokens = int(usage.TotalTokens)
		if usage.OutputTokensDetails != nil {
			result.ReasoningTokens = int(usage.OutputTokensDetails.ReasoningTokens)
		}
	}
	cacheReported := (usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens != nil) ||
		(usage.PromptTokensDetails != nil && usage.PromptTokensDetails.CachedTokens != nil) ||
		usage.CachedInputTokens != nil || usage.CacheReadInputTokens != nil ||
		usage.PromptCacheHitTokens != nil || usage.PromptCacheMissTokens != nil || usage.CachedTokens != nil
	if result != nil && !cacheReported {
		// Missing telemetry is unknown, not a measured zero hit rate. Keep the
		// input/output totals but omit cache counters from the round statistics.
		result.CacheHitTokens, result.CacheMissTokens = 0, 0
	}
	return result
}

func responsesUsageCount(value *int64) int64 {
	if value != nil {
		return *value
	}
	return 0
}
