// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"math"
	"slices"

	"ally-dev/desktop/chatview"
	"github.com/egoist/mygo/ui"
)

// welcomeRow is the row the welcome card draws on: it holds no message.
const welcomeRow = -1

// askRow is the row the pending Ask form draws on. It holds no message and
// sorts after every transcript row, so the form belongs to the conversation
// and scrolls with it instead of pinning the composer area.
const askRow = math.MaxInt32

// chatRow is one row of the transcript list: a message, which draws itself and
// the statistics of the round it ends, or the welcome card.
type chatRow struct {
	message int
	epoch   uint64 // indices are stable within one history, not across replacement
}

// chatRowsKey identifies one answer to "which rows does the transcript draw":
// the transcript's length and in-place revision, and how many rounds carry
// statistics.
type chatRowsKey struct {
	historyKey
	rounds       int
	roundVersion uint64
	ask          string // id of the pending Ask form, empty while none is waiting
}

// chatRows answers which rows the transcript draws, in order: one per history
// block, one per row a round's statistics land on when the block that ends it
// is drawn by another row, and a welcome card for populated histories without
// one of their own. Blank tabs show their welcome beside the composer instead.
// The list builds only the rows in view. The snapshot changes only when
// history or round statistics change, never for a text-only delta.
func (t *conversation) chatRows() []chatRow {
	st := t.uiState()
	key := t.chatRowsKey(st)
	return st.chatRowsMemo.get(key, func(chatRowsKey) []chatRow {
		// Published descriptors belong to the native List until the next
		// publication. Never overwrite the backing array of the prior snapshot.
		starts := t.blockStarts()
		rows := make([]chatRow, 0, len(starts)+1) // sentinel covers welcome; allow one Ask row
		if len(t.Messages) > 0 && !hasWelcomeMessage(t) {
			rows = append(rows, t.chatRowAt(welcomeRow))
		}
		for _, index := range starts[:len(starts)-1] {
			rows = append(rows, t.chatRowAt(index))
		}
		targets := t.placeRoundStats(st)
		for _, target := range targets {
			rows = append(rows, t.chatRowAt(target))
		}
		if t.pendingAskID() != "" {
			rows = append(rows, t.chatRowAt(askRow))
		}
		if len(targets) == 0 {
			return rows
		}
		slices.SortFunc(rows, func(a, b chatRow) int { return a.message - b.message })
		return slices.Compact(rows)
	})
}

// placeRoundStats puts each completed round's statistics on the row that draws
// them, returning those row indices. Every round is placed once for the whole
// transcript; the list builds only the ones in view.
func (t *conversation) placeRoundStats(st *chatUI) []int {
	if st.RoundAt == nil {
		st.RoundAt = make(map[int]int, len(st.Round))
	} else {
		clear(st.RoundAt)
	}
	if len(st.Round) == 0 {
		return nil
	}
	transcript := t.cachedTranscriptRows()
	indices := st.roundIndices.get(roundIndexKey{t.historyRev, len(st.Round)}, func(roundIndexKey) []int {
		indices := st.roundIndices.value[:0]
		if cap(indices) > 4*len(st.Round)+256 {
			indices = nil
		}
		for index := range st.Round {
			indices = append(indices, index)
		}
		slices.Sort(indices)
		return indices
	})
	targets := make([]int, 0, len(indices))
	for _, index := range indices {
		stat := st.Round[index]
		if stat == nil || !stat.Done {
			continue
		}
		target := index
		if !stat.AtReply {
			target = transcript.roundStatsIndex(index)
		}
		if target < 0 {
			continue
		}
		st.RoundAt[target] = index
		targets = append(targets, target)
	}
	return targets
}

// rowOfMessage returns the row that draws message i, or the row that draws the
// block it folds into, and -1 while the transcript has no rows.
func (t *conversation) rowOfMessage(i int) int {
	rows := t.chatRows()
	if len(rows) == 0 {
		return -1
	}
	// The first row past the message draws the block it belongs to.
	at, found := slices.BinarySearchFunc(rows, chatRow{message: i}, func(row, want chatRow) int {
		return row.message - want.message
	})
	switch {
	case found:
		return at
	case at >= len(rows):
		return len(rows) - 1
	case at == 0:
		return 0
	}
	return at - 1
}

type transcriptTimeline = chatview.Timeline[chatRow, chatRow]

func (t *conversation) chatRowAt(index int) chatRow {
	return chatRow{message: index, epoch: t.historyEpoch}
}

