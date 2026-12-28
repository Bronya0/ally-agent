package desktop

import (
	"encoding/json"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
)

func TestToolFailureKeepsPurposeAndDiagnostic(t *testing.T) {
	const diagnostic = "oldText not found; check the file and retry"
	tt := compactToolView(&desktop{prefs: defaultPrefs()}, map[string]any{
		"name": "edit", "toolCallId": "failed-edit", "status": "error", "purpose": "Apply the edit",
		"result": map[string]any{"error": diagnostic, "ok": false},
	})
	t.Cleanup(tt.Close)
	if !tt.HasText(diagnostic) || !tt.HasText("Apply the edit") {
		t.Fatalf("failure hid its explanation: %v", tt.Texts())
	}
}

func TestToolWarningsDistinguishDeleteFromFailedEdit(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	for _, name := range []string{"delete", "remote_delete_path"} {
		if a.toolNameInk(name) != s.Palette.Danger || a.toolCallIconInk(name, "success") != s.Palette.Danger {
			t.Errorf("%s lost its destructive action warning", name)
		}
	}
	if a.toolNameInk("edit") != a.currentPalette().accent || a.toolCallIconInk("edit", "success") != a.toolNameInk("edit") || a.toolCallIconInk("edit", "error") != s.Palette.Danger {
		t.Fatal("only a failed edit should mark its icon as dangerous")
	}
}

func TestToolErrorIsSingleLineWithoutChangingContext(t *testing.T) {
	errorText := "[E_BAD_ARGS] Invalid arguments for edit:\nchanges[1]: unsupported parameter oldText_dup\n" + strings.Repeat("supported: newText, oldText, replaceAll; ", 25)
	msg := map[string]any{
		"role": "tool_call", "name": "edit", "toolCallId": "edit-error", "status": "error",
		"args": `{"path":"ApiProbe-mono/AGENTS.md","changes":[{"oldText_dup":"old","newText":"new"}]}`,
		"body": errorText, "error": errorText,
		"result": map[string]any{"errorCode": "E_BAD_ARGS", "error": errorText},
	}
	before, _ := json.Marshal(msg)
	a := &desktop{prefs: defaultPrefs()}
	tt := compactToolView(a, msg)
	t.Cleanup(tt.Close)
	line, ok := tt.Find(strings.Join(strings.Fields(errorText), " "))
	if !ok || line.H > 22 || line.W > 900-48 {
		t.Fatalf("tool error is not constrained to one line: %v", line)
	}
	if _, duplicate := tt.Find("E_BAD_ARGS"); duplicate {
		t.Fatal("standalone error code duplicates the message")
	}
	after, _ := json.Marshal(msg)
	if string(before) != string(after) {
		t.Fatal("error presentation changed the tool message or model context")
	}
}

func TestToolBranchColors(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	ink := a.secondaryInk()
	if branchIconInk(ink, false) != ink || branchIconInk(ink, true) != s.Palette.Danger {
		t.Fatal("unexpected child icon colors")
	}
	for _, tc := range []struct {
		file map[string]any
		want s.Color
	}{
		{map[string]any{"ok": true}, ink},
		{map[string]any{"skipped": true}, s.Palette.TextMuted},
		{map[string]any{"ok": false}, s.Palette.Danger},
	} {
		if _, got := transferFileStatus(tc.file, ink); got != tc.want {
			t.Fatalf("wrong status color for %v", tc.file)
		}
	}
}
