// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"testing"
)

func TestSessionWorkspaceOverrideFollowsIndexWrites(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	if err := app.SaveSessionIndex(SessionIndexEntry{ID: "s1", Title: "one", Workspace: "/first"}); err != nil {
		t.Fatal(err)
	}
	if override, ok := app.lookupSessionWorkspaceOverride("s1"); !ok || override.workspace != "/first" {
		t.Fatalf("first lookup = %+v, %v; want /first", override, ok)
	}

	// A footer poll right after a save must already see the new workspace: the
	// cache is keyed by what changed the index, not by how long ago it read.
	if err := app.SaveSessionIndex(SessionIndexEntry{ID: "s1", Title: "one", Workspace: "/second", ExtraRoots: []string{"/extra"}}); err != nil {
		t.Fatal(err)
	}
	override, ok := app.lookupSessionWorkspaceOverride("s1")
	if !ok || override.workspace != "/second" || len(override.extraRoots) != 1 || override.extraRoots[0] != "/extra" {
		t.Fatalf("lookup after save = %+v, %v; want /second with /extra", override, ok)
	}
	if _, ok := app.lookupSessionWorkspaceOverride("missing"); ok {
		t.Fatal("an unknown session resolved to an override")
	}
}

func TestSessionWorkspaceOverrideReadsDuplicateAndExternalRecords(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	path := app.sessionIndexPath()
	older := `[{"id":"dup","title":"old","workspace":"/old","updatedAt":10},` +
		`{"id":"dup","title":"new","workspace":"/new","extraRoots":["/x"],"updatedAt":20},` +
		`{"id":"  ","workspace":"/blank","updatedAt":30}]`
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	override, ok := app.lookupSessionWorkspaceOverride("dup")
	if !ok || override.workspace != "/new" || len(override.extraRoots) != 1 {
		t.Fatalf("duplicate records = %+v, %v; want the newest record", override, ok)
	}

	// An index edited on disk, with no write from this process, still has to
	// reach the next poll.
	edited := `[{"id":"dup","title":"edited","workspace":"/edited-on-disk","updatedAt":40}]`
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if override, ok := app.lookupSessionWorkspaceOverride("dup"); !ok || override.workspace != "/edited-on-disk" {
		t.Fatalf("lookup after an external edit = %+v, %v; want /edited-on-disk", override, ok)
	}
}
