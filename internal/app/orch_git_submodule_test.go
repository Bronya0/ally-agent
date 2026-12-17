// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetGitDiffKeepsSubmoduleChangesWithConfiguredDisplay(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	runGitTestCommand(t, root, "init", "-q")
	sub := filepath.Join(root, "library")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, sub, "init", "-q")
	commit := func(repo, msg string) {
		t.Helper()
		runGitTestCommand(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", msg)
	}
	commit(sub, "first library version")
	runGitTestCommand(t, root, "add", "--", "library")
	commit(root, "parent baseline")
	commit(sub, "new library version")
	runGitTestCommand(t, root, "add", "--", "library")

	for _, mode := range []string{"short", "log", "diff"} {
		runGitTestCommand(t, root, "config", "diff.submodule", mode)
		got := newIsolatedTestApp(t).GetGitDiff(root, "")
		if got.Error != "" || len(got.Files) != 1 || got.Files[0].Path != "library" ||
			!strings.Contains(got.Files[0].Diff, "-Subproject commit ") ||
			!strings.Contains(got.Files[0].Diff, "+Subproject commit ") {
			t.Errorf("Git submodule config %q hid the changed revision: %+v", mode, got)
		}
	}
}
