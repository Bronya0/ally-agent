// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// microcompact replaces spent tool work with a one-line conclusion. The model
// decides what is spent; the harness only enforces the quota and keeps the
// tool_call/tool_result pairing intact.
//
// Clearing every result of one assistant turn collapses that turn: its
// reasoning, its call arguments and its results all leave the context, and the
// conclusions stay behind as one assistant message. The turn is rewritten in
// place instead of being removed, so the assistant ordinals behind it do not
// shift — the Responses native items are keyed by that ordinal
// (responsesMessageKey), and a shift would silently drop the encrypted
// reasoning of every later turn.
//
// A turn that still has a live tool call cannot collapse: Anthropic requires
// the thinking blocks of a tool turn to be replayed verbatim with their
// signature, and the ledger entry is matched by the turn's call ids. Those
// results are cleared one by one and the turn keeps its reasoning and its
// arguments.
const (
	microcompactName = "micro_compact"
	// microcompactLegacyName is the spelling this tool shipped under first.
	// Histories written before the rename still carry it, and a model that
	// copies a name out of its own history keeps sending it, so every place
	// that recognises the tool accepts both.
	microcompactLegacyName   = "microcompact"
	microcompactMarkerPrefix = "[trimmed: "
	microcompactMarkerSuffix = "]"
	// microcompactTurnMarker opens the conclusion block a collapsed turn leaves
	// behind. It is the only way to tell a collapsed turn from an ordinary
	// assistant message, which is what the quota counter reads.
	microcompactTurnMarker = "[trimmed tool calls]"
	// microcompactQuota is the one rhythm of this tool, and it paces two things
	// at once: how many tool results must have been produced since the last
	// clear before another clear is allowed, and how many model requests pass
	// between two hints. Both are deliberately the same number — a hint that
	// arrives faster than the quota can be met only names ids the model has not
	// read yet. The count comes from the history, so nothing has to be persisted
	// and a restarted session keeps the same rule.
	microcompactQuota = 20
	// microcompactMaxTrims bounds one call: a batch larger than this is a sign
	// the model is guessing ids rather than reading them.
	microcompactMaxTrims = 32
	// microcompactNoticeLimit is how many results the hint names. The model has
	// to be able to copy ids without scanning the history, and a longer list
	// only invites it to clear what it has not read.
	microcompactNoticeLimit = 20
)

type microcompactTrim struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type microcompactArgs struct {
	Trims []microcompactTrim `json:"trims"`
}

// isMicrocompactTool reports whether a call name is this tool under either
// spelling. Dispatch, batch policy and the apply pass all go through it: a call
// that runs but is not recognised by the apply pass would keep its
// "queued; nothing was cleared" result forever.
func isMicrocompactTool(name string) bool {
	n := normalizeToolName(name)
	return n == microcompactName || n == microcompactLegacyName
}

// isTrimmedResult reports whether a tool message already carries a reason.
func isTrimmedResult(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleTool && strings.HasPrefix(m.Content, microcompactMarkerPrefix)
}

// isCollapsedTurn reports whether an assistant message is the conclusion block
// left behind by a turn whose tool calls were all cleared.
func isCollapsedTurn(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleAssistant && len(m.ToolCalls) == 0 && strings.Contains(m.Content, microcompactTurnMarker)
}

// trimmedReasonOf returns the conclusion an already cleared result carries.
func trimmedReasonOf(content string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(content, microcompactMarkerPrefix), microcompactMarkerSuffix))
}

// microcompactOneLine keeps a conclusion on one line so the block stays a list
// the model can scan; a reason is free text and may contain newlines.
func microcompactOneLine(reason string) string {
	return strings.Join(strings.Fields(reason), " ")
}

// microcompactCost is what one message costs the request, including the call
// arguments and the reasoning text that estimateMessageBodyTokens deliberately
// leaves out: collapsing a turn frees exactly those, and a receipt counting
// only result bodies would report a fraction of what was removed.
func microcompactCost(m openai.ChatCompletionMessage) int {
	total := estimateMessageBodyTokens(m) + estimateTokensFromText(m.ReasoningContent)
	for _, call := range m.ToolCalls {
		total += estimateTokensFromText(call.Function.Name) + estimateTokensFromText(call.Function.Arguments)
	}
	return total
}