func (t *conversation) chatRowsKey(st *chatUI) chatRowsKey {
	return chatRowsKey{historyKey{len(t.Messages), t.historyRev}, len(st.Round), st.roundVersion, t.pendingAskID()}
}

// pendingAskID identifies the waiting Ask form, so publishing rows notices a
// form that appears, is replaced or goes away.
func (t *conversation) pendingAskID() string {
	if t.ask == nil {
		return ""
	}
	if ask := t.ask.Peek(); ask != nil {
		return ask.id
	}
	return ""
}

func (t *conversation) chatTimeline() *transcriptTimeline {
	st := t.uiState()
	if st.Timeline == nil {
		st.Timeline = chatview.NewTimeline(t.chatRows(), func(row chatRow) chatRow { return row })
		st.timelineRows = t.chatRowsKey(st)
	}
	return st.Timeline
}

// publishChatRows is deliberately distinct from publishing text. For a token
// in an existing row the key is unchanged: no row slices or list work.
func (t *conversation) publishChatRows() {
	st := t.UI
	if st == nil || st.Timeline == nil {
		return
	}
	key := t.chatRowsKey(st)
	if key == st.timelineRows {
		return
	}
	previous := st.timelineRows
	st.Timeline.SetRows(t.chatRows())
	st.timelineRows = key
	// A completed turn can add or move a footer without changing any list
	// row identities. Notify the mounted footers independently of SetRows.
	if key.rounds > 0 || previous.rounds > 0 {
		st.roundPlacement.Set(key)
	}
}

func (t *conversation) mountedToolOwner(index int) int {
	if t.mountedChatList() == nil {
		return -1
	}
	return t.cachedTranscriptRows().toolOwner(index)
}

// refreshTranscriptStructure rebuilds the row a disclosure inside it changed:
// the panel shows at its height at once, and the list measures the row again
// as it lays it out. The rows published stay the same identities, so the list
// keeps every mounted row; publishing them anew would only clear the heights
// it knows, and a row whose item changed under its key would be dropped and
// made anew, which is what made a toggle flash.
func (t *conversation) refreshTranscriptStructure(i int) {
	t.refreshTranscriptTool(i, -1)
}

// refreshTranscriptTool publishes topology first (for example when the SSH
// alias splits a group), then refreshes any existing affected fragments.
// The old owner may still draw other calls after the member moved elsewhere.
func (t *conversation) refreshTranscriptTool(index, previousOwner int) {
	t.publishChatRows()
	if t.mountedChatList() == nil {
		return
	}
	rows := t.cachedTranscriptRows()
	owner := rows.toolOwner(index)
	if previousOwner >= 0 && previousOwner != owner {
		t.UI.Timeline.Refresh(t.chatRowAt(previousOwner))
	}
	if owner >= 0 {
		key := t.chatRowAt(owner)
		// Appends extend the same transcriptRows. Regrouping replaces it and
		// must rebuild the owner, including its disclosure and scroll state.
		if tree := t.UI.commandTrees[key]; tree != nil && tree.rows == rows {
			if _, member := rows.commandGroups[index]; member {
				tree.changes.Set(index, tree.changes.Peek(index)+1)
				return
			}
		}
		t.UI.Timeline.Refresh(key)
	}
}

func (t *conversation) publishChatBody(index int, done bool) {
	if t.UI == nil || t.UI.Timeline == nil || index < 0 || index >= len(t.Messages) {
		return
	}
	t.UI.Timeline.Publish(t.chatRowAt(index), func() chatview.Body {
		return chatview.Body{Markdown: messageDisplayContent(t.Messages[index]), Done: done}
	})
}

func (t *conversation) finishChatBody() {
	if t.UI != nil && t.UI.Stream != nil {
		t.publishChatBody(t.UI.Stream.row, true)
	}
}

func (t *conversation) mountedChatList() *ui.ListElement[chatRow, chatRow] {
	if t != nil && t.UI != nil && t.UI.Timeline != nil {
		return t.UI.Timeline.View()
	}
	return nil
}

func (a *desktop) holdTranscriptPlace() {
	if list := a.current().mountedChatList(); list != nil {
		list.HoldPlace()
	}
}

func followLatest(t *conversation) {
	t.publishChatRows()
	if t.UI != nil && t.UI.Timeline != nil {
		t.UI.Timeline.FollowLatest()
	}
}
