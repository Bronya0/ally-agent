// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package shared

import (
	"slices"
	"testing"
)

func TestFilterToolsDropsEveryDisabledBuiltin(t *testing.T) {
	tools := Builtins()
	all := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Function != nil {
			all = append(all, tool.Function.Name)
		}
	}

	if filtered := FilterTools(tools, all); len(filtered) != 0 {
		t.Fatalf("filtering all built-ins left %d tools", len(filtered))
	}
	for _, tool := range FilterTools(tools, []string{"read", "EDIT", " command "}) {
		if tool.Function != nil && slices.Contains([]string{"read", "edit", "command"}, tool.Function.Name) {
			t.Fatalf("disabled tool %q survived", tool.Function.Name)
		}
	}

	// Unknown names are inert.
	if got := FilterTools(tools, []string{"not_a_tool", ""}); len(got) != len(tools) {
		t.Fatalf("unknown disabled names must not filter anything: %d vs %d", len(got), len(tools))
	}
}

func TestNetworkFetchDisableKeyMatchesEverySchema(t *testing.T) {
	for _, name := range []string{"fetch", "http_request"} {
		for _, tool := range FilterTools(Builtins(), SanitizeDisabledTools([]string{name})) {
			if tool.Function != nil && tool.Function.Name == "fetch" {
				t.Errorf("disabling %s left %s in the request", name, tool.Function.Name)
			}
		}
	}
}

func TestSanitizeDisabledTools(t *testing.T) {
	got := SanitizeDisabledTools([]string{
		" WAIT ", "wait", // dedupe, normalize
		"read", "command", // core tools are ordinary built-ins
		"not_a_tool", "", // unknown/blank: dropped
		"screenshot",                   // kept
		"memory_read", "memory_search", // either former opt-out disables the merged tool
	})
	want := []string{"wait", "read", "command", "screenshot", "memory"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestBuiltinDeclarationsCoverEveryName(t *testing.T) {
	tools := Builtins()
	if len(tools) == 0 {
		t.Fatal("no builtin tools")
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		if tool.Function == nil {
			continue
		}
		name := tool.Function.Name
		if seen[name] {
			t.Fatalf("duplicate tool name %q", name)
		}
		seen[name] = true
		if !IsBuiltinTool(name) {
			t.Fatalf("declared tool %q is not recognized by IsBuiltinTool", name)
		}
	}
	if len(seen) == 0 {
		t.Fatal("no builtin tool names")
	}

}
