package desktop

import (
	backend "ally-dev/internal/app"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSSHTestDraftUsesEditedConnection(t *testing.T) {
	draft := backend.SSHServerNode{ID: "saved", Host: "new-host", Username: "new-user", AuthType: "password", Password: "new-secret", Port: 22}
	got, ok := sshTestDraft(draft, 2222)
	if !ok || got.ID != "" || got.Host != draft.Host || got.Username != draft.Username || got.Password != draft.Password || got.Port != 2222 {
		t.Fatalf("wrong test connection: %+v", got)
	}
	for _, port := range []float64{0, 65536, 22.5, math.NaN()} {
		if _, ok := sshTestDraft(draft, port); ok {
			t.Fatalf("accepted invalid port %v", port)
		}
	}
}

func TestSSHAsyncCompletionCannotOverwriteNewerDraft(t *testing.T) {
	a := &desktop{}
	a.openSSHEditor("", "")
	first := a.sshF.editorSnapshot()
	a.openSSHEditor("", "second")
	second := a.sshF.editorSnapshot()
	saved := backend.SSHServerNode{ID: "saved-id", Group: "first"}
	if a.sshF.applySavedEditor(first, saved) || !a.sshF.EditorOpen.Peek() || a.sshF.editorSnapshot() != second {
		t.Fatal("previous save closed or changed the newer editor")
	}
	tested, _ := sshTestDraft(a.sshF.Draft, a.sshF.Port)
	a.sshF.EditorTestBusy.Set(true)
	a.sshF.Port = 2222
	if a.sshF.finishEditorTest(second.seq, tested) || a.sshF.EditorTestBusy.Peek() {
		t.Fatal("stale test result applied or left the test action busy")
	}
	if a.sshF.applySavedEditor(second, saved) || !a.sshF.EditorOpen.Peek() || a.sshF.Port != 2222 || a.sshF.Draft.ID != "saved-id" {
		t.Fatal("same-editor edits made during save did not survive as an edit of the committed node")
	}
	if !a.sshF.applySavedEditor(a.sshF.editorSnapshot(), saved) || a.sshF.EditorOpen.Peek() {
		t.Fatal("unchanged saved draft did not close")
	}
}

func TestSSHAuthCanonicalID(t *testing.T) {
	a := &desktop{sshServers: []backend.SSHServerNode{{ID: "node-id", Alias: "dev", Host: "example.invalid", Username: "user", Port: 22}}}
	a.sshF.AuthOpen.Set(true)
	a.sshF.AuthReady = true
	a.sshF.AuthWorkspace = t.TempDir()
	// GetWorkspaceAllowedServers returns stable IDs, just as loadSSHAuth stores.
	a.sshF.AuthDraft = map[string]bool{"node-id": true}
	tt := ui.NewTester(func() { a.sshAuthDialog() }, 900, 700)
	if err := tt.Click("dev"); err != nil {
		t.Fatal(err)
	}
	check, ok := tt.AccessByRole(ui.RoleCheckBox, "dev")
	if !ok || check.Checked || a.sshF.AuthDraft["node-id"] {
		t.Fatal("row click did not update both the checkbox and its stable-ID grant")
	}
}

func TestSSHAuthLoadingCannotCommitOldDraft(t *testing.T) {
	a := &desktop{}
	a.sshF.AuthOpen.Set(true)
	a.sshF.AuthWorkspace = "new-workspace"
	a.sshF.AuthDraft = map[string]bool{"old-node": true}
	// No backend is needed: both calls must stop before queuing any write.
	a.commitSSHAuth("new-workspace")
	a.sshF.AuthReady = true
	a.commitSSHAuth("old-workspace")
	if a.sshAuthTail != nil || len(a.sshAllowed) != 0 {
		t.Fatal("an unready or mismatched draft changed grants")
	}
	a.sshF.AuthReady = false
	tt := ui.NewTester(func() { a.sshAuthDialog() }, 900, 700)
	if err := tt.Click("关闭 SSH 授权"); err != nil {
		t.Fatal(err)
	}
	if a.sshF.AuthOpen.Peek() || a.sshAuthTail != nil {
		t.Fatal("closing a loading dialog submitted stale grants")
	}
}

func TestSSHAuthSavesInOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a := &desktop{core: backend.NewApp()}
	if err := a.core.SaveSSHServer(backend.SSHServerNode{Alias: "dev", Host: "example.invalid", Username: "user", Description: "test"}); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	node, _ := a.core.GetSSHServer("dev")
	blocked := make(chan struct{})
	a.sshAuthTail = blocked
	ids := []string{node.ID}
	first := a.queueSSHAuthSave(workspace, ids)
	second := a.queueSSHAuthSave(workspace, nil)
	select {
	case <-first:
		t.Fatal("save skipped its predecessor")
	default:
	}
	close(blocked)
	for _, result := range []<-chan error{first, second} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("queued authorization save did not finish")
		}
	}
	if a.core.IsServerAuthorizedForWorkspace(workspace, node.ID) {
		t.Fatal("older grant overwrote the later revocation")
	}
}

