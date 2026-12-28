// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"maps"
	"strings"

	backend "ally-dev/internal/app"
	"ally-dev/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The ordinal counts real assistant text in the visible transcript, including
// earlier intermediate responses but excluding synthetic summaries/errors.
func forkAnswerCandidate(m map[string]any) bool {
	return str(m, "role") == "assistant" && m["error"] == nil &&
		!boolOf(m, transcriptSummaryFlag) && !boolOf(m, compactPreviewFlag) &&
		strings.TrimSpace(messageDisplayContent(m)) != ""
}

func forkReplyEligible(t *conversation, index int) bool {
	if t == nil || index < 0 || index >= len(t.Messages) || !forkAnswerCandidate(t.Messages[index]) {
		return false
	}
	m := t.Messages[index]
	// A footer's Done bit means its metrics finished rendering, not that
	// the run succeeded. In particular, waiting-child replies and the last
	// partial assistant text after ESC can have a footer too.
	outcome := strings.ToLower(strings.TrimSpace(str(m, "runOutcome")))
	if userCancelledMessage(m) || boolOf(m, "incomplete") || boolOf(m, "incompleteReply") ||
		(outcome != "" && outcome != "done") {
		return false
	}
	if outcome == "done" {
		return true
	}
	// Older snapshots can carry a separate error/cancellation marker.
	for _, next := range t.Messages[index+1:] {
		if str(next, "role") == "user" {
			break
		}
		if str(next, "role") == "assistant" && (next["error"] != nil || userCancelledMessage(next) || boolOf(next, "incomplete")) {
			return false
		}
	}
	if boolOf(m, "inheritedReply") {
		return true
	}
	if stats, ok := m["roundStats"].(map[string]any); ok {
		return !boolOf(stats, "atReply")
	}
	if t.UI != nil {
		if stat := t.UI.Round[index]; stat != nil && stat.Done {
			return !stat.AtReply
		}
	}
	// Sessions recovered from the model history have no saved round metrics.
	// Permit their last real assistant reply in each completed turn.
	if boolOf(m, "done") {
		for _, next := range t.Messages[index+1:] {
			if str(next, "role") == "user" {
				break
			}
			if forkAnswerCandidate(next) {
				return false
			}
		}
		return true
	}
	return false
}

func (a *desktop) forkReplyAction(t *conversation, index int) {
	activity := t.activityValue()
	mutedIconAction(t.roundKey("fork", index), locales.Text("在新对话中分支"), "fork", 22, func() { a.forkConversation(t, index) }).
		Disabled(func() bool { v := activity.Get(); return a.closing || v.busy || v.compact || t.deletingHistory })
}

func (a *desktop) forkBoundaryRow(t *conversation, index int) {
	ink := a.secondaryInk()
	ui.Row().Key(t.transcriptKey("fork-boundary", index)).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(gapInline+3)).Children(func() {
		ui.Box().Style(style.Grow(1), style.Height(1), style.Background(a.currentPalette().line))
		iconGlyph("fork", 14).Style(style.TextColor(ink), style.NoShrink(true))
		ui.Text(locales.Text("以上为继承的历史消息")).Style(style.FontSize(fsSmall), style.TextColor(ink), style.SingleLine(true))
		ui.Box().Style(style.Grow(1), style.Height(1), style.Background(a.currentPalette().line))
	})
}

func makeForkRequest(t *conversation, index int) (backend.ForkSessionRequest, error) {
	fromEnd := 0
	for _, m := range t.Messages[index:] {
		if forkAnswerCandidate(m) {
			fromEnd++
		}
	}
	end := index + 1
	// Only keep the directly following completed tool receipts (e.g. a
	// suggest call attached to the answer), not a future conversation turn.
	for end < len(t.Messages) && isToolRecord(t.Messages[end]) {
		end++
	}
	prefix := &conversation{
		ID: t.ID, Workspace: t.Workspace, Title: t.Title, Created: t.Created,
		ToolMode: t.ToolMode, ToolOverrides: maps.Clone(t.ToolOverrides),
		ExtraRoots: append([]string(nil), t.ExtraRoots...), Messages: t.Messages[:end],
	}
	presentation, err := snapshotForPersistence(prefix)
	if err != nil {
		return backend.ForkSessionRequest{}, err
	}
	return backend.ForkSessionRequest{
		SourceID: t.ID, AssistantTurnsFromEnd: fromEnd,
		ExpectedContent: messageDisplayContent(t.Messages[index]), Presentation: presentation,
	}, nil
}

func (a *desktop) forkConversation(t *conversation, index int) {
	if a.core == nil || a.win == nil || a.closing || a.quitReady || t == nil || t.Busy || t.deletingHistory ||
		t.uiState().CompactBusy || a.sessionDeleting[t.ID] || !forkReplyEligible(t, index) {
		return
	}
	request, err := makeForkRequest(t, index)
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	model, ref, reasoning := t.Model, modelIdentityCopy(t.ModelRef), t.Reasoning
	var child *backend.SubagentModelSelection
	if t.SubagentModel != nil {
		copy := *t.SubagentModel
		child = &copy
	}
	sequence := a.beginSessionNavigation()
	// Respect pending checkpoint writes and prevent a concurrent history
	// mutation from shifting the selected ordinal. The source stays open.
	t.deletingHistory, t.forkingHistory = true, true
	t.publishFooter()
	previous, done := a.persistTail, make(chan struct{})
	a.persistTail = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		s, err := a.core.ForkSession(request)
		indexRows, indexErr := a.core.ListSessionIndex()
		a.win.Update(func() {
			t.deletingHistory, t.forkingHistory = false, false
			t.publishFooter()
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if indexErr == nil {
				a.setSessionIndex(indexRows)
			}
			if !a.ownsSessionNavigation(sequence) {
				a.notify(locales.Text("已创建对话分支"))
				return
			}
			next := a.conversationFromSnapshot(s)
			next.Model, next.ModelRef, next.Reasoning, next.SubagentModel = model, ref, reasoning, child
			for _, m := range next.Messages {
				if isToolRecord(m) {
					normalizeToolMessage(m)
				}
				normalizeLoadedCancellation(m)
				prepareCompactionDisplay(m)
			}
			restoreRoundStats(next)
			a.showSession(next)
			a.focusValue().Set(next.ID)
			followLatest(next)
		})
	}()
}
