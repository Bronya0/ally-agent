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
	"unicode/utf8"

	toolshared "ally-dev/internal/tools/shared"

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
	// microcompactTurnMarker opens the conclusion block a collapsed turn leaves behind.
	microcompactTurnMarker = "[trimmed tool calls]"
	// microcompactQuota is the shared tool-result threshold for both cleanup
	// and its per-request reminder.
	microcompactQuota = 40
	// microcompactMaxTrims bounds one call: a batch larger than this is a sign
	// the model is guessing ids rather than reading them. The tool schema reads
	// the same value.
	microcompactMaxTrims = toolshared.MicrocompactMaxTrims
	// microcompactMaxReason bounds one conclusion. A longer reason is cut rather
	// than dropped: refusing the entry would waste the clear the model just paid a
	// call for, and the head of a summary is the part worth keeping.
	microcompactMaxReason = 300
	// microcompactNoticeLimit is how many results the hint names. A turn that
	// can fold is listed whole or not at all, so the biggest one may overrun
	// this; the limit then only bounds the rows that stand alone.
	microcompactNoticeLimit = 20
	// microcompactPurposeLimit bounds the purpose the hint repeats. The schemas
	// already ask for under 30 characters; this only stops a call that ignored
	// that from stretching the line.
	microcompactPurposeLimit = 40
	// microcompactIDField is the field that carries the short id a result is
	// addressed by. It is always the last field of the header line, so reading
	// it back never has to guess where a quoted value ends.
	microcompactIDField = "id="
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

// trimmedReasonOf returns the conclusion an already cleared result carries.
func trimmedReasonOf(content string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(content, microcompactMarkerPrefix), microcompactMarkerSuffix))
}

// microcompactOneLine keeps a conclusion on one line so the block stays a list
// the model can scan; a reason is free text and may contain newlines.
func microcompactOneLine(reason string) string {
	return strings.Join(strings.Fields(reason), " ")
}

// microcompactClip keeps one line inside its limit and marks the cut with a
// single ellipsis, so a hint line and a stored conclusion read the same way.
// Cutting beats refusing: an over-long conclusion used to cost the entry its
// clear and the model a whole call, while the head of a summary is the part
// that carries the answer.
func microcompactClip(text string, limit int) (string, bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:limit-1])) + "…", true
}

