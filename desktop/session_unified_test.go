// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
)

func TestUnifiedSessionRestoresDesktopWithoutModelHistory(t *testing.T) {
	writer, _ := desktopExtraRootsTestApp(t)
	const imageRef = "pasted-image.png"
	const answer = "The restored assistant answer."
	const draft = "An unsent follow-up."
	chat := &conversation{
		ID: "desktop-only", Workspace: t.TempDir(), Title: "Desktop recovery",
		Messages: []map[string]any{
			{"role": "user", "content": "A pasted screenshot", "attachments": attachmentDisplayRows([]backend.AttachmentInput{
				{ID: "attachment", Name: "Screenshot.png", Type: "image/png", Kind: "image", ImageRef: imageRef},
			})},
			{"role": "assistant", "content": answer, "roundStats": map[string]any{"durationMs": 2000, "inputTokens": 70, "outputTokens": 20}},
		},
	}
	chat.setDraft(draft)
	chat.uiState().agents.publish(map[string]any{
		"role": "subagent", "subId": "child", "subagentRole": "Reviewer",
		"status": "completed", "summary": "Saved child report",
	})
	saved, err := snapshotForPersistence(chat)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.core.SaveSession(saved); err != nil {
		t.Fatal(err)
	}

	// Reopen from disk with a fresh application, no model configuration, and
	// no provider request/checkpoint for this session.
	reader := &desktop{core: backend.NewApp(), prefs: defaultPrefs()}
	loaded, err := reader.core.LoadSession(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopened := reader.conversationFromSnapshot(loaded)
	restoreRoundStats(reopened)
	if reopened.Title != chat.Title || reopened.Workspace != chat.Workspace || snapshot(reopened).Draft != draft {
		t.Fatalf("metadata or unsent draft lost: %#v", snapshot(reopened))
	}
	if len(reopened.Messages) != 2 || str(reopened.Messages[0], "content") != "A pasted screenshot" || str(reopened.Messages[1], "content") != answer {
		t.Fatalf("desktop-only transcript lost: %#v", reopened.Messages)
	}
	attachments := list(reopened.Messages[0], "attachments")
	if len(attachments) != 1 {
		t.Fatalf("pasted image lost: %#v", attachments)
	}
	image, ok := attachments[0].(map[string]any)
	if !ok || str(image, "imageRef") != imageRef || str(image, "name") != "Screenshot.png" || str(image, "dataUrl") != "" {
		t.Fatalf("pasted image reference or display metadata lost: %#v", attachments[0])
	}
	stat := reopened.uiState().Round[1]
	if stat == nil || !stat.Done || stat.DurationMS != 2000 || stat.InputTokens != 70 || stat.OutputTokens != 20 {
		t.Fatalf("round stats lost: %#v", stat)
	}
	if child := reopened.uiState().agents.item("child"); child == nil || str(child.data.peek(), "summary") != "Saved child report" {
		t.Fatal("detached child report lost")
	}
}
