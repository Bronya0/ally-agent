// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
)

// rowKind is the one answer to "who draws message i". The transcript renderer,
// the history pager and restored scroll offsets all ask it, so a message that
// another row already shows can never claim a slot of its own: an empty slot
// still costs the transcript column its row gap, which is what left a blank
// band under a batch of sub-agents.
type rowKind int

const (
	// rowSkipped: another row draws it, or it has nothing to draw. No container.
	rowSkipped rowKind = iota
	// rowPlain: the message draws its own row.
	rowPlain
	// rowReadGroup: the message heads a run of read/grep/list/command calls
	// that starts with a read-like tool.
	rowReadGroup
	// rowCommandGroup: the same mixed tool run when it starts with a command or PTC cell.
	rowCommandGroup
	// rowSSHCommandGroup: consecutive SSH commands targeting one node.
	rowSSHCommandGroup
)

// transcriptRows answers "who draws what" in one pass over the messages, so a
// frame does not rescan the list per row.
type transcriptRows struct {
	t *conversation
	// Parent identities are retained so an appended child can be attached without
	// rescanning old records. Only IDs/indices, never message or result maps.
	cards      map[string]bool
	agents     map[string]string
	parentUses map[string]bool
	agentUses  map[string]bool
	users      []int
	welcome    bool
	// nested marks the sub-agent rows a parent's tool card already draws.
	nested map[int]string
	// SSH and cleared runs share the same boundaries. Only heads carry a
	// positive count; followers and SSH calls awaiting arguments carry zero.
	sshCommands   map[int]sshCommandGroup
	trimmedCounts map[int]int
	groupTail     int // active group head plus one, or zero between groups
}

// newTranscriptRows collects the rows that belong to another row. A sub-agent
// child is drawn by the card whose call id it names, or by the card whose
// result reports its agent id.
func newTranscriptRows(t *conversation) *transcriptRows {
	r := &transcriptRows{t: t}
	for _, m := range t.Messages {
		r.addParent(m)
	}
	r.attachTail(0)
	return r
}

func (r *transcriptRows) addParent(m map[string]any) {
	if toolKind(str(m, "name")) != "subagent" {
		return
	}
	if id := str(m, "toolCallId"); id != "" {
		if r.cards == nil {
			r.cards = map[string]bool{}
		}
		r.cards[id] = true
	}
	result := toolResult(m)
	if str(result, "action") != "" {
		return
	}
	if id := str(result, "agentId"); id != "" {
		if r.agents == nil {
			r.agents = map[string]string{}
		}
		r.agents[id] = str(m, "toolCallId")
	}
}

func (r *transcriptRows) attachTail(start int) {
	for i := start; i < len(r.t.Messages); i++ {
		m := r.t.Messages[i]
		parent, agent := str(m, "parentToolCallId"), str(m, "subId")
		if parent != "" {
			if r.parentUses == nil {
				r.parentUses = map[string]bool{}
			}
			r.parentUses[parent] = true
		}
		if agent != "" {
			if r.agentUses == nil {
				r.agentUses = map[string]bool{}
			}
			r.agentUses[agent] = true
		}
		if str(m, "role") == "user" {
			r.users = append(r.users, i)
		}
		if _, ok := m["welcome"]; ok {
			r.welcome = true
		}
		if !r.cards[parent] {
			parent = r.agents[agent]
		}
		if parent == "" {
			r.attachToolGroup(i, m)
			continue
		}
		r.groupTail = 0
		if r.nested == nil {
			r.nested = map[int]string{}
		}
		r.nested[i] = parent
	}
}

// roundStatsIndex answers where a round's statistics belong: under the last row
// the round actually draws. A cancelled or silent turn can end on tool records
// that another row folds in, so the turn's key (its last content message) is not
// always its last row.
func (r *transcriptRows) roundStatsIndex(index int) int {
	next, _ := slices.BinarySearch(r.users, index+1)
	end := len(r.t.Messages)
	if next < len(r.users) {
		end = r.users[next]
	}
	for i := end - 1; i >= index; i-- {
		m := r.t.Messages[i]
		if str(m, "role") == "notice" && str(m, "tone") == "subagent" {
			continue
		}
		if r.kindAt(i) != rowSkipped {
			return i
		}
	}
	return -1
}

