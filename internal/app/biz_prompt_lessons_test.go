// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLessonsFile(t *testing.T, root, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, projectLessonsFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildProjectLessonsContextReadsFile(t *testing.T) {
	root := t.TempDir()
	writeLessonsFile(t, root, "- [a] x → y → z @f.go\n- [b] p → q → r @g.go\n")
	got := buildProjectLessonsContext(root)
	if !strings.Contains(got, "- [a] x → y → z @f.go") || !strings.Contains(got, "- [b] p → q → r @g.go") {
		t.Fatalf("expected lesson content, got %q", got)
	}
}

func TestBuildProjectLessonsContextKeepsAllLinesWithinByteBudget(t *testing.T) {
	root := t.TempDir()
	var index strings.Builder
	const entries = 250
	for i := range entries {
		fmt.Fprintf(&index, "2026-11-04 | update | low | lesson %03d | scripts/build.py | .ally/lessons/%03d.md\n", i, i)
	}
	writeLessonsFile(t, root, index.String())
	if got := buildProjectLessonsContext(root); got != index.String() {
		t.Fatalf("expected all %d entries within the byte budget; got %d lines", entries, strings.Count(got, "\n"))
	}
}

func TestBuildProjectLessonsContextHonorsByteBudget(t *testing.T) {
	root := t.TempDir()
	// Few lines, each far over the per-lesson rule the prompt states: the byte
	// budget is what limits the injection, and the trim must land on a line
	// boundary so the model never sees half a lesson.
	filler := strings.Repeat("坑", 400)
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("- [%02d] %s @f.go", i, filler))
	}
	writeLessonsFile(t, root, strings.Join(lines, "\n"))
	got := buildProjectLessonsContext(root)
	if len(got) > projectLessonsMaxBytes {
		t.Fatalf("injected lessons = %d bytes, want <= %d", len(got), projectLessonsMaxBytes)
	}
	if !strings.Contains(got, "- [39]") {
		t.Fatal("the newest lesson must survive the byte trim")
	}
	if strings.Contains(got, "- [00]") {
		t.Fatal("the oldest lesson must be the one trimmed")
	}
	if !strings.HasPrefix(got, "- [") {
		t.Fatalf("the trim must land on a line boundary, got %.20q", got)
	}
}

func TestProjectLessonsPromptPartLoadsIndexOnly(t *testing.T) {
	root := t.TempDir()
	if got := projectLessonsPromptPart(root); strings.Contains(got, "<project-lessons ") {
		t.Fatalf("expected no index block without a file, got %q", got)
	}
	const relPath = ".ally/lessons/update.md"
	const body = "Rename the old executable before placing the new one."
	path := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	const index = "2026-11-04 | 更新 | medium | 运行中的 exe 不能直接覆盖 | scripts/build.py | " + relPath
	writeLessonsFile(t, root, index)
	wrapped := projectLessonsPromptPart(root)
	if !strings.Contains(wrapped, "<project-lessons priority=\"reference-only lower-than-core lower-than-project-instructions\">") {
		t.Fatalf("expected wrapper tag, got %q", wrapped)
	}
	if !strings.Contains(wrapped, index) || strings.Contains(wrapped, body) {
		t.Fatalf("expected only the index entry, got %q", wrapped)
	}
}
