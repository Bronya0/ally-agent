// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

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
	// microcompactQuota is how many tool results must have been produced since
	// the last clear before another clear is allowed. The count comes from the
	// history, so nothing has to be persisted and a restarted session keeps the
	// same rule.
	microcompactQuota = 20
	// microcompactNoticeInterval is how many model requests pass between two
	// hints. It stays above the quota: a hint that arrives faster than the quota
	// can be met only names ids the model has not read yet.
	microcompactNoticeInterval = 40
	// microcompactMaxTrims bounds one call: a batch larger than this is a sign
	// the model is guessing ids rather than reading them.
	microcompactMaxTrims = 32
	// microcompactMaxReason bounds one conclusion. The declaration no longer
	// carries it, because a single over-long reason used to cost the whole call
	// its other ids; this is the per-entry limit instead.
	microcompactMaxReason = 300
	// microcompactNoticeLimit is how many results the hint names. The model has
	// to be able to copy ids without scanning the history, and a longer list
	// only invites it to clear what it has not read.
	microcompactNoticeLimit = 20
	// microcompactIDField is the field that carries the short id a result is
	// addressed by. It is always the last field of the header line, so reading
	// it back never has to guess where a quoted value ends.
	microcompactIDField = "id="
	// microcompactLegacyIDField is the field older histories carry: the raw
	// provider tool_call_id. Those results stay addressable, they just cost
	// ~29 characters each instead of ~3.
	microcompactLegacyIDField = "tool_call_id="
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

// microcompactNextOrdinal returns one past the highest ordinal in use, so the
// caller's next result cannot collide with one the model can still name.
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

