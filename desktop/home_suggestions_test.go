// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"context"
	"testing"
	"testing/synctest"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestWorkspacePromptsClickOnlySendsOriginalToBlankOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tab := &conversation{ID: "tab", Workspace: "/Projects/App"}
		a := &desktop{ready: true, page: "chat", tabs: []*conversation{tab, {ID: "other", Workspace: tab.Workspace}}}
		const prompt = "git pull  更新仓库，然后看看本地未提交的变更"
		var loads int
		var sent []string
		tt := ui.NewTester(func() {
			ui.Current().DisableAnimations()
			a.workspacePrompts(tab, func(context.Context, string) []string {
				loads++
				return []string{prompt, "你好"}
			}, func(text string) { sent = append(sent, text) })
		}, 700, 130)
		defer tt.Close()
		synctest.Wait()
		tt.Frame()
		click := func() {
			t.Helper()
			if err := tt.Click(locales.Text("发送消息") + " · " + prompt); err != nil {
				t.Fatal(err)
			}
		}
		// Stale events can arrive before the next frame or activity publish.
		a.active = 1
		click()
		a.active = 0
		tab.Workspace = "/Projects/app"
		click()
		tab.Workspace = "/Projects/App"
		tab.Busy = true
		click()
		tab.Busy = false
		tab.PendingAttachments = []backend.AttachmentInput{{Name: "sample"}}
		click()
		tab.PendingAttachments = nil
		tab.Draft = "keep"
		click()
		tab.setDraft("keep")
		tt.Frame()
		if tt.HasExactText("你好") || len(sent) != 0 || tab.Draft != "keep" {
			t.Fatalf("unexpected prompt with pending work: sent %v draft %q", sent, tab.Draft)
		}
		tab.setDraft("")
		tt.Frame()
		click()
		if loads != 1 || len(sent) != 1 || sent[0] != prompt {
			t.Fatalf("loads=%d sent=%q, want one load and the complete opening", loads, sent)
		}
	})
}

func TestWorkspacePromptsDropStaleHistoryAndStopWhenDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tab := &conversation{ID: "tab", Workspace: "/Projects/App"}
		a := &desktop{ready: true, page: "chat", tabs: []*conversation{tab}}
		var calls int
		var first context.Context
		tt := ui.NewTester(func() {
			a.workspacePrompts(tab, func(ctx context.Context, workspace string) []string {
				calls++
				if calls == 1 {
					first = ctx
					<-ctx.Done()
					return []string{"stale"}
				}
				return []string{workspace}
			}, nil)
		}, 420, 120)
		defer tt.Close()
		synctest.Wait()
		a.setSessionIndex([]backend.SessionIndexEntry{{ID: "x", Workspace: "/Projects/app", FirstPrompt: "stale", HasSnapshot: true}})
		tt.Frame()
		synctest.Wait()
		if first == nil || first.Err() != nil || calls != 1 {
			t.Fatal("a different workspace restarted the read")
		}
		a.setSessionIndex([]backend.SessionIndexEntry{{ID: "y", Workspace: tab.Workspace, FirstPrompt: "new", HasSnapshot: true}})
		tt.Frame()
		synctest.Wait()
		tt.Frame()
		if first.Err() == nil || calls != 2 || !tt.HasExactText(tab.Workspace) || tt.HasExactText("stale") {
			t.Fatalf("previous read leaked or new read was lost: calls=%d items=%v", calls, tt.Texts())
		}
		a.prefs.DisableWorkspacePrompts = true
		a.touchUI("workspace-prompts")
		tt.Frame()
		synctest.Wait()
		if tt.HasExactText(tab.Workspace) || calls != 2 {
			t.Fatal("disabled suggestions displayed or loaded another prompt")
		}
	})
}