// isToolRecord reports whether m records a tool call.
func isToolRecord(m map[string]any) bool {
	return str(m, "role") == "tool_call" || str(m, "toolCallId") != ""
}

// foldsInto reports whether message i is drawn by an earlier row: a folded
// follower of the run led by i-1, or a sub-agent row drawn inside its parent's
// tool card. Such a message opens no history block either, so a page never
// begins on a row that draws nothing.
func (r *transcriptRows) foldsInto(i int) bool {
	if i <= 0 || i >= len(r.t.Messages) {
		return false
	}
	if r.nested[i] != "" {
		return true
	}
	if count, ok := r.trimmedCounts[i]; ok {
		return count == 0
	}
	m := r.t.Messages[i]
	if !isToolRecord(m) {
		return false
	}
	previous := i - 1
	for previous >= 0 {
		// A child is drawn inside its parent card. It cannot bridge two
		// top-level groups, even when it contains only whitespace.
		if r.nested[previous] != "" {
			return false
		}
		candidate := r.t.Messages[previous]
		if str(candidate, "role") != "assistant" || !emptyAssistantRow(candidate) {
			break
		}
		previous--
	}
	if previous < 0 {
		return false
	}
	prev := r.t.Messages[previous]
	return isFoldableToolGroupItem(prev) && isFoldableToolGroupItem(m)
}

// groupMembers lists the tool records the group headed by head draws, in
// transcript order. Blank assistant rows between them draw nothing and do
// not break the group; the only definition of blank is emptyAssistantRow
// below, so callers never re-check it themselves.
func (r *transcriptRows) groupMembers(head int) []int {
	if head < 0 || head >= len(r.t.Messages) || !isFoldableToolGroupItem(r.t.Messages[head]) {
		return nil
	}
	members := []int{head}
	for i := head + 1; i < len(r.t.Messages); i++ {
		if r.nested[i] != "" {
			break
		}
		m := r.t.Messages[i]
		if str(m, "role") == "assistant" && emptyAssistantRow(m) {
			continue
		}
		if !isFoldableToolGroupItem(m) || !r.foldsInto(i) {
			break
		}
		members = append(members, i)
	}
	return members
}

// An empty or whitespace-only assistant record is invisible even between tool batches.
func emptyAssistantRow(m map[string]any) bool {
	_, welcome := m["welcome"]
	return !welcome && strings.TrimSpace(str(m, "content")) == "" && messageAttachmentCount(m) == 0
}

func (r *transcriptRows) attachToolGroup(i int, m map[string]any) {
	role := str(m, "role")
	if role == "assistant" && emptyAssistantRow(m) {
		return
	}
	head := r.groupTail - 1
	r.groupTail = 0
	if role == "assistant" || role == "user" || role == "notice" || !isToolRecord(m) || hiddenSubagentRecord(m) {
		return
	}
	// Compare the full conclusion, not the shortened text on the card. A
	// single conclusion may cover several different kinds of tool calls.
	if reason := str(m, "trimmedReason"); reason != "" {
		if r.trimmedCounts == nil {
			r.trimmedCounts = make(map[int]int)
		}
		if head >= 0 && str(r.t.Messages[head], "trimmedReason") == reason {
			r.trimmedCounts[head]++
			r.trimmedCounts[i] = 0
			r.groupTail = head + 1
		} else {
			r.trimmedCounts[i] = 1
			r.groupTail = i + 1
		}
		return
	}
	if readGrepGroupName(m) != "remote_run_command" || isMCPDisplayTool(m) {
		return
	}
	if r.sshCommands == nil {
		r.sshCommands = make(map[int]sshCommandGroup)
	}
	if sshCommandAwaitingArgs(m) {
		// Defer the row until its node is known. A temporary standalone
		// tree would disappear when the completed call joins its neighbor.
		r.sshCommands[i] = sshCommandGroup{}
		return
	}
	alias := sshCommandAlias(m)
	if head >= 0 && alias != "" {
		group := r.sshCommands[head]
		if group.alias == alias {
			group.end = i + 1
			group.count++
			r.sshCommands[head] = group
			r.sshCommands[i] = sshCommandGroup{}
			r.groupTail = head + 1
			return
		}
	}
	r.sshCommands[i] = sshCommandGroup{alias: alias, count: 1, end: i + 1}
	r.groupTail = i + 1
}