// microcompactProviderIDOK accepts the id an older build copied from the
// provider, punctuation included: a gateway is free to put ":" or "." inside
// one, and refusing those would silently make the result unaddressable.
// Whitespace or a quote means the field is prose, not an id.
func microcompactProviderIDOK(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if unicode.IsSpace(r) || r == '"' || r == '\'' {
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

// microcompactLegacyID returns the raw provider id an older result carries, or
// "". Those results stay addressable after the upgrade.
func microcompactLegacyID(content string) string {
	id, ok := microcompactHeaderField(content, microcompactLegacyIDField)
	if !ok || !microcompactProviderIDOK(id) {
		return ""
	}
	return id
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

// microcompactReceipt is the line this call writes over its own queued result.
// It keeps the // tool | k=v shape of every other result, so the card header and
// the model read one format instead of a bare sentence.
func microcompactReceipt(id, fields string) string {
	line := "// " + microcompactName + " | " + fields
	if id != "" {
		line += " | " + microcompactIDField + id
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
//
// The size is what clearing the result actually frees, not what its own body
// weighs. Collapsing a turn also drops that turn's reasoning and call
// arguments, so a 50-token result behind an 8000-token thinking block has to
// rank by the block — otherwise the most profitable clear in the history never
// reaches the list, and the model can never ask for it. The turn's overhead is
// split across the results of that turn still clearable, so one turn is not
// counted once per result.
func microcompactCandidates(messages []openai.ChatCompletionMessage, limit int) []microcompactCandidate {
	names := map[string]string{}
	overhead := map[string]int{}
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleAssistant {
			continue
		}
		for _, call := range m.ToolCalls {
			if id := strings.TrimSpace(call.ID); id != "" {
				names[id] = normalizeToolName(call.Function.Name)
			}
		}
		// Only a turn that can actually collapse frees its reasoning: a
		// multimodal or legacy function-call message keeps its parts, and a call
		// whose result is not directly behind it would be left an orphan.
		if len(m.ToolCalls) == 0 || m.FunctionCall != nil || len(m.MultiContent) > 0 {
			continue
		}
		behind := map[string]bool{}
		clearable := 0
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			id := messages[j].ToolCallID
			if id == "" {
				continue
			}
			behind[id] = true
			if !isTrimmedResult(messages[j]) {
				clearable++
			}
		}
		collapsible := clearable > 0
		for _, call := range m.ToolCalls {
			if id := strings.TrimSpace(call.ID); id == "" || !behind[id] {
				collapsible = false
				break
			}
		}
		if !collapsible {
			continue
		}
		total := estimateTokensFromText(m.ReasoningContent)
		for _, call := range m.ToolCalls {
			total += estimateTokensFromText(call.Function.Name) + estimateTokensFromText(call.Function.Arguments)
		}
		share := total / clearable
		if share <= 0 {
			continue
		}
		for j := i + 1; j < len(messages) && messages[j].Role == openai.ChatMessageRoleTool; j++ {
			id := messages[j].ToolCallID
			if id == "" || isTrimmedResult(messages[j]) {
				continue
			}
			overhead[id] += share
		}
	}

	var out []microcompactCandidate
	for _, m := range messages {
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || isTrimmedResult(m) {
			continue
		}
		// A result the model cannot name is not a candidate: a disk-restored
		// placeholder carries no id, and offering it would only invite a miss.
		id := microcompactShortID(m.Content)
		if id == "" {
			id = microcompactLegacyID(m.Content)
		}
		if id == "" {
			continue
		}
		out = append(out, microcompactCandidate{
			id:     id,
			tool:   names[m.ToolCallID],
			tokens: microcompactCost(m) + overhead[m.ToolCallID],
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].tokens > out[j].tokens })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// microcompactNoticeDue fires every microcompactNoticeInterval-th step and stays
// silent on a new question's first step: someone who just asked something wants the
// answer in that request, not a clear riding on it. The hint stays out of the
// history the way a run status does not: a stale one would have the model clear
// what it cannot.
func microcompactNoticeDue(step int) bool {
	return step > 0 && step%microcompactNoticeInterval == 0
}

// microcompactNotice is the request-time hint: it names the results worth
// clearing and states that clearing costs no extra round, because the call can
// ride along in a batch the model was going to issue anyway. It returns "" while
// a clear is not allowed, the tool is missing from the run's frozen list, or
// nothing carries an id to name, so the caller appends nothing.
//
// The hint is tail-appended to the request only. A clear is actionable exactly
// while the quota holds, so persisting it would leave stale copies behind and
// spend tokens on every later request for nothing.
func microcompactNotice(messages []openai.ChatCompletionMessage, tools []openai.Tool) string {
	if !toolsContainBuiltin(tools, microcompactName) || !microcompactAvailable(messages) {
		return ""
	}
	candidates := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(candidates) == 0 {
		// A restored history fills the quota with placeholder results that carry
		// no id, so the hint would say a clear is allowed and name nothing.
		return ""
	}
	var b strings.Builder
	b.WriteString(turnNoticeMarker(microcompactName) + "available\n")
	b.WriteString("Call " + microcompactName + " in the same batch as your next tool calls — no extra round. Clearing a whole turn also drops its reasoning and arguments. Cleared results are gone; re-run the tool if you need them.\n")
	b.WriteString("Clearable now, biggest first (size includes the reasoning a whole-turn clear frees):\n")
	for _, c := range candidates {
		fmt.Fprintf(&b, "- %s %s ~%d\n", c.id, c.tool, c.tokens)
	}
	return b.String()
}

// microcompactValidTrims keeps the entries a clear can act on and says why the
// rest were dropped. One unusable entry must not cost the call its other ids:
// the model names results by copying a short id out of a result header, and a
// single miss would otherwise throw away the whole batch — including the clears
// it got right.
func microcompactValidTrims(trims []microcompactTrim) (valid []microcompactTrim, rejected []string) {
	seen := make(map[string]bool, len(trims))
	for _, trim := range trims {
		id := strings.TrimSpace(trim.ID)
		reason := strings.TrimSpace(trim.Reason)
		switch {
		case id == "":
			rejected = append(rejected, "an entry with an empty id")
		case reason == "":
			rejected = append(rejected, id+": reason is empty")
		case utf8.RuneCountInString(reason) > microcompactMaxReason:
			rejected = append(rejected, fmt.Sprintf("%s: reason longer than %d characters", id, microcompactMaxReason))
		case seen[id]:
			rejected = append(rejected, id+": appears twice in one call")
		default:
			seen[id] = true
			valid = append(valid, microcompactTrim{ID: id, Reason: reason})
		}
	}
	return valid, rejected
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
	valid, rejected := microcompactValidTrims(req.Trims)
	if len(valid) == 0 {
		return nil, warnings, codedToolError("E_MICROCOMPACT_EMPTY", fmt.Errorf("no usable trim: %s", strings.Join(rejected, "; ")))
	}
	if len(rejected) > 0 {
		warnings = append(warnings, "skipped "+strconv.Itoa(len(rejected))+" unusable trim(s): "+strings.Join(rejected, "; "))
	}
	return map[string]any{"status": "queued", "count": len(valid)}, warnings, nil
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

	// The receipt overwrites this call's own result, so its id has to be read
	// back before the first write.
	myID := ""
	for i := range messages {
		if messages[i].Role == openai.ChatMessageRoleTool && messages[i].ToolCallID == myCallID {
			myID = microcompactShortID(messages[i].Content)
			if myID == "" {
				myID = microcompactLegacyID(messages[i].Content)
			}
			break
		}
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

	if len(raw) == 0 {
		return receipt(microcompactReceipt(myID, `cleared=0 | note="nothing to clear"`))
	}
	if since := microcompactCountSinceLastTrim(messages); since < microcompactQuota {
		return receipt(microcompactReceipt(myID, fmt.Sprintf(
			`cleared=0 | note="nothing cleared: %d of %d results since the last clear, %d more needed"`,
			since, microcompactQuota, microcompactQuota-since)))
	}

	valid, rejected := microcompactValidTrims(raw)
	if len(valid) == 0 {
		return receipt(microcompactReceipt(myID, "cleared=0 | note="+strconv.Quote(
			"nothing cleared: "+strings.Join(rejected, "; "))))
	}

	// Index both clearable results and the ones a previous call already cleared,
	// so re-sending a cleared id is a no-op instead of an error.
	clearable := make(map[string]int, len(messages))
	already := make(map[string]string, len(messages))
	nameable := make(map[string]string, len(messages))
	for i := range messages {
		m := messages[i]
		if m.Role != openai.ChatMessageRoleTool || m.ToolCallID == "" || m.ToolCallID == myCallID {
			continue
		}
		if id := microcompactShortID(m.Content); id != "" {
			nameable[id] = m.ToolCallID
		}
		if id := microcompactLegacyID(m.Content); id != "" {
			nameable[id] = m.ToolCallID
		}
		if isTrimmedResult(m) {
			already[m.ToolCallID] = trimmedReasonOf(m.Content)
			continue
		}
		clearable[m.ToolCallID] = i
	}

	// Resolve what the model sent onto the real tool_call ids. An id nothing
	// matches is dropped from the batch and reported, never a reason to refuse
	// the ids that do match.
	requested := make(map[string]string, len(valid))
	accepted := make([]microcompactTrim, 0, len(valid))
	var unknown []string
	unknownTotal := 0
	for _, trim := range valid {
		real, ok := nameable[trim.ID]
		if !ok {
			// A model that copied a raw tool_call_id out of an older history is
			// still understood; anything else has no result behind it.
			real = trim.ID
		}
		if _, ok := clearable[real]; !ok {
			if _, ok := already[real]; !ok {
				unknownTotal++
				if len(unknown) < 3 {
					unknown = append(unknown, trim.ID)
				}
				continue
			}
		}
		if _, dup := requested[real]; dup {
			continue
		}
		requested[real] = trim.Reason
		accepted = append(accepted, microcompactTrim{ID: real, Reason: trim.Reason})
	}
	if len(accepted) == 0 {
		note := "nothing cleared: " + strings.Join(rejected, "; ")
		if unknownTotal > 0 {
			note = "nothing cleared: no result matches " + microcompactUnknownNote(unknown, unknownTotal) +
				"; use the id at the end of a result's first line"
		}
		return receipt(microcompactReceipt(myID, "cleared=0 | note="+strconv.Quote(note)))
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

	for _, trim := range accepted {
		id := trim.ID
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
	if unknownTotal > 0 {
		fields += " | unknown=" + strconv.Itoa(unknownTotal) + " | note=" + strconv.Quote(
			"no result matches "+microcompactUnknownNote(unknown, unknownTotal)+"; use the id at the end of a result's first line")
	}
	if len(rejected) > 0 {
		fields += " | skipped=" + strconv.Itoa(len(rejected))
	}
	applied.receipt = microcompactReceipt(myID, fields)
	writeReceipt(out, applied.receipt)
	return out, applied
}
