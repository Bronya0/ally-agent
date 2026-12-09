// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSubagentModelPickerIsolatesConversations(t *testing.T) {
	model := backend.ModelConfig{ProviderName: "provider", Model: "model", ReasoningEffort: "low"}
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{model}}, prefs: uiPrefs{RecentSubagentModels: []string{modelOption(model)}}}
	first := &conversation{Model: modelOption(model), Reasoning: "medium"}
	second := &conversation{Model: first.Model, Reasoning: first.Reasoning}
	window := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.modelSelector(first)
	}, 640, 480)
	click := func(label string) {
		t.Helper()
		if err := window.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("provider · model")
	window.Key(0, ui.KeyHome)
	window.Key(0, ui.KeyRight)
	window.Key(0, ui.KeyEnter)
	click("model provider")
	if first.SubagentModel == nil || first.SubagentModel.Model != modelIdentity(model) || first.SubagentModel.ReasoningEffort != "low" {
		t.Fatalf("child choice = %+v", first.SubagentModel)
	}
	click("provider · model")
	click(locales.Text("子代理"))
	window.Key(0, ui.KeyHome)
	window.Key(0, ui.KeyDown) // Follow main agent.
	window.Key(0, ui.KeyDown) // Reasoning effort.
	window.Key(0, ui.KeyRight)
	click("high")
	if first.SubagentModel.ReasoningEffort != "high" || first.Reasoning != "medium" || second.SubagentModel != nil || second.Reasoning != "medium" || len(a.prefs.RecentModels) != 0 {
		t.Fatalf("child choice leaked into the main model or another conversation: %+v", first.SubagentModel)
	}
	if restored := a.freshConversation(t.TempDir()); restored.SubagentModel == nil || *restored.SubagentModel != *first.SubagentModel {
		t.Fatalf("new conversation did not read the saved child choice: %+v", restored.SubagentModel)
	}
	first.uiState().ModelOpen = false
	window.Frame()
	click("provider · model")
	click(locales.Text("子代理"))
	click(locales.Text("跟随主代理"))
	if first.SubagentModel != nil || a.config.LastSubagentModel != nil || first.Reasoning != "medium" {
		t.Fatal("follow did not clear only the child's choice")
	}
}

func TestSubagentDefaultWhileWritesArePending(t *testing.T) {
	a := &desktop{}
	workspace := t.TempDir()
	independent := &backend.SubagentModelSelection{Model: backend.ModelIdentity{Model: "child"}, ReasoningEffort: "high"}
	first := &subagentModelWrite{selection: independent}
	a.pendingSubagentModel = first
	beforeSave := a.freshConversation(workspace)
	if got := beforeSave.SubagentModel; got == nil || *got != *independent {
		t.Fatalf("a new conversation opened before save should inherit the choice, got %+v", got)
	}

	follow := &subagentModelWrite{}
	a.pendingSubagentModel = follow
	a.finishSubagentModelWrite(first, nil)
	if got := a.freshConversation(workspace).SubagentModel; got != nil {
		t.Fatalf("a completed older write overrode the pending follow choice: %+v", got)
	}
	a.finishSubagentModelWrite(follow, errors.New("write failed"))
	if got := a.freshConversation(workspace).SubagentModel; got == nil || *got != *independent {
		t.Fatalf("a failed write did not restore the saved default for new conversations: %+v", got)
	}
}