// toolResultContentForModel merges the call's id into the result text the model
// sees. The provider pairs the message by that id, but the id otherwise never
// reaches the model's context, leaving microcompact nothing to name a result by.
// The id rides the result's own // tool | k=v header line, so every result keeps
// one shape whether or not it carries an id, and no extra line is spent.
func toolResultContentForModel(content, callID string) string {
	if callID == "" {
		return content
	}
	field := " | tool_call_id=" + callID
	switch {
	case content == "":
		return "// tool_call_id=" + callID
	case !strings.HasPrefix(content, "// "):
		return "// tool_call_id=" + callID + "\n\n" + content
	}
	if i := strings.IndexByte(content, '\n'); i >= 0 {
		return content[:i] + field + content[i:]
	}
	return content + field
}

// microcompactReceipt is the line this call writes over its own queued result.
// It keeps the // tool | k=v shape of every other result, so the card header and
// the model read one format instead of a bare sentence.
func microcompactReceipt(callID, fields string) string {
	line := "// " + microcompactName + " | " + fields
	if callID != "" {
		line += " | tool_call_id=" + callID
	}
	return line
}

// microcompactCountSinceLastTrim counts tool results produced after the last
// cleared one. A collapsed turn is a clear point too: its results are gone, so
// the counter has to restart behind it.
func microcompactCountSinceLastTrim(messages []openai.ChatCompletionMessage) int {
	last := -1
	for i := range messages {
		if isTrimmedResult(messages[i]) || isCollapsedTurn(messages[i]) {
			last = i
		}
	}
	n := 0
	for i := last + 1; i < len(messages); i++ {
		if messages[i].Role == openai.ChatMessageRoleTool && !isTrimmedResult(messages[i]) {
			n++
		}
	}
	return n
}

// microcompactAvailable reports whether the quota allows another clear now.
func microcompactAvailable(messages []openai.ChatCompletionMessage) bool {
	return microcompactCountSinceLastTrim(messages) >= microcompactQuota
}

// toolsContainBuiltin reports whether the frozen list the run sends still
// carries name. A disabled builtin is filtered out of that list, and the hint
// must not advertise a tool the model cannot call.
func toolsContainBuiltin(tools []openai.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Function != nil && normalizeToolName(tool.Function.Name) == name {
			return true
		}
	}
	return false
}

// microcompactCandidate is one clearable result the hint can name.
type microcompactCandidate struct {
	id     string
	tool   string
	tokens int
}