// Child execution rows and retired waits are not operation receipts.
func hiddenSubagentRecord(m map[string]any) bool {
	return str(m, "role") == "subagent" || boolOf(m, "legacySubagentWait")
}

// kindAt reports how message i appears: a run of folded tool calls keeps one
// group card, on its head, so every other member of the run draws nothing.
func (r *transcriptRows) kindAt(i int) rowKind {
	m := r.t.Messages[i]
	if r.nested[i] != "" || hiddenSubagentRecord(m) {
		return rowSkipped
	}
	switch role := str(m, "role"); {
	case role == "assistant":
		if emptyAssistantRow(m) {
			return rowSkipped
		}
		return rowPlain
	case role == "user", role == "notice":
		return rowPlain
	case isToolRecord(m):
		if group, ok := r.sshCommands[i]; ok {
			if group.count == 0 {
				return rowSkipped
			}
			return rowSSHCommandGroup
		}
		if r.foldsInto(i) {
			return rowSkipped
		}
		switch {
		case r.trimmedCounts[i] > 0:
			return rowPlain
		case isFoldableReadTool(m):
			return rowReadGroup
		case isFoldableCommand(m), isFoldablePTC(m):
			return rowCommandGroup
		}
		return rowPlain
	}
	if str(m, "content") == "" {
		return rowSkipped
	}
	return rowPlain
}

// toolOwner resolves an update to the row that actually renders the card.
// In particular, a subagent may be far from its parent's chronological index.
func (r *transcriptRows) toolOwner(index int) int {
	if index < 0 || index >= len(r.t.Messages) || hiddenSubagentRecord(r.t.Messages[index]) {
		return -1
	}
	for hops := 0; r.nested[index] != ""; hops++ {
		if hops >= 16 {
			return -1
		} // corrupt cyclic relationships do not own a card
		p := r.t.toolCallIndex(r.nested[index])
		if p < 0 || p == index {
			return -1
		}
		index = p
	}
	if hiddenSubagentRecord(r.t.Messages[index]) {
		return -1
	}
	if r.kindAt(index) != rowSkipped {
		return index
	}
	if group, ok := r.sshCommands[index]; ok {
		if group.count == 0 && sshCommandAwaitingArgs(r.t.Messages[index]) {
			return -1
		}
	} else if !r.foldsInto(index) {
		return -1
	}
	starts := r.t.blockStarts()
	i, _ := slices.BinarySearch(starts, index)
	if i == 0 {
		return -1
	}
	return starts[i-1]
}

// startsBlock reports whether message i opens a history block: only a row that
// actually draws starts one.
func (r *transcriptRows) startsBlock(i int) bool {
	return r.kindAt(i) != rowSkipped
}

// historyKey identifies one answer to "which rows open a history block": the
// transcript's length, and a revision that moves when a row changes what it
// shows without that length changing (a first token, a generated image).
type historyKey struct {
	rows int
	rev  uint64
}

// The owner changes when a new parent can claim earlier child rows. An append
// may reuse the block prefix only when its ownership view also survived.
type historyBlocksKey struct {
	historyKey
	owner *transcriptRows
}

// markHistory records that a row changed in place, so the block starts cached
// for the transcript are worked out again on the next frame.
func (t *conversation) markHistory() { t.historyRev++ }

