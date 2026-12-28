// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"errors"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/internal/chatgpt"
)

func TestOAuthDeletionRemovesAccountWhenReloadFails(t *testing.T) {
	v := oauthView{accounts: []chatgpt.Account{{ID: "one"}, {ID: "two"}}}
	v.finishDeletion("one", nil, errors.New("reload failed"), chatgpt.LogoutResult{LocalCleared: true, RemoteRevoked: true})
	if len(v.accounts) != 1 || v.accounts[0].ID != "two" {
		t.Fatalf("accounts after failed reload = %+v", v.accounts)
	}
}

func TestModelEditorReconcilesAfterAccountModelCleanup(t *testing.T) {
	keptDraft := backend.ModelConfig{ProviderName: "ChatGPT Official", Model: "kept", OAuthAccountID: "two"}
	kept := modelIdentity(keptDraft)
	a := &desktop{modelEdit: 2, modelPrevious: &kept}
	a.reconcileModelEditorAfterDeletion(backend.ConfigState{Models: []backend.ModelConfig{keptDraft}})
	if a.modelEdit != 0 || a.modelPrevious == nil {
		t.Fatalf("kept draft not reconciled: edit=%d previous=%v", a.modelEdit, a.modelPrevious)
	}

	removedDraft := backend.ModelConfig{ProviderName: "ChatGPT Official", Model: "removed", OAuthAccountID: "one"}
	removed := modelIdentity(removedDraft)
	removedCopy := removedDraft
	b := &desktop{modelEdit: 0, modelPrevious: &removed, modelBaseline: &removedCopy}
	b.reconcileModelEditorAfterDeletion(backend.ConfigState{Models: []backend.ModelConfig{keptDraft}})
	if b.modelEdit != -1 || b.modelPrevious != nil || b.modelBaseline != nil {
		t.Fatalf("deleted draft not cleared: edit=%d previous=%v baseline=%v", b.modelEdit, b.modelPrevious, b.modelBaseline)
	}
}

func TestOAuthDeletionUsesReloadedAccounts(t *testing.T) {
	v := oauthView{accounts: []chatgpt.Account{{ID: "one"}, {ID: "two"}}}
	reloaded := []chatgpt.Account{{ID: "three"}}
	v.finishDeletion("one", reloaded, nil, chatgpt.LogoutResult{LocalCleared: true})
	if len(v.accounts) != 1 || v.accounts[0].ID != "three" {
		t.Fatalf("accounts after reload = %+v", v.accounts)
	}
}