// microcompactCandidates returns the largest clearable results, biggest first.
// A model that has to scan the whole history for ids does not act; a short list
// it can copy from does.
func microcompactCandidates(messages []openai.ChatCompletionMessage, limit int) []microcompactCandidate {
	names := map[string]string{}
	for _, m := range messages {
		if m.Role != openai.ChatMessageRoleAssistant {
			continue
		}
		for _, call := range m.ToolCalls {
			if id := strings.TrimSpace(call.ID); id != "" {
				names[id] = normalizeToolName(call.Function.Name)
			}
		}
	}
	var out []microcompactCandidate
	for _, m := range messages {
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || isTrimmedResult(m) {
			continue
		}
		out = append(out, microcompactCandidate{id: m.ToolCallID, tool: names[m.ToolCallID], tokens: microcompactCost(m)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].tokens > out[j].tokens })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// microcompactNoticeDue fires every microcompactQuota-th step, plus the first
// step of a new question, which is when the previous task's tool work is most
// likely spent. The hint stays out of the history the way a run status does
// not: a stale one would have the model clear what it cannot.
func microcompactNoticeDue(step int) bool { return step == 0 || step%microcompactQuota == 0 }

// microcompactNotice is the request-time hint: it names the results worth
// clearing and states that clearing costs no extra round, because the call can
// ride along in a batch the model was going to issue anyway. It returns "" while
// a clear is not allowed or the tool is missing from the run's frozen list, so
// the caller appends nothing.
//
// The hint is tail-appended to the request only. A clear is actionable exactly
// while the quota holds, so persisting it would leave stale copies behind and
// spend tokens on every later request for nothing.
func microcompactNotice(messages []openai.ChatCompletionMessage, tools []openai.Tool) string {
	if !toolsContainBuiltin(tools, microcompactName) || !microcompactAvailable(messages) {
		return ""
	}
	var b strings.Builder
	b.WriteString(turnNoticeMarker(microcompactName) + "available\n")
	b.WriteString("Call " + microcompactName + " in the same batch as your next tool calls — no extra round. Clearing a whole turn also drops its reasoning and arguments. Cleared results are gone; re-run the tool if you need them.\n")
	b.WriteString("Clearable now, biggest first:\n")
	for _, c := range microcompactCandidates(messages, microcompactNoticeLimit) {
		fmt.Fprintf(&b, "- %s %s ~%d\n", c.id, c.tool, c.tokens)
	}
	return b.String()
}

// execMicrocompact only validates the request shape. The history it has to edit
// is the run's live message slice, which the executor cannot see; the run loop
// applies the queued trims right after the batch's results are appended and
// rewrites this call's result with the real receipt.
func execMicrocompact(a *App, call toolCall) (any, []string, error) {
	var req microcompactArgs
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if len(req.Trims) == 0 {
		return nil, warnings, codedToolError("E_MICROCOMPACT_EMPTY", fmt.Errorf("trims is empty; pass at least one tool_call_id to clear"))
	}
	if len(req.Trims) > microcompactMaxTrims {
		return nil, warnings, codedToolError("E_MICROCOMPACT_TOO_MANY", fmt.Errorf("%d trims exceeds the %d limit", len(req.Trims), microcompactMaxTrims))
	}
	seen := make(map[string]bool, len(req.Trims))
	for _, trim := range req.Trims {
		id := strings.TrimSpace(trim.ID)
		if id == "" {
			return nil, warnings, codedToolError("E_MICROCOMPACT_BAD_ID", fmt.Errorf("a trim carries an empty id"))
		}
		if strings.TrimSpace(trim.Reason) == "" {
			return nil, warnings, codedToolError("E_MICROCOMPACT_REASON", fmt.Errorf("reason is empty for %s; write the conclusion that replaces the result", id))
		}
		if seen[id] {
			return nil, warnings, codedToolError("E_MICROCOMPACT_DUPLICATE", fmt.Errorf("%s appears twice in one call", id))
		}
		seen[id] = true
	}
	return map[string]any{"status": "queued", "count": len(req.Trims)}, warnings, nil
}

// microcompactApplyResult reports what one applied call did: the receipt text
// written into its own result, the trims the frontend has to fold, how many
// turns collapsed, and the call ids whose reasoning ledger turns no longer have
// a message to attach to.
type microcompactApplyResult struct {
	receipt  string
	trimmed  []microcompactTrim
	collapse int
	dropped  []string
}

// applyMicrocompact replaces the requested tool results in the live message
// slice and rewrites the microcompact call's own result with what happened.
// Every check runs before the first write: a rejected call leaves the history
// byte-identical.
func (a *App) applyMicrocompact(messages []openai.ChatCompletionMessage, calls []openai.ToolCall) (out []openai.ChatCompletionMessage, applied microcompactApplyResult) {
	myCallID := ""
	var trims []microcompactTrim
	for _, c := range calls {
		if !isMicrocompactTool(c.Function.Name) {
			continue
		}
		myCallID = c.ID
		var args microcompactArgs
		if err := json.Unmarshal([]byte(c.Function.Arguments), &args); err == nil {
			trims = args.Trims
		}
	}
	if myCallID == "" {
		return messages, applied
	}

	writeReceipt := func(list []openai.ChatCompletionMessage, text string) {
		for i := range list {
			if list[i].Role == openai.ChatMessageRoleTool && list[i].ToolCallID == myCallID {
				list[i].Content = text
			}
		}
	}
	receipt := func(text string) ([]openai.ChatCompletionMessage, microcompactApplyResult) {
		applied.receipt = text
		writeReceipt(messages, text)
		return messages, applied
	}

	if len(trims) == 0 {
		return receipt(microcompactReceipt(myCallID, `cleared=0 | note="nothing to clear"`))
	}
	if since := microcompactCountSinceLastTrim(messages); since < microcompactQuota {
		return receipt(microcompactReceipt(myCallID, fmt.Sprintf(
			`cleared=0 | note="nothing cleared: %d of %d results since the last clear, %d more needed"`,
			since, microcompactQuota, microcompactQuota-since)))
	}

	// Index both clearable results and the ones a previous call already cleared,
	// so re-sending a cleared id is a no-op instead of an error.
	clearable := make(map[string]int, len(messages))
	already := make(map[string]string, len(messages))
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || m.ToolCallID == myCallID {
			continue
		}
		if isTrimmedResult(m) {
			already[m.ToolCallID] = trimmedReasonOf(m.Content)
			continue
		}
		clearable[m.ToolCallID] = i
	}
	var missing []string
	for _, trim := range trims {
		id := strings.TrimSpace(trim.ID)
		if _, ok := clearable[id]; ok {
			continue
		}
		if _, ok := already[id]; ok {
			continue
		}
		if len(missing) < 3 {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return receipt(microcompactReceipt(myCallID, "cleared=0 | note="+strconv.Quote(
			"nothing cleared: no result matches "+strings.Join(missing, ", ")+"; use the tool_call_id on the result's first line")))
	}

	requested := make(map[string]string, len(trims))
	for _, trim := range trims {
		requested[strings.TrimSpace(trim.ID)] = strings.TrimSpace(trim.Reason)
	}

	// Plan first, write second. A turn collapses only when every call it
	// declared is spent — cleared now or cleared earlier — and at least one of
	// them is cleared now: collapsing a turn nobody asked about would rewrite
	// history beyond the request.
	collapse := make(map[int][]string)
	collapseIDs := make(map[int][]string)
	covered := make(map[string]bool, len(trims))
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		// A multimodal assistant message keeps its parts: rewriting Content
		// would drop the image blocks it carries.
		if m.FunctionCall != nil || len(m.MultiContent) > 0 {
			continue
		}
		lines := make([]string, 0, len(m.ToolCalls))
		ids := make([]string, 0, len(m.ToolCalls))
		spent := true
		touched := false
		// The turn's results have to sit right behind it: dropping them is what
		// keeps the pairing valid once the calls are gone. A result anywhere else
		// would be left as an orphan the provider rejects.
		behind := make(map[string]bool, len(m.ToolCalls))
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			behind[messages[j].ToolCallID] = true
		}
		for _, call := range m.ToolCalls {
			id := strings.TrimSpace(call.ID)
			if id == "" || id == myCallID || !behind[id] {
				spent = false
				break
			}
			reason, asked := requested[id]
			if asked {
				if _, now := clearable[id]; now {
					touched = true
				}
			} else {
				reason, asked = already[id]
			}
			if !asked {
				spent = false
				break
			}
			lines = append(lines, "- "+normalizeToolName(call.Function.Name)+": "+microcompactOneLine(reason))
			ids = append(ids, id)
		}
		if !spent || !touched {
			continue
		}
		collapse[i] = lines
		collapseIDs[i] = ids
		for _, id := range ids {
			covered[id] = true
		}
	}

	// The results of a collapsed turn are the tool messages directly behind it.
	drop := make(map[int]bool)
	for i := range collapse {
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			drop[j] = true
		}
	}

	cleared := 0
	skipped := 0
	freed := 0
	for i, lines := range collapse {
		before := microcompactCost(messages[i])
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			before += microcompactCost(messages[j])
		}
		block := microcompactTurnMarker + "\n" + strings.Join(lines, "\n")
		if text := strings.TrimSpace(messages[i].Content); text != "" {
			block = text + "\n\n" + block
		}
		messages[i].Content = block
		messages[i].ToolCalls = nil
		messages[i].ReasoningContent = ""
		if after := microcompactCost(messages[i]); before > after {
			freed += before - after
		}
		applied.collapse++
		applied.dropped = append(applied.dropped, collapseIDs[i]...)
	}

	for _, trim := range trims {
		id := strings.TrimSpace(trim.ID)
		reason := requested[id]
		if covered[id] {
			cleared++
			applied.trimmed = append(applied.trimmed, microcompactTrim{ID: id, Reason: reason})
			continue
		}
		idx, ok := clearable[id]
		if !ok {
			skipped++
			continue
		}
		before := microcompactCost(messages[idx])
		messages[idx].Content = microcompactMarkerPrefix + reason + microcompactMarkerSuffix
		if after := microcompactCost(messages[idx]); before > after {
			freed += before - after
		}
		applied.trimmed = append(applied.trimmed, microcompactTrim{ID: id, Reason: reason})
		cleared++
	}

	out = make([]openai.ChatCompletionMessage, 0, len(messages))
	for i, m := range messages {
		if drop[i] {
			continue
		}
		out = append(out, m)
	}

	total := 0
	for i := range out {
		total += microcompactCost(out[i])
	}
	fields := fmt.Sprintf("cleared=%d | turns=%d | freed=%d | context=%d", cleared, applied.collapse, freed, total)
	if skipped > 0 {
		fields += fmt.Sprintf(" | already=%d", skipped)
	}
	applied.receipt = microcompactReceipt(myCallID, fields)
	writeReceipt(out, applied.receipt)
	return out, applied
}