// A rewritten transcript may stay hidden indefinitely. Drop both ownership
// references and the old block backing array without waiting for a redraw.
func (t *conversation) resetHistoryIndexes() {
	t.historyEpoch++
	t.markHistory()
	t.resetTranscriptLookup()
	t.historyRows = memoOf[historyKey, *transcriptRows]{}
	t.historyStarts = memoOf[historyBlocksKey, []int]{}
	t.MD = nil
	if t.UI != nil {
		t.UI.chatRowsMemo = memoOf[chatRowsKey, []chatRow]{}
		t.UI.roundIndices = memoOf[roundIndexKey, []int]{}
		t.UI.Search.frameDoc = nil
	}
}

// noteStreamGrow records a streamed append that made a row start drawing: a
// row holding only whitespace draws nothing, so the first real text landing
// in it is what opens its history block, at unchanged transcript length.
func (t *conversation) noteStreamGrow(index int, before string) {
	if index < 0 || index >= len(t.Messages) {
		return
	}
	if strings.TrimSpace(before) == "" && strings.TrimSpace(str(t.Messages[index], "content")) != "" {
		t.markHistoryAt(index)
	}
}

// A new, unindexed row is already covered by the length key. An in-place
// change to an indexed row still invalidates both complete views.
func (t *conversation) markHistoryAt(index int) {
	if (t.historyRows.ready && index < t.historyRows.key.rows) || (t.historyStarts.ready && index < t.historyStarts.key.rows) {
		t.markHistory()
	}
}

// cachedTranscriptRows answers "who draws what" for the current transcript.
// It shares blockStarts' revision key. Appends extend both views; ownership
// changes still rebuild the complete transcript before publishing page bounds.
func (t *conversation) cachedTranscriptRows() *transcriptRows {
	key := historyKey{rows: len(t.Messages), rev: t.historyRev}
	return t.historyRows.get(key, func(historyKey) *transcriptRows {
		previous := &t.historyRows
		if previous.ready && previous.key.rev == key.rev && previous.key.rows < key.rows {
			// A new parent may claim children that arrived first, or replace an
			// agent-ID mapping. Keep the complete two-pass rule for that case.
			needsRebuild := false
			for _, m := range t.Messages[previous.key.rows:] {
				if toolKind(str(m, "name")) == "subagent" {
					if previous.value.parentUses[str(m, "toolCallId")] || previous.value.agentUses[str(toolResult(m), "agentId")] {
						needsRebuild = true
						break
					}
				}
			}
			if !needsRebuild {
				for _, m := range t.Messages[previous.key.rows:] {
					previous.value.addParent(m)
				}
				previous.value.attachTail(previous.key.rows)
				return previous.value
			}
		}
		return newTranscriptRows(t)
	})
}

// blockStarts answers which rows open a history block: a page may only begin on
// a row that draws. The grouping rule lives in foldsInto/startsBlock, so a page
// never starts on a row another row already draws. One frame asks more than
// once (the window, the older-page count), so the answer stays until the
// transcript changes and ordinary appends reuse its prefix. The slice is
// borrowed until the next history change; callers read it and never append.
func (t *conversation) blockStarts() []int {
	rows := t.cachedTranscriptRows()
	key := historyBlocksKey{historyKey{rows: len(t.Messages), rev: t.historyRev}, rows}
	return t.historyStarts.get(key, func(historyBlocksKey) []int {
		// Reuse the index while a conversation grows. Folded tool records often
		// outnumber visible blocks, so reserving one slot per message on every
		// append wastes both live capacity and transient allocations.
		starts := t.historyStarts.value[:0]
		from := 0
		previous := &t.historyStarts
		if previous.ready && previous.key.rev == key.rev && previous.key.owner == rows && previous.key.rows < key.rows {
			// Remove the previous end sentinel, then judge only the appended
			// records. foldsInto still reads the preceding record at the seam.
			starts = previous.value[:len(previous.value)-1]
			from = previous.key.rows
		}
		if cap(starts) == 0 || cap(starts) > 4*(len(t.Messages)+1)+256 {
			starts = make([]int, 0, min(len(t.Messages)+1, 256))
		}
		for i := from; i < len(t.Messages); i++ {
			if rows.startsBlock(i) {
				starts = append(starts, i)
			}
		}
		return append(starts, len(t.Messages))
	})
}