func TestSSHNodeSnapshotRefreshesMountedList(t *testing.T) {
	old := backend.SSHServerNode{ID: "old-id", Alias: "old-alias", Host: "old.example.invalid", Username: "user", Port: 22}
	a := &desktop{ready: true, page: "ssh", prefs: defaultPrefs(), sshServers: []backend.SSHServerNode{old}}
	tt := ui.NewTester(a.view, 1000, 700)
	t.Cleanup(tt.Close)
	if !tt.HasExactText(old.Host) {
		t.Fatal("the initial SSH node is missing")
	}
	renamed := old
	renamed.Host = "new.example.invalid"
	a.publishSSHState([]backend.SSHServerNode{renamed}, nil)
	tt.Frame()
	if tt.HasExactText(old.Host) || !tt.HasExactText(renamed.Host) {
		t.Fatal("the mounted SSH list did not update after an edit")
	}
	a.publishSSHState(nil, nil)
	tt.Frame()
	if tt.HasExactText(renamed.Host) {
		t.Fatal("the mounted SSH list still contains the deleted node")
	}
}

func TestSSHAuthSearchFiltersWithinAllowedGroup(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), sshServers: []backend.SSHServerNode{
		{ID: "1", Alias: "east", Description: "Index", Group: " team "},
		{ID: "2", Alias: "west", Description: "Index", Group: "team"},
		{ID: "3", Alias: "south", Group: "team"},
		{ID: "4", Alias: "north", Description: "Index"},
	}}
	a.sshF.AuthDraft = map[string]bool{"1": true, "3": true, "4": true}
	a.sshF.AuthGroup = "team"
	tt := ui.NewTester(func() { a.sshAuthResults(" INDEX ", true) }, 800, 500)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("east") || tt.HasExactText("west") || tt.HasExactText("south") || tt.HasExactText("north") {
		t.Fatalf("unexpected filtered servers: %v", tt.Texts())
	}
}

func TestSSHAuthRefreshKeepsFilteringAndGrantDraft(t *testing.T) {
	const label = "搜索服务器"
	root := t.TempDir()
	compass := backend.SSHServerNode{ID: "compass", Alias: "compass", Host: "first.example.invalid", Username: "user", Port: 22}
	atlas := backend.SSHServerNode{ID: "atlas", Alias: "atlas", Host: "atlas.example.invalid", Username: "user", Port: 22}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs()}
	a.sshF.AuthWorkspace = root
	a.sshF.AuthOpen.Set(true)
	tt := ui.NewTester(a.view, 1000, 760)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("正在读取工作区授权…") {
		t.Fatal("an unopened grant snapshot should show the loading panel")
	}
	a.publishSSHState([]backend.SSHServerNode{compass, atlas}, map[string][]string{root: {compass.ID}})
	tt.Frame()
	if !a.sshF.AuthReady || !tt.HasExactText(compass.Alias) {
		t.Fatal("the initial snapshot did not replace loading with the available servers")
	}
	if err := tt.Click(compass.Alias); err != nil {
		t.Fatal(err)
	}
	if a.sshF.AuthDraft[compass.ID] {
		t.Fatal("fixture could not stage a local revocation")
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	for _, key := range "com" {
		tt.Type(string(key))
		tt.Frame()
	}
	renamed := compass
	renamed.Alias = "compass-new"
	renamed.Host = "latest.example.invalid"
	a.publishSSHState([]backend.SSHServerNode{renamed, atlas}, map[string][]string{root: {compass.ID, atlas.ID}})
	tt.Frame()
	for _, key := range "pass" {
		tt.Type(string(key))
		tt.Frame()
	}
	if a.sshF.AuthSearch.Peek() != "compass" || !tt.Focused(label) {
		t.Fatalf("refresh interrupted typing: query=%q focused=%t", a.sshF.AuthSearch.Peek(), tt.Focused(label))
	}
	// Tester.Texts also includes the input's current value. Check the row
	// controls by role and name, so the search term itself is not mistaken
	// for a stale server result.
	renamedCheck, renamedShown := tt.AccessByRole(ui.RoleCheckBox, renamed.Alias)
	_, oldShown := tt.AccessByRole(ui.RoleCheckBox, compass.Alias)
	_, atlasShown := tt.AccessByRole(ui.RoleCheckBox, atlas.Alias)
	if !renamedShown || renamedCheck.Offscreen || renamedCheck.Checked || oldShown || atlasShown ||
		!tt.HasExactText(renamed.Username+"@"+renamed.Host+":22") {
		t.Fatalf("refreshed server results did not follow the current search: %v", tt.Texts())
	}
	if a.sshF.AuthDraft[compass.ID] || !a.sshF.AuthDraft[atlas.ID] {
		t.Fatal("refresh should retain the draft revocation while incorporating unrelated new grants")
	}
}
