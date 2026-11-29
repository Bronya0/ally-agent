// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 tangssst <tangssst@qq.com>
package app

import (
	"reflect"
	"strings"
	"testing"
)

func TestSubagentWorkspaceContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	redirectAppStateDir(t)
	workspace := t.TempDir()
	writeTestFile(t, workspace, "AGENTS.md", "project rule")
	writeTestFile(t, workspace, "CODEGRAPH.md", "# Code Graph\n\n- entry: internal/main.go\n")
	writeTestFile(t, workspace, "source-dir/workspace-file.go", "package source\n")
	for _, tc := range []struct {
		name       string
		clean      bool
		disableMap bool
	}{
		{name: "default"},
		{name: "clean", clean: true},
		{name: "map disabled", disableMap: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newSubagentReportHarness(t, subagentTextReply("Done."))
			a := newIsolatedTestApp(t)
			a.stats = nil
			cfg := subagentReportBaseConfig(harness.server.URL, workspace)
			cfg.CustomPrompt = "custom rule"
			if tc.disableMap {
				cfg.DisabledContext = []string{"workspace_map"}
			}
			_, err := a.executeDelegate(t.Context(), cfg, "test", AgentDelegateRequest{Task: "Check", Role: "reviewer", CleanContext: tc.clean, MaxSteps: 2})
			if err != nil {
				t.Fatal(err)
			}
			requests := harness.recorded()
			if len(requests) != 1 {
				t.Fatalf("got %d model requests, want 1", len(requests))
			}
			var contents strings.Builder
			for _, message := range requests[0].Messages {
				contents.WriteString(message.Content)
			}
			prompt := contents.String()
			mustContain(t, prompt, "project rule")
			mustContain(t, prompt, "custom rule")
			mustNotContain(t, prompt, "workspace-file.go")
			if got, want := strings.Contains(prompt, "source-dir/"), !tc.clean && !tc.disableMap; got != want {
				t.Fatalf("directory presence = %t, want %t", got, want)
			}
			if got := strings.Contains(prompt, "internal/main.go"); got == tc.clean {
				t.Fatalf("code graph presence = %t for cleanContext = %t", got, tc.clean)
			}
		})
	}
}

func TestSubagentFileTrackingSeparatesReadsAndSuccessfulWrites(t *testing.T) {
	var reads, edits []string
	seenReads, seenEdits := map[string]bool{}, map[string]bool{}
	read := toolResult{OK: true, Data: BatchReadResult{Files: []BatchReadResultItem{{Path: "a.go"}, {Path: "missing.go", Error: "missing"}}}}
	trackFileFromToolResult("read", `{}`, &read, &reads, &edits, seenReads, seenEdits)
	ok := toolResult{OK: true}
	trackFileFromToolResult("edit", `{"path":"a.go"}`, &ok, &reads, &edits, seenReads, seenEdits)
	failed := toolResult{OK: false}
	trackFileFromToolResult("create", `{"path":"failed.go"}`, &failed, &reads, &edits, seenReads, seenEdits)
	if !reflect.DeepEqual(reads, []string{"a.go"}) || !reflect.DeepEqual(edits, []string{"a.go"}) {
		t.Fatalf("reads=%v edits=%v", reads, edits)
	}
}

func TestSubagentTracksRemoteFilesByTarget(t *testing.T) {
	var reads, edits []string
	seenReads, seenEdits := map[string]bool{}, map[string]bool{}
	result := toolResult{OK: true, Data: BatchReadResult{Files: []BatchReadResultItem{{Path: "a.go"}, {Path: "missing.go", Error: "missing"}}}}
	for _, host := range []string{"one", "two"} {
		args := `{"alias":"` + host + `","path":"a.go"}`
		trackFileFromToolResult("remote_read", args, &result, &reads, &edits, seenReads, seenEdits)
		trackFileFromToolResult("remote_edit", args, &result, &reads, &edits, seenReads, seenEdits)
		trackFileFromToolResult("remote_create_file", args, &result, &reads, &edits, seenReads, seenEdits)
	}
	want := []string{"one :: a.go", "two :: a.go"}
	if !reflect.DeepEqual(reads, want) || !reflect.DeepEqual(edits, want) {
		t.Fatalf("reads=%v edits=%v", reads, edits)
	}
}
