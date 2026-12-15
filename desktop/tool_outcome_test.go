// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestToolOutcomeSurvivesDisplayProjection(t *testing.T) {
	for _, name := range []string{"read", "ToolSearch", "ToolExec", "command"} {
		m := map[string]any{"role": "tool_call", "name": name, "status": "success", "result": map[string]any{"ok": true, "outcome": "partial", "data": map[string]any{"outcome": "succeeded", "output": "body"}}}
		if !retainMCPDisplaySummary(m) {
			retainReadDisplaySummary(m)
			retainLocalCommandSummary(m)
		}
		if got := toolState(m); got != "error" {
			t.Fatalf("%s lost authoritative outcome: %s, %+v", name, got, m)
		}
		retainSnapshotToolSummary(m)
		if toolState(m) != "error" {
			t.Fatalf("%s lost outcome on disk", name)
		}
	}
}

func TestCommandExitStatusUsesStructuredOutcome(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "session"}
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "cmd", "name": "command", "result": map[string]any{"ok": true, "outcome": "failed", "data": map[string]any{"exitCode": 2}}})
	if got := str(conv.Messages[0], "status"); got != "error" {
		t.Fatalf("nonzero exit reported as %q", got)
	}
}

// renderToolCards draws each message the way the transcript does, so a test can
// ask what a finished call left on screen.
func renderToolCards(a *desktop, conv *conversation) *ui.Tester {
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			rows := conv.cachedTranscriptRows()
			for i := range conv.Messages {
				a.messageRow(conv, i, rows)
			}
		})
	}, 700, 600)
	tt.Frame()
	return tt
}

// A cancelled call that still brought data shows its own card: the header
// already reports the cancellation, and the partial listing is the point.
func TestCancelledCallWithDataKeepsItsCard(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{ID: "cancel-body", Messages: []map[string]any{{
		"role": "tool_call", "name": "remote_read", "toolCallId": "read-1",
		"status": "success", "toolState": "tool:result",
		"args":   `{"alias":"dev","files":[{"path":"a.go"}]}`,
		"result": map[string]any{"outcome": "cancelled", "files": []any{map[string]any{"path": "partial.go"}}},
	}}}
	tt := renderToolCards(a, conv)
	defer tt.Close()
	if !tt.HasText("partial.go") {
		t.Fatalf("the cancelled read lost its tree: %v", tt.Texts())
	}
	if tt.HasText(locales.Text("用户已取消")) {
		t.Fatalf("a call with data was replaced by the bare notice: %v", tt.Texts())
	}
}

// Empty collections are not data either: a cancelled edit that brought no
// diff still gets the notice, not a blank card.
func TestCancelledCallWithEmptyPayloadShowsTheNotice(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{ID: "cancel-empty-edit", Messages: []map[string]any{{
		"role": "tool_call", "name": "edit", "toolCallId": "edit-empty",
		"status": "success", "toolState": "tool:result",
		"args":   `{"path":"a.go","oldText":"a","newText":"b"}`,
		"result": map[string]any{"outcome": "cancelled", "files": []any{}, "diff": ""},
	}}}
	tt := renderToolCards(a, conv)
	defer tt.Close()
	if !tt.HasText(locales.Text("用户已取消")) {
		t.Fatalf("an empty cancellation lost its notice: %v", tt.Texts())
	}
}

// Without data there is no card to draw, so the notice stands in for it.
func TestCancelledCallWithoutDataShowsTheNotice(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{ID: "cancel-empty", Messages: []map[string]any{{
		"role": "tool_call", "name": "fetch", "toolCallId": "fetch-1",
		"status": "success", "toolState": "tool:result",
		"args":   `{"url":"https://example.com"}`,
		"result": map[string]any{"outcome": "cancelled"},
	}}}
	tt := renderToolCards(a, conv)
	defer tt.Close()
	if !tt.HasText(locales.Text("用户已取消")) {
		t.Fatalf("an empty cancellation lost its notice: %v", tt.Texts())
	}
}

// A batch that moved some files and failed others is a failure by outcome, but
// its table names what moved and what did not; the error line alone forgot it.
func TestPartialTransferKeepsItsFileTable(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{ID: "transfer-partial", Messages: []map[string]any{{
		"role": "tool_call", "name": "remote_transfer", "toolCallId": "transfer-1",
		"status": "success", "toolState": "tool:result",
		"args": `{"alias":"dev","action":"upload","files":[{"localPath":"a.txt","remotePath":"/srv/a.txt"},{"localPath":"b.txt","remotePath":"/srv/b.txt"}]}`,
		"result": map[string]any{"action": "upload", "outcome": "partial", "files": []any{
			map[string]any{"localPath": "a.txt", "remotePath": "/srv/a.txt", "ok": true, "totalBytes": 12},
			map[string]any{"localPath": "b.txt", "remotePath": "/srv/b.txt", "error": "disk full"},
		}},
	}}}
	tt := renderToolCards(a, conv)
	defer tt.Close()
	if !tt.HasText("a.txt → /srv/a.txt") || !tt.HasText("b.txt → /srv/b.txt") {
		t.Fatalf("the partial transfer lost its table: %v", tt.Texts())
	}
}

func TestTransferProgressKeepsCallAndResult(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{ID: "progress"}
	const args = `{"alias":"dev","action":"download","files":[{"localPath":"a","remotePath":"/a"}]}`
	a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "one", "name": "remote_transfer", "args": args})
	update := map[string]any{"toolCallId": "one", "name": "remote_transfer", "transferBytes": int64(512), "transferTotal": int64(1024)}
	a.applyToolEvent(conv, "tool:update", update)
	m := conv.Messages[0]
	if len(conv.Messages) != 1 || str(m, "args") != args || num(m, "transferBytes") != 512 || num(m, "transferTotal") != 1024 || toolState(m) != "running" {
		t.Fatalf("progress: %+v", conv.Messages)
	}
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "one", "name": "remote_transfer", "result": map[string]any{"ok": true, "data": map[string]any{"totalBytes": 1024}}})
	a.applyToolEvent(conv, "tool:update", update)
	if toolState(m) != "success" || num(toolResult(m), "totalBytes") != 1024 {
		t.Fatalf("completion: %+v", m)
	}
}
