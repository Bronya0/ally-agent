// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTerminalRejectsMissingLiteralWorkspaceWithoutTryingNeighbor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not support ordinary directory names ending in a space")
	}
	a := newIsolatedChatTestApp(t)
	plain := filepath.Join(t.TempDir(), "Project")
	// A neighboring ordinary file lets the old and new paths both fail
	// before launching the platform terminal.
	if err := os.WriteFile(plain, []byte("not a workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	literal := plain + " "
	err := a.OpenWorkspaceTerminalAt(WorkspacePathRequest{Workspace: literal})
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != literal {
		t.Fatalf("expected an error for the selected literal path, not the neighbor: %v", err)
	}
}

func TestAPIUsesExactAbsoluteWorkspaceForStorageFilterAndTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not support ordinary directory names ending in a space")
	}
	plain := filepath.Join(t.TempDir(), "Project")
	literal := plain + " "
	for _, root := range []string{plain, literal} {
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Role string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if request.Messages[len(request.Messages)-1].Role == "tool" {
			fmt.Fprint(w, subagentTextReply("created fixture"))
			return
		}
		fmt.Fprint(w, subagentToolCallReply("create", `{"path":"fixture.txt","content":"selected workspace"}`))
	})
	first := c.call("POST", "sessions", fmt.Sprintf(`{"workspace":%q}`, plain), 200)
	second := c.call("POST", "sessions", fmt.Sprintf(`{"workspace":%q}`, literal), 200)
	if got := second["workspace"]; got != literal {
		t.Fatalf("create changed the selected directory: %q", got)
	}
	for _, row := range []map[string]any{first, second} {
		found := c.call("GET", "sessions?indexOnly=true&workspace="+url.QueryEscape(row["workspace"].(string)), "", 200)["sessions"].([]any)
		if len(found) != 1 || found[0].(map[string]any)["id"] != row["id"] {
			t.Fatalf("workspace filter matched the neighboring directory: %v", found)
		}
	}
	path := "sessions/" + second["id"].(string)
	run := c.send(path, `{"message":"create the fixture file"}`)
	c.poll(path, run, "done")
	if got, err := os.ReadFile(filepath.Join(literal, "fixture.txt")); err != nil || string(got) != "selected workspace" {
		t.Fatalf("file not created in the selected directory: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(plain, "fixture.txt")); !os.IsNotExist(err) {
		t.Fatalf("neighboring workspace was modified: %v", err)
	}
}

func TestRuntimeOwnersKeepLiteralWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows normalizes trailing spaces in ordinary paths")
	}
	plain := filepath.Join(t.TempDir(), "Project")
	literal := plain + " "
	if err := os.Mkdir(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	if scheduledTaskWorkspaceUsable(literal) {
		t.Error("missing task workspace incorrectly matched its neighbor")
	}
	if err := os.Mkdir(literal, 0o700); err != nil {
		t.Fatal(err)
	}
	preview, err := writeHTMLPreview(literal, "<p>fixture</p>")
	if err != nil || filepath.Dir(preview) != filepath.Join(literal, ".tmp", "preview") {
		t.Errorf("preview destination: %q, %v", preview, err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".tmp")); !os.IsNotExist(err) {
		t.Error("preview touched neighboring workspace")
	}
	cfg := ConfigState{Workspace: literal}
	if got, err := serviceWorkspace(cfg); err != nil || got != literal {
		t.Errorf("service owner = %q, %v", got, err)
	}
	if normalizeWorkspaceKey(literal) == normalizeWorkspaceKey(plain) {
		t.Error("workspace keys must be distinct")
	}
	if got := toolWorkspace(withToolWorkspace(t.Context(), literal)); got != literal {
		t.Errorf("lost distinct tool workspace: %q", got)
	}
	a := newIsolatedChatTestApp(t)
	_, marker := a.beginWorkspaceHandoff(ChatRequest{SessionID: "one"}, cfg, "r1", true)
	cfg.Workspace = plain
	_, other := a.beginWorkspaceHandoff(ChatRequest{SessionID: "two"}, cfg, "r2", true)
	if marker == "" || other == "" || marker == other {
		t.Error("distinct projects should not share conversation handoffs")
	}
	record := sessionHandoffRecord{Workspace: literal, SourceSessionID: "one", Content: "prior conversation"}
	if record.contentForWorkspace(literal) != record.Content || record.contentForWorkspace(plain) != "" {
		t.Error("cannot restore the handoff for the exact workspace")
	}
	if err := a.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.stopScheduledTaskManager)
	body := fmt.Sprintf(`{"name":"future","command":"echo fixture","schedule":"24h","workspace":%q}`, literal)
	rec, payload := apiRequest(t, a.apiMux(), "POST", "/api/v1/tasks", "", body)
	if got := apiRequireOK(t, rec, payload)["workspace"]; got != literal {
		t.Errorf("scheduled task assigned to %q instead of %q", got, literal)
	}
	a.stopScheduledTaskManager()
	if err := os.Rename(literal, literal+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := a.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	if got := a.ListScheduledTasks(); len(got) != 1 || got[0].Workspace != literal || got[0].LastStatus != "invalid" || got[0].NextRunAt != 0 {
		t.Errorf("restore must not move a missing task to the neighboring project: %+v", got)
	}
}
