// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"context"
	"path/filepath"
	"slices"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Other tabs can persist while the user is looking at an empty composer. Do
// not restart its snapshot reads for updates outside the primary workspace.
func sameOpeningIndex(workspace string, before, after []backend.SessionIndexEntry) bool {
	root := filepath.Clean(workspace)
	inWorkspace := func(e backend.SessionIndexEntry) bool {
		return e.HasSnapshot && filepath.Clean(e.Workspace) == root
	}
	for {
		i, j := slices.IndexFunc(before, inWorkspace), slices.IndexFunc(after, inWorkspace)
		if i < 0 || j < 0 {
			return i == j
		}
		x, y := &before[i], &after[j]
		if x.ID != y.ID || x.FirstPrompt != y.FirstPrompt || x.CreatedAt != y.CreatedAt || x.UpdatedAt != y.UpdatedAt {
			return false
		}
		before, after = before[i+1:], after[j+1:]
	}
}

func (a *desktop) workspacePrompts(t *conversation, load func(context.Context, string) []string, send func(string)) {
	workspace := t.Workspace
	owns := func() bool {
		return a.ready && !a.closing && !a.prefs.DisableWorkspacePrompts && a.page == "chat" &&
			a.current() == t && t.Workspace == workspace && len(t.Messages) == 0
	}
	activity, draft := t.activityValue(), t.draftValue()
	a.viewRegion("workspace-prompts", func() {
		if !owns() {
			return
		}
		ui.Show(func() bool {
			v := activity.Get()
			return !v.busy && !v.compact && v.retry == nil && len(t.Messages) == 0
		}, func() {
			// The mounted branch owns this read: replacing the index, leaving
			// the tab or disabling suggestions cancels it and drops late results.
			prompts := ui.NewAsync(nil, func(ctx context.Context, _ struct{}) ([]string, error) {
				return load(ctx, workspace), nil
			})
			// Keep the results while typing, not the buttons. Clearing a
			// draft should not hit the disk or remount the text editor.
			ui.Show(func() bool {
				v := activity.Get()
				return !v.attachmentLoading && v.attachments == 0 && draft.Get() == "" &&
					len(prompts.Get()) > 0 && owns()
			}, func() {
				workspacePromptRow(prompts.Peek(), func(text string) {
					// A busy send would inject into an existing run. Recheck
					// here even if an event beat the visibility bindings.
					if owns() && blankTab(t) && draft.Peek() == "" && t.uiState().Retry == nil {
						send(text)
					}
				})
			})
		})
	})
}

func workspacePromptRow(items []string, send func(string)) {
	ui.Row().Key("opening-prompts").Style(style.Width(style.Fill), style.MinWidth(0),
		style.Gap(gapInline), style.Wrap(true), style.Padding(0, 0, gapTight)).Children(func() {
		var labels []string
		for i, text := range items[:min(3, len(items))] {
			// Only the native single-line text layout may shorten the display.
			// Different prompts may share a prefix but are separate actions.
			if slices.Contains(labels, text) {
				continue
			}
			labels = append(labels, text)
			tip := locales.Text("发送消息") + " · " + text
			b, label := uikit.ButtonWithOptions(i, text, uikit.ButtonSecondary, true, nil, uikit.ActionOptions{Round: true})
			label.Style(style.FontSize(fsSmall), style.MinWidth(0))
			b.Label(tip).Style(style.MinWidth(0), style.MaxWidth(style.Percent(100)), style.Padding(0, 12))
			uikit.Tooltip(b, tip).OnClick(func() {
				if b.Valid() {
					send(text)
				}
			})
		}
	})
}
