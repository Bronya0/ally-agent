// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ally-dev/internal/tools/git"
)

func TestParseGitStatusV2(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want GitStatus
	}{
		{
			name: "clean repo with upstream ahead/behind",
			out:  "# branch.oid abc123\x00# branch.head main\x00# branch.upstream origin/main\x00# branch.ab +2 -1\x00",
			want: GitStatus{IsRepo: true, Branch: "main", Ahead: 2, Behind: 1},
		},
		{
			name: "mixed worktree states plus untracked",
			out: "# branch.head main\x00" +
				"1 .M N... 1 2 3 4 5 file-mod.txt\x00" +
				"1 A. N... 1 2 3 4 5 file-add.txt\x00" +
				"1 D. N... 1 2 3 4 5 file-del.txt\x00" +
				"? file-new.txt\x00",
			want: GitStatus{IsRepo: true, Branch: "main", Modified: 1, Added: 2, Deleted: 1},
		},
		{
			name: "rename skips original path token",
			out: "# branch.head main\x00" +
				"2 R. N... 1 2 3 4 5 new-name\x00old-name\x00" +
				"1 .M N... 1 2 3 4 5 other.txt\x00",
			want: GitStatus{IsRepo: true, Branch: "main", Modified: 2},
		},
		{
			name: "unmerged entries and type changes are not clean",
			out:  "# branch.head main\x00u UU N... 1 2 3 4 5 file-conflict\x001 .T N... 1 2 3 4 5 file-type\x00",
			want: GitStatus{IsRepo: true, Branch: "main", Modified: 2},
		},
		{
			name: "detached head without upstream",
			out:  "# branch.oid abc\x00# branch.head (detached)\x00",
			want: GitStatus{IsRepo: true, Branch: "(detached)"},
		},
		{
			name: "empty output keeps repo flag with zero counts",
			out:  "",
			want: GitStatus{IsRepo: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseGitStatusV2(tt.out)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseGitStatusV2 = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestGitStatusPriorityAcrossPorcelainVersions(t *testing.T) {
	for _, tc := range []struct {
		xy, v1Status             string
		added, deleted, modified int
	}{
		{"AD", "added", 1, 0, 0},
		{"RD", "deleted", 0, 1, 0},
		{"RC", "renamed", 0, 0, 1},
		{"C.", "copied", 0, 0, 1},
		{".T", "modified", 0, 0, 1},
		{"UU", "modified", 0, 0, 1},
		{".M", "modified", 0, 0, 1},
		{"..", "modified", 0, 0, 0},
	} {
		// -z adds a source path only for rename/copy entries; paths are
		// otherwise irrelevant to the priority test.
		tail, prefix := " target.txt\x00", "1 "
		if strings.ContainsAny(tc.xy, "RC") {
			tail += "source.txt\x00"
			prefix = "2 "
		} else if tc.xy == "UU" {
			prefix = "u "
		}
		rows := git.ParseStatusZ(strings.ReplaceAll(tc.xy, ".", " ") + tail)
		if len(rows) != 1 || rows[0].Status != tc.v1Status {
			t.Errorf("v1 %s: got %+v, want %s", tc.xy, rows, tc.v1Status)
		}
		v2 := parseGitStatusV2(prefix + tc.xy + tail)
		if v2.Added != tc.added || v2.Deleted != tc.deleted || v2.Modified != tc.modified {
			t.Errorf("v2 %s: got %+v, want +%d/-%d/~%d", tc.xy, v2, tc.added, tc.deleted, tc.modified)
		}
	}
}

func TestGetGitDiffBeforeFirstCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	runGitTestCommand(t, root, "init", "-q")
	runGitTestCommand(t, root, "symbolic-ref", "HEAD", "refs/heads/fresh")
	runGitTestCommand(t, root, "config", "diff.noprefix", "true")
	runGitTestCommand(t, root, "config", "color.ui", "always")
	if err := os.Mkdir(filepath.Join(root, "a"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a", "test.txt")
	if err := os.WriteFile(file, []byte("staged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitTestCommand(t, root, "add", "a/test.txt")
	if err := os.WriteFile(file, []byte("working\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := newIsolatedTestApp(t).GetGitDiff(root, "")
	if !got.IsRepo || got.Error != "" || got.Branch != "fresh" || len(got.Files) != 1 ||
		got.Files[0].Path != "a/test.txt" || !strings.Contains(got.Files[0].Diff, "+staged") ||
		!strings.Contains(got.Files[0].Diff, "+working") {
		t.Fatalf("unborn HEAD lost its branch or staged/unstaged changes: %+v", got)
	}
}

func TestComputeMultiRepoGitStatusEmptyOrNonRepo(t *testing.T) {
	tempDir := t.TempDir()
	// Test on an empty folder with no repos
	ctx := context.Background()
	st := computeMultiRepoGitStatusWithContext(ctx, discoverSubRepos(ctx, tempDir))
	if st.IsRepo {
		t.Fatalf("expected IsRepo=false for empty dir, got %#v", st)
	}
}

func TestGetGitDiffShowsCombinedConflicts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("LC_ALL", "C")
	root := t.TempDir()
	runGitTestCommand(t, root, "init", "-q")
	runGitTestCommand(t, root, "symbolic-ref", "HEAD", "refs/heads/main")
	runGitTestCommand(t, root, "config", "user.name", "Ally test")
	runGitTestCommand(t, root, "config", "user.email", "test@example.invalid")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "shared notes.txt"), []byte(text+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runGitTestCommand(t, root, "add", "shared notes.txt")
		runGitTestCommand(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", text)
	}
	write("base")
	runGitTestCommand(t, root, "checkout", "-qb", "side")
	write("branch version")
	runGitTestCommand(t, root, "checkout", "-q", "main")
	write("local version")
	merge := exec.Command("git", "-c", "rerere.enabled=false", "merge", "--no-edit", "side")
	merge.Dir = root
	if output, err := merge.CombinedOutput(); err == nil || !strings.Contains(string(output), "CONFLICT") {
		t.Fatalf("expected a real merge conflict: %s (%v)", output, err)
	}
	got := newIsolatedTestApp(t).GetGitDiff(root, "")
	if got.Error != "" || len(got.Files) != 1 || got.Files[0].Path != "shared notes.txt" ||
		!strings.Contains(got.Files[0].Diff, "local version") ||
		!strings.Contains(got.Files[0].Diff, "branch version") {
		t.Fatalf("missing conflict diff: %+v", got)
	}
}
