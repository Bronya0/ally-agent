// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGetGitDiffFollowsStatusRenames(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	runGitTestCommand(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "original.txt"), []byte("line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "add", "original.txt")
	runGitTestCommand(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	runGitTestCommand(t, root, "mv", "original.txt", "renamed.txt")
	app := newIsolatedTestApp(t)
	got := app.GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 1 || got.Files[0].Status != "renamed" ||
		!strings.Contains(got.Files[0].Diff, "rename from original.txt") {
		t.Fatalf("lost default rename: %+v", got)
	}

	runGitTestCommand(t, root, "config", "status.renames", "false")
	got = app.GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 2 || got.Files[0].Status != "deleted" || got.Files[1].Status != "added" ||
		!strings.Contains(got.Files[0].Diff, "-line") || !strings.Contains(got.Files[1].Diff, "+line") {
		t.Errorf("status.renames=false should show both halves: %+v", got)
	}

	// RD is displayed as deleted, but still has a staged rename.
	if err := os.Remove(filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "config", "diff.renames", "false")
	runGitTestCommand(t, root, "config", "status.renames", "true")
	got = app.GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 1 || !strings.Contains(got.Files[0].Diff, "rename from original.txt") ||
		!strings.Contains(got.Files[0].Diff, "-line") {
		t.Errorf("lost staged rename or unstaged deletion: %+v", got)
	}
}

func TestGetGitDiffPreservesRootWhitespace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces in directory names")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "project ")
	sub := filepath.Join(root, "src")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "add", "file.txt")
	app := newIsolatedTestApp(t)
	for _, got := range []GitDiffResult{app.GetGitDiff(sub, ""), app.GetGitDiff(parent, "project ")} {
		if got.Error != "" || len(got.Files) != 1 || !strings.Contains(got.Files[0].Diff, "+line") {
			t.Errorf("lost diff at root with trailing whitespace: %+v", got)
		}
	}
}

func TestGetGitDiffReadsLiteralUntrackedWhitespacePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces in filenames")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	runGitTestCommand(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, " "), []byte("literal"), 0600); err != nil {
		t.Fatal(err)
	}
	got := newIsolatedTestApp(t).GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 1 || got.Files[0].Path != " " ||
		got.Files[0].Error != "" || !strings.Contains(got.Files[0].Diff, "+literal") {
		t.Fatalf("whitespace-only file must not resolve to the repository root: %+v", got)
	}
}

func TestGetGitDiffSeparatesGitDiagnostics(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	runGitTestCommand(t, root, "init", "-q")
	runGitTestCommand(t, root, "symbolic-ref", "HEAD", "refs/heads/fresh")
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "add", "note.txt")
	// Force diagnostics on every command, including rev-parse and status -z.
	t.Setenv("GIT_TRACE", "1")
	got := newIsolatedTestApp(t).GetGitDiff(root, "")
	if got.Error != "" || got.Branch != "fresh" || len(got.Files) != 1 || got.Files[0].Path != "note.txt" ||
		!strings.Contains(got.Files[0].Diff, "+text") || strings.Contains(got.Files[0].Diff, "trace:") {
		t.Fatalf("git diagnostics mixed into structured output: %+v", got)
	}
}

func TestGetGitDiffUntrackedSymlinkShowsLinkText(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	runGitTestCommand(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("other file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got := newIsolatedTestApp(t).GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 2 || got.Files[0].Path != "link" || got.Files[0].Error != "" ||
		!strings.Contains(got.Files[0].Diff, "new file mode 120000") || !strings.Contains(got.Files[0].Diff, "+target.txt\n") ||
		strings.Contains(got.Files[0].Diff, "other file") || got.Files[0].Added != 1 {
		t.Fatalf("expected the link as Git tracks it, not its referent: %+v", got)
	}
}

func TestGitQueriesDoNotConfuseNeighborWorkspaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces in directory names")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	parent := t.TempDir()
	initRepo := func(name, branch, content string) string {
		t.Helper()
		root := filepath.Join(parent, name)
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		runGitTestCommand(t, root, "init", "-q")
		runGitTestCommand(t, root, "symbolic-ref", "HEAD", "refs/heads/"+branch)
		if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte(content+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runGitTestCommand(t, root, "add", "note.txt")
		return root
	}
	plain := initRepo("demo", "plain", "plain workspace")
	spaced := initRepo("demo ", "spaced", "space-suffixed workspace")
	a := newIsolatedTestApp(t)
	a.config.Workspace = plain
	for _, tc := range []struct {
		workspace, branch, content string
	}{
		{plain, "plain", "plain workspace"},
		{spaced, "spaced", "space-suffixed workspace"},
		{" \t", "plain", "plain workspace"}, // preserve the implicit workspace selector
	} {
		if got := a.GetGitStatus(tc.workspace); !got.IsRepo || got.Branch != tc.branch {
			t.Errorf("status for %q: %+v; want branch %q", tc.workspace, got, tc.branch)
		}
		if got := a.GetGitDiff(tc.workspace, ""); !got.IsRepo || got.Error != "" || got.Branch != tc.branch ||
			len(got.Files) != 1 || !strings.Contains(got.Files[0].Diff, "+"+tc.content) {
			t.Errorf("diff for %q: %+v; want branch %q with %q", tc.workspace, got, tc.branch, tc.content)
		}
	}
}
