// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSuggestionToolWithProviderCapitalizationIsClickable(t *testing.T) {
	const suggestion = "Review the changed files"
	a := &desktop{}
	tab := &conversation{ID: "provider-suggestion"}
	tool := map[string]any{
		"toolCallId": "suggestion", "name": "Suggest", "status": "success",
		"result": map[string]any{"items": []any{suggestion}},
	}
	tab.Messages = []map[string]any{tool}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.toolCard(tab, 0, tool)
	}, 500, 250)
	t.Cleanup(tt.Close)
	if err := tt.Click(suggestion); err != nil {
		t.Fatal(err)
	}
	if got := tab.draftValue().Peek(); got != suggestion {
		t.Fatalf("suggestion click set draft %q, want %q", got, suggestion)
	}
}