// microcompactSizeText renders a token count the way a person reads one: exact
// below a thousand, one decimal K or M above. A long session is mostly small
// results, and rounding every one of them to 0.0K would erase the ranking the
// hint is built on. A value that would round to 1000.0K is shown as M instead
// of spilling into a fourth digit.
func microcompactSizeText(tokens int) string {
	if tokens < 1000 {
		return strconv.Itoa(tokens)
	}
	k := float64(tokens) / 1000
	if k >= 999.95 {
		return fmt.Sprintf("%.1fM", k/1000)
	}
	return fmt.Sprintf("%.1fK", k)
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

// ── 短 id ────────────────────────────────────────────────────

// A result is addressed by a short id rather than by the provider's
// tool_call_id: that id never reaches the model's context any other way, and
// copying a 29-character random string is where a clear goes wrong. The short id
// is the tool's first letter plus a base-36 ordinal, so it stays readable
// ("r1", "c2", "e3") and the ordinal keeps it unique across the history.
//
// The ordinal is derived from the history instead of a persisted counter:
// max+1 is always above every id the model can still see, and an id that left
// the history (collapse, auto-compaction) may be handed out again without
// ambiguity, because nothing that survives can still be addressed by it.

// microcompactIDPrefix is the leading letter of a short id: the first letter of
// the tool name, or "x" when the name has none.
func microcompactIDPrefix(name string) string {
	for _, r := range normalizeToolName(name) {
		switch {
		case r >= 'a' && r <= 'z':
			return string(r)
		case r >= 'A' && r <= 'Z':
			return strings.ToLower(string(r))
		}
	}
	return "x"
}

// microcompactMintID builds the short id for one result.
func microcompactMintID(name string, ordinal int) string {
	return microcompactIDPrefix(name) + strconv.FormatInt(int64(ordinal), 36)
}

// microcompactIDOrdinal reads the ordinal back out of a short id this build
// minted. A legacy provider id fails the parse and is ignored, so old
// histories never push the counter into a long one.
func microcompactIDOrdinal(id string) (int, bool) {
	if len(id) < 2 {
		return 0, false
	}
	switch c := id[0]; {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
	default:
		return 0, false
	}
	n, err := strconv.ParseInt(id[1:], 36, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int(n), true
}

// microcompactNextOrdinal continues past the short ids still in history.
func microcompactNextOrdinal(messages []openai.ChatCompletionMessage) int {
	highest := 0
	for _, m := range messages {
		if m.Role != openai.ChatMessageRoleTool {
			continue
		}
		if n, ok := microcompactIDOrdinal(microcompactShortID(m.Content)); ok && n > highest {
			highest = n
		}
	}
	return highest + 1
}

// microcompactIDCharsetOK keeps a quoted header value that happens to end in
// "id=…" from being read as an address. Minted ids are always [A-Za-z0-9_-]; a
// stray quote or space is not.
func microcompactIDCharsetOK(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// microcompactHeaderField reads one field off a result's header line. Only the
// header line is inspected and only its last field is accepted, because that is
// where both id fields are written — a body that mentions "id=t3" is a log line,
// not an address.
func microcompactHeaderField(content, key string) (string, bool) {
	line := content
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	if !strings.HasPrefix(line, "// ") {
		return "", false
	}
	fields := strings.Split(strings.TrimPrefix(line, "// "), " | ")
	return strings.CutPrefix(strings.TrimSpace(fields[len(fields)-1]), key)
}

// microcompactShortID returns the short id this result carries, or "".
func microcompactShortID(content string) string {
	id, ok := microcompactHeaderField(content, microcompactIDField)
	if !ok || !microcompactIDCharsetOK(id) {
		return ""
	}
	return id
}

// microcompactAddresses maps displayed ids to their protocol call ids. An
// empty value marks an ambiguous address.
func microcompactResultUses(messages []openai.ChatCompletionMessage) map[string]int {
	uses := make(map[string]int)
	for _, m := range messages {
		if m.Role == openai.ChatMessageRoleTool && m.ToolCallID != "" {
			uses[m.ToolCallID]++
		}
	}
	return uses
}

func microcompactAddresses(messages []openai.ChatCompletionMessage, uses map[string]int) map[string]string {
	addresses := make(map[string]string)
	for _, m := range messages {
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" {
			continue
		}
		id := microcompactShortID(m.Content)
		if id == "" {
			continue
		}
		if existing, ok := addresses[id]; uses[m.ToolCallID] > 1 || (ok && existing != m.ToolCallID) {
			addresses[id] = ""
		} else {
			addresses[id] = m.ToolCallID
		}
	}
	return addresses
}

// toolResultContentForModel merges the id the model addresses this result by
// into the result text. The provider pairs the message by its own
// tool_call_id, but that id never reaches the model's context, leaving
// microcompact nothing to name a result by. The short id rides the result's own
// // tool | k=v header line, so every result keeps one shape whether or not it
// carries an id, and no extra line is spent.
func toolResultContentForModel(content, id string) string {
	if id == "" {
		return content
	}
	field := " | " + microcompactIDField + id
	switch {
	case content == "":
		return "// " + microcompactIDField + id
	case !strings.HasPrefix(content, "// "):
		return "// " + microcompactIDField + id + "\n\n" + content
	}
	if i := strings.IndexByte(content, '\n'); i >= 0 {
		return content[:i] + field + content[i:]
	}
	return content + field
}

// The receipt records the operation at the batch that performed the clear,
// regardless of where the cleared results were in history.
const microcompactReceiptPrefix = "// " + microcompactName + " | cleared="

func microcompactReceipt(fields string) string {
	return "// " + microcompactName + " | " + fields
}

func isSuccessfulMicrocompactReceipt(content string) bool {
	fields, ok := strings.CutPrefix(content, microcompactReceiptPrefix)
	if !ok {
		return false
	}
	number, _, _ := strings.Cut(fields, " | ")
	cleared, err := strconv.Atoi(number)
	return err == nil && cleared > 0
}

func countsForMicrocompactQuota(content string) bool {
	return !strings.HasPrefix(content, microcompactReceiptPrefix) && microcompactShortID(content) != ""
}

// Count back to the latest successful clear or the result present when we
// last offered cleanup. Results from the batch that cleared history precede
// the operation even if they follow its receipt in provider call order.
func microcompactRecentResults(messages []openai.ChatCompletionMessage, noticeAfter string) (count int, newest string) {
	batchCount := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleTool {
			batchCount = 0
			if entries, ok := decodeFastCompactHistory(m); ok {
				for j := len(entries) - 1; j >= 0; j-- {
					e := entries[j]
					if e.CleanupReset || (e.CleanupResult && noticeAfter != "" && e.ToolCallID == noticeAfter) {
						return count, newest
					}
					if e.CleanupResult {
						count++
						if newest == "" {
							newest = e.ToolCallID
						}
					}
				}
			}
			continue
		}
		if isSuccessfulMicrocompactReceipt(m.Content) {
			return count - batchCount, newest
		}
		if !countsForMicrocompactQuota(m.Content) {
			continue
		}
		if noticeAfter != "" && m.ToolCallID == noticeAfter {
			break
		}
		if newest == "" {
			newest = m.ToolCallID
		}
		count++
		batchCount++
	}
	return count, newest
}

func isMicrocompactCandidate(m openai.ChatCompletionMessage) bool {
	if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || !countsForMicrocompactQuota(m.Content) {
		return false
	}
	// A disk placeholder exposes an ID but carries no original output to clear.
	return !strings.HasPrefix(m.Content, "// id=") || !strings.HasSuffix(m.Content, "\n\n"+toolResultPlaceholder)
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

// microcompactCandidate is one clearable result the hint can name. callID ties it
// back to its turn; turn is the 1-based foldable group it is listed under, and 0
// when its turn cannot fold and the row stands alone.
type microcompactCandidate struct {
	id      string
	callID  string
	tool    string
	purpose string
	tokens  int
	turn    int
}

// microcompactTurnGroup is one turn's clearable rows. foldable says whether
// naming every row of it in a single call actually collapses the turn — the hint
// may only promise a fold applyMicrocompact will perform.
type microcompactTurnGroup struct {
	rows     []microcompactCandidate
	total    int
	foldable bool
}

// microcompactCallPurpose is the purpose the model wrote in the call that
// produced a result. Every tool schema asks for it in the user's language, so it
// says what the call was for far better than the tool name alone; a call that
// carries none (an older history, an MCP server's own field) simply has no
// purpose to repeat.
func microcompactCallPurpose(arguments string) string {
	if !strings.Contains(arguments, "purpose") {
		return ""
	}
	// Only the one field is decoded: the rest of the arguments can be a whole
	// file's worth of text, and the hint never shows them.
	var args struct {
		Purpose string `json:"purpose"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	purpose, _ := microcompactClip(microcompactOneLine(strings.TrimSpace(args.Purpose)), microcompactPurposeLimit)
	return purpose
}

// microcompactCandidates returns the largest clearable results, biggest turn
// first. A model that has to scan the whole history for ids does not act; a
// short list it can copy from does.
//
// The size is what clearing the result actually frees, not what its own body
// weighs. Collapsing a turn also drops that turn's reasoning and call
// arguments, so a 50-token result behind an 8000-token thinking block has to
// rank by the block — otherwise the most profitable clear in the history never
// reaches the list, and the model can never ask for it. The turn's overhead is
// split across the results of that turn still clearable, so one turn is not
// counted once per result.
//
// A turn is listed as one foldable group only when naming every row of it in a
// single call really collapses it; otherwise its rows are listed alone and no
// fold is promised, because a hint that promises a fold applyMicrocompact will
// not perform costs the model a call and teaches it to distrust the list.
//
// It also returns how many results were clearable before the limit, so a hint
// that lists a subset can say how large the remainder is instead of reading
// like the whole set.
func microcompactCandidates(messages []openai.ChatCompletionMessage, limit int) ([]microcompactCandidate, int) {
	names := map[string]string{}
	callArgs := map[string]string{}
	uses := microcompactResultUses(messages)
	addresses := microcompactAddresses(messages, uses)
	// Results an earlier call already cleared. Naming the rest of their turn
	// still folds it, which is exactly what applyMicrocompact's `already` map
	// allows, so they do not make a turn unfoldable.
	already := map[string]bool{}
	for i := range messages {
		m := messages[i]
		if m.Role == openai.ChatMessageRoleTool && uses[m.ToolCallID] == 1 && isTrimmedResult(m) {
			already[m.ToolCallID] = true
		}
		if m.Role != openai.ChatMessageRoleAssistant {
			continue
		}
		for _, call := range m.ToolCalls {
			if id := strings.TrimSpace(call.ID); id != "" {
				names[id] = normalizeToolName(call.Function.Name)
				callArgs[id] = call.Function.Arguments
			}
		}
	}

	groups := make([]microcompactTurnGroup, 0, 8)
	clearable := 0
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleAssistant {
			continue
		}
		var group microcompactTurnGroup
		behind := map[string]bool{}
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			result := messages[j]
			if result.ToolCallID == "" {
				continue
			}
			behind[result.ToolCallID] = true
			if !isMicrocompactCandidate(result) {
				continue
			}
			id := microcompactShortID(result.Content)
			if addresses[id] != result.ToolCallID {
				continue
			}
			group.rows = append(group.rows, microcompactCandidate{
				id:     id,
				callID: result.ToolCallID,
				tool:   names[result.ToolCallID],
				tokens: microcompactCost(result),
			})
		}
		if len(group.rows) == 0 {
			continue
		}
		clearable += len(group.rows)
		group.foldable = microcompactTurnFolds(m, behind, already, group.rows)
		if group.foldable {
			overhead := estimateTokensFromText(m.ReasoningContent)
			for _, call := range m.ToolCalls {
				overhead += estimateTokensFromText(call.Function.Name) + estimateTokensFromText(call.Function.Arguments)
			}
			if share := overhead / len(group.rows); share > 0 {
				for k := range group.rows {
					group.rows[k].tokens += share
				}
			}
		}
		for _, row := range group.rows {
			group.total += row.tokens
		}
		sort.SliceStable(group.rows, func(a, b int) bool { return group.rows[a].tokens > group.rows[b].tokens })
		groups = append(groups, group)
	}

	sort.SliceStable(groups, func(i, j int) bool { return groups[i].total > groups[j].total })
	out := make([]microcompactCandidate, 0, limit)
	turn := 0
	// Foldable turns first: they are the only rows that pay for a turn's
	// reasoning, and a large unfoldable group must not crowd them out of the
	// list. A turn folds only when every row it still has is named in one call,
	// so it is listed whole or not at all — a list that stops in the middle of a
	// turn offers rows that pay nothing while hiding the rest. The biggest turn
	// is always listed: skipping it because it alone overruns the limit would
	// hide the most profitable clear in the history.
	for _, group := range groups {
		if !group.foldable {
			continue
		}
		if len(out) > 0 && len(out)+len(group.rows) > limit {
			continue
		}
		turn++
		for _, row := range group.rows {
			row.turn = turn
			out = append(out, row)
		}
	}
	// Single rows carry no fold to protect, so they simply fill what is left,
	// biggest first.
	for _, group := range groups {
		if group.foldable {
			continue
		}
		for _, row := range group.rows {
			if len(out) >= limit {
				break
			}
			out = append(out, row)
		}
	}
	// Only the results that made the list need their purpose read: decoding the
	// arguments of every call in the history would parse text nobody looks at,
	// and a long session has hundreds of them.
	for i := range out {
		out[i].purpose = microcompactCallPurpose(callArgs[out[i].callID])
	}
	return out, clearable
}

// microcompactTurnFolds reports whether naming every listed row of this turn in
// one call would actually collapse it. It mirrors the plan pass in
// applyMicrocompact: a multimodal or legacy function-call message keeps its
// parts, a call whose result is not directly behind it would be left an orphan,
// and every call the turn declared has to end up spent — named now, or cleared
// by an earlier call. A batch larger than microcompactMaxTrims cannot be sent
// at all, so such a turn is never advertised as foldable.
func microcompactTurnFolds(m openai.ChatCompletionMessage, behind, already map[string]bool, rows []microcompactCandidate) bool {
	if len(m.ToolCalls) == 0 || m.FunctionCall != nil || len(m.MultiContent) > 0 {
		return false
	}
	if len(rows) > microcompactMaxTrims {
		return false
	}
	named := make(map[string]bool, len(rows))
	for _, row := range rows {
		named[row.callID] = true
	}
	for _, call := range m.ToolCalls {
		id := strings.TrimSpace(call.ID)
		if id == "" || !behind[id] {
			return false
		}
		if !named[id] && !already[id] {
			return false
		}
	}
	return true
}

// microcompactNotice prepares a transient reminder. Its checkpoint is committed
// only after a model response succeeds, so rejected requests cannot consume it.
func (a *App) microcompactNotice(sessionID string, messages []openai.ChatCompletionMessage, tools []openai.Tool) (string, string) {
	if !toolsContainBuiltin(tools, microcompactName) {
		return "", ""
	}
	a.mu.Lock()
	state := a.historyCacheStateLocked(sessionID)
	noticeAfter := state.microcompactNoticeAfter
	a.mu.Unlock()
	count, newest := microcompactRecentResults(messages, noticeAfter)
	if count < microcompactQuota {
		return "", ""
	}
	candidates, clearable := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(candidates) == 0 {
		return "", ""
	}
	return formatMicrocompactNotice(candidates, clearable), newest
}

func (a *App) recordMicrocompactNotice(sessionID, after string) {
	if after == "" {
		return
	}
	a.mu.Lock()
	a.historyCacheStateLocked(sessionID).microcompactNoticeAfter = after
	a.mu.Unlock()
}

func formatMicrocompactNotice(candidates []microcompactCandidate, clearable int) string {
	var b strings.Builder
	b.WriteString(turnNoticeMarker(microcompactName) + "available\n")
	b.WriteString("Decide whether any of these tool results are no longer useful. Keep anything you may still need. If cleanup is worthwhile, call " + microcompactName + " with the spent results and a short conclusion for each. You can batch it with independent tool calls. Otherwise, proceed with the user's task.\n")
	fmt.Fprintf(&b, "Send at most %d trims per call; clear a larger set with another call.\n", microcompactMaxTrims)
	b.WriteString("A Turn block lists every clearable row of one assistant turn: name all of them in one call and that turn folds, freeing its reasoning too; naming only some of them folds nothing. Because a fold also drops that turn's reasoning, each conclusion must keep what the reasoning established: the result, the failed attempts, and the pitfalls, not just the command that ran. Rows under \"Single results\" belong to turns that cannot fold, so clearing one frees only that result.\n")
	if clearable > len(candidates) {
		fmt.Fprintf(&b, "Clearable now: top %d of %d. Foldable turns first, then single results, biggest first in each (a turn's size includes the reasoning its fold frees):\n", len(candidates), clearable)
	} else {
		b.WriteString("Clearable now. Foldable turns first, then single results, biggest first in each (a turn's size includes the reasoning its fold frees):\n")
	}
	singles := make([]microcompactCandidate, 0, len(candidates))
	for i := 0; i < len(candidates); {
		turn := candidates[i].turn
		if turn == 0 {
			singles = append(singles, candidates[i])
			i++
			continue
		}
		end := i
		sum := 0
		for end < len(candidates) && candidates[end].turn == turn {
			sum += candidates[end].tokens
			end++
		}
		// Every foldable turn gets a header, including a turn of one row: the
		// header is what tells the model which rows have to be named together,
		// and a row printed without one would read as a member of the turn above.
		rows := end - i
		noun := "rows"
		if rows == 1 {
			noun = "row"
		}
		fmt.Fprintf(&b, "Turn %d: %d %s, %s\n", turn, rows, noun, microcompactSizeText(sum))
		for _, c := range candidates[i:end] {
			b.WriteString(microcompactRowLine(c, "  "))
		}
		i = end
	}
	if len(singles) > 0 {
		b.WriteString("Single results (their turn cannot fold; clearing one frees only that result):\n")
		for _, c := range singles {
			b.WriteString(microcompactRowLine(c, ""))
		}
	}
	return b.String()
}

// microcompactRowLine writes one row of the hint. The line never carries the
// command, the path or the output — only what the model needs to name the
// result and decide whether clearing it is worth a call.
func microcompactRowLine(c microcompactCandidate, indent string) string {
	line := fmt.Sprintf("%s- id=%s tool=%s size=%s", indent, c.id, c.tool, microcompactSizeText(c.tokens))
	if c.purpose != "" {
		line += " purpose=" + c.purpose
	}
	return line + "\n"
}

// microcompactValidTrims keeps the entries a clear can act on, says why the
// rest were dropped, and names the conclusions it had to cut. One unusable entry
// must not cost the call its other ids: the model names results by copying a
// short id out of a result header, and a single miss would otherwise throw away
// the whole batch — including the clears it got right.
func microcompactValidTrims(trims []microcompactTrim) (valid []microcompactTrim, dropped, clipped []string) {
	seen := make(map[string]bool, len(trims))
	for _, trim := range trims {
		id := strings.TrimSpace(trim.ID)
		reason := strings.TrimSpace(trim.Reason)
		switch {
		case id == "":
			dropped = append(dropped, "an entry with an empty id")
		case reason == "":
			dropped = append(dropped, id+": reason is empty")
		case seen[id]:
			dropped = append(dropped, id+": appears twice in one call")
		default:
			seen[id] = true
			if clippedReason, tooLong := microcompactClip(reason, microcompactMaxReason); tooLong {
				reason = clippedReason
				clipped = append(clipped, id)
			}
			valid = append(valid, microcompactTrim{ID: id, Reason: reason})
		}
	}
	return valid, dropped, clipped
}

// microcompactUnknownNote names the ids nothing matched. Three examples show the
// shape; the count in front of them still has to be the real total, or the model
// reads a smaller number than it got wrong.
func microcompactUnknownNote(ids []string, total int) string {
	note := strings.Join(ids, ", ")
	if total > len(ids) {
		note += fmt.Sprintf(" and %d more", total-len(ids))
	}
	return note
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
		return nil, warnings, codedToolError("E_MICROCOMPACT_EMPTY", fmt.Errorf("trims is empty; pass at least one id to clear"))
	}
	if len(req.Trims) > microcompactMaxTrims {
		return nil, warnings, codedToolError("E_MICROCOMPACT_TOO_MANY", fmt.Errorf("%d trims exceeds the %d limit", len(req.Trims), microcompactMaxTrims))
	}
	valid, dropped, clipped := microcompactValidTrims(req.Trims)
	if len(valid) == 0 {
		return nil, warnings, codedToolError("E_MICROCOMPACT_EMPTY", fmt.Errorf("no usable trim: %s", strings.Join(dropped, "; ")))
	}
	if len(dropped) > 0 {
		warnings = append(warnings, "skipped "+strconv.Itoa(len(dropped))+" unusable trim(s): "+strings.Join(dropped, "; "))
	}
	if len(clipped) > 0 {
		warnings = append(warnings, "reason cut to "+strconv.Itoa(microcompactMaxReason)+" characters: "+strings.Join(clipped, ", "))
	}
	return map[string]any{"status": "queued", "count": len(valid)}, warnings, nil
}

// TrimmedTurnBlock splits an assistant message whose turn micro_compact
// collapsed: it returns the text the model wrote, the one-line conclusions the
// collapse left behind, and whether the message carries such a block at all.
// The marker and its list are written for the model, so a UI has to draw them
// as one folded row instead of showing the raw marker as an answer.
func TrimmedTurnBlock(content string) (text string, conclusions []string, collapsed bool) {
	at := strings.Index(content, microcompactTurnMarker)
	if at < 0 || (at > 0 && content[at-1] != '\n') {
		return content, nil, false
	}
	text = strings.TrimRight(content[:at], "\n")
	for _, line := range strings.Split(content[at+len(microcompactTurnMarker):], "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "- ")
		if line != "" {
			conclusions = append(conclusions, line)
		}
	}
	return text, conclusions, true
}

// microcompactApplyResult reports what one applied call did: the receipt text
// written into its own result, the trims the frontend has to fold, how many
// turns collapsed, and the call ids whose reasoning ledger turns no longer have
// a message to attach to.
type microcompactApplyResult struct {
	receipt     string
	trimmed     []microcompactTrim
	collapse    int
	dropped     []string
	statusEdits map[string]string
}

// applyMicrocompact replaces the requested tool results in the live message
// slice and rewrites the microcompact call's own result with what happened.
// Ids the model got wrong are dropped from the batch instead of refusing it:
// every check still runs before the first write, so an id nothing matches
// leaves the history byte-identical.
func (a *App) applyMicrocompact(messages []openai.ChatCompletionMessage, calls []openai.ToolCall) (out []openai.ChatCompletionMessage, applied microcompactApplyResult) {
	myCallID := ""
	var raw []microcompactTrim
	for _, c := range calls {
		if !isMicrocompactTool(c.Function.Name) {
			continue
		}
		myCallID = c.ID
		// Read the payload with the decoder the executor ran: a stringified trims
		// array is repaired there and queued, so it has to apply here too instead
		// of reporting "nothing to clear" behind a queued result.
		var args microcompactArgs
		if err, _ := decodeToolArguments(c.Function.Name, []byte(c.Function.Arguments), &args); err == nil {
			raw = args.Trims
		}
	}
	if myCallID == "" {
		return messages, applied
	}

	applied.statusEdits = make(map[string]string)
	replaceResult := func(m *openai.ChatCompletionMessage, text string) {
		previous := toolStatusIdentity(*m)
		m.Content = text
		applied.statusEdits[previous] = toolStatusIdentity(*m)
	}
	writeReceipt := func(list []openai.ChatCompletionMessage, text string) {
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Role == openai.ChatMessageRoleTool && list[i].ToolCallID == myCallID {
				replaceResult(&list[i], text)
				return
			}
		}
	}
	receipt := func(text string) ([]openai.ChatCompletionMessage, microcompactApplyResult) {
		applied.receipt = text
		writeReceipt(messages, text)
		return messages, applied
	}

	if len(raw) == 0 {
		return receipt(microcompactReceipt(`cleared=0 | note="nothing to clear"`))
	}
	if since, _ := microcompactRecentResults(messages, ""); since < microcompactQuota {
		return receipt(microcompactReceipt(fmt.Sprintf(
			`cleared=0 | note="nothing cleared: %d of %d results since the last clear, %d more needed"`,
			since, microcompactQuota, microcompactQuota-since)))
	}

	valid, dropped, clipped := microcompactValidTrims(raw)
	if len(valid) == 0 {
		return receipt(microcompactReceipt("cleared=0 | note=" + strconv.Quote(
			"nothing cleared: "+strings.Join(dropped, "; "))))
	}

	// Index both clearable results and the ones a previous call already cleared,
	// so a turn can collapse once all of its results have been cleared.
	clearable := make(map[string]int, len(messages))
	already := make(map[string]string, len(messages))
	uses := microcompactResultUses(messages)
	addresses := microcompactAddresses(messages, uses)
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || m.ToolCallID == myCallID || uses[m.ToolCallID] != 1 {
			continue
		}
		if isTrimmedResult(m) {
			already[m.ToolCallID] = trimmedReasonOf(m.Content)
			continue
		}
		if isMicrocompactCandidate(m) {
			clearable[m.ToolCallID] = i
		}
	}

	// Resolve what the model sent onto the real tool_call ids. An id nothing
	// matches is dropped from the batch and reported, never a reason to refuse
	// the ids that do match.
	requested := make(map[string]string, len(valid))
	accepted := make([]microcompactTrim, 0, len(valid))
	var unknown []string
	unknownTotal := 0
	for _, trim := range valid {
		real := addresses[trim.ID]
		if _, ok := clearable[real]; !ok {
			unknownTotal++
			if len(unknown) < 3 {
				unknown = append(unknown, trim.ID)
			}
			continue
		}
		if _, dup := requested[real]; dup {
			continue
		}
		requested[real] = trim.Reason
		accepted = append(accepted, microcompactTrim{ID: real, Reason: trim.Reason})
	}
	if len(accepted) == 0 {
		note := "nothing cleared: " + strings.Join(dropped, "; ")
		if unknownTotal > 0 {
			note = "nothing cleared: no result matches " + microcompactUnknownNote(unknown, unknownTotal) +
				"; use the id at the end of a result's first line"
		}
		return receipt(microcompactReceipt("cleared=0 | note=" + strconv.Quote(note)))
	}

	// Plan first, write second. A turn collapses only when every call it
	// declared is spent — cleared now or cleared earlier — and at least one of
	// them is cleared now: collapsing a turn nobody asked about would rewrite
	// history beyond the request.
	collapse := make(map[int][]string)
	collapseIDs := make(map[int][]string)
	covered := make(map[string]bool, len(accepted))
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

	for _, trim := range accepted {
		id := trim.ID
		reason := requested[id]
		if covered[id] {
			cleared++
			applied.trimmed = append(applied.trimmed, microcompactTrim{ID: id, Reason: reason})
			continue
		}
		idx := clearable[id]
		before := microcompactCost(messages[idx])
		replaceResult(&messages[idx], microcompactMarkerPrefix+reason+microcompactMarkerSuffix)
		if after := microcompactCost(messages[idx]); before > after {
			freed += before - after
		}
		applied.trimmed = append(applied.trimmed, microcompactTrim{ID: id, Reason: reason})
		cleared++
	}

	out = make([]openai.ChatCompletionMessage, 0, len(messages))
	for i, m := range messages {
		if drop[i] {
			applied.statusEdits[toolStatusIdentity(m)] = ""
			continue
		}
		out = append(out, m)
	}

	total := 0
	for i := range out {
		total += microcompactCost(out[i])
	}
	fields := fmt.Sprintf("cleared=%d | turns=%d | freed=%d | context=%d", cleared, applied.collapse, freed, total)
	if unknownTotal > 0 {
		fields += " | unknown=" + strconv.Itoa(unknownTotal) + " | note=" + strconv.Quote(
			"no result matches "+microcompactUnknownNote(unknown, unknownTotal)+"; use the id at the end of a result's first line")
	}
	if len(dropped) > 0 {
		fields += " | skipped=" + strconv.Itoa(len(dropped))
	}
	if len(clipped) > 0 {
		fields += " | clipped=" + strconv.Itoa(len(clipped))
	}
	applied.receipt = microcompactReceipt(fields)
	writeReceipt(out, applied.receipt)
	return out, applied
}
