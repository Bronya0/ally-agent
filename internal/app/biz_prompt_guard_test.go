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
	"unicode/utf8"
)

// TestSubagentPromptDoesNotAdvertiseBlockedTools keeps the sub-agent prompt
// consistent with subagentTools: the shared prompt blocks must not tell a
// sub-agent to use tools it never receives. Explicit prohibition lines
// ("- Do not call `subagent` — ...") are the only allowed mentions.
func TestSubagentPromptDoesNotAdvertiseBlockedTools(t *testing.T) {
	sub := subagentSystemPrompt()
	for name := range subagentBlockedTools {
		for _, line := range strings.Split(sub, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.Contains(line, "`"+name+"`") && !strings.HasPrefix(trimmed, "- Do not") {
				t.Fatalf("sub-agent prompt references blocked tool %q outside a prohibition line: %q", name, trimmed)
			}
		}
	}
	if strings.Contains(sub, "consider delegating") {
		t.Fatal("sub-agent prompt must not suggest delegating to sub-agents")
	}
}

func TestMainPromptSeparatesChildUpdatesFromForegroundWait(t *testing.T) {
	prompt := buildMainSystemPrompt()
	for _, rule := range []string{
		"Do not wait or poll for subagents",
		"Ally delivers their questions and results",
		"For other foreground conditions that need a delay before checking, use `wait` only when available",
	} {
		if !strings.Contains(prompt, rule) {
			t.Errorf("missing wait policy: %q", rule)
		}
	}
	if strings.Contains(prompt, "use it for active asynchronous work") {
		t.Error("the generic wait rule must not invite waiting for subagents")
	}
}

// TestSkillListingTruncationIsRuneSafe guards the metadata caps: cutting a CJK
// description at a byte boundary would ship invalid UTF-8 into the system
// prompt (JSON-encoded as U+FFFD on the wire).
func TestSkillListingTruncationIsRuneSafe(t *testing.T) {
	cjk := strings.Repeat("转", 400) // 1200 bytes / 400 runes, exceeds both caps
	got := buildSkillListingMeta([]SkillDefinition{
		{Name: "cjk-skill", Source: "project", Description: cjk, WhenToUse: cjk},
	})
	if !utf8.ValidString(got) {
		t.Fatalf("skill listing must stay valid UTF-8 after truncation, got %q", got)
	}
	if n := strings.Count(got, "转"); n == 0 || n > 2*skillListingFieldLimit {
		t.Fatalf("expected both fields truncated to at most %d runes, found %d", skillListingFieldLimit, n)
	}
	if !strings.Contains(got, "...") {
		t.Fatal("expected truncation marker in the skill listing")
	}
}

// TestMemoryIndexStaysWithinBudget pins the memory-index byte budget: the entry
// count cap alone allowed ~200 long descriptions (≈20 KiB of prompt). The index
// keeps its head — the order is a stable path sort, so the kept prefix does not
// shift between requests — and reports how many entries were left out.
func TestMemoryIndexStaysWithinBudget(t *testing.T) {
	home := redirectAppStateDir(t)
	memoryIndexCache.Invalidate()
	defer memoryIndexCache.Invalidate()

	dir := filepath.Join(home, ".ally_agent", "memories")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	desc := strings.Repeat("描述", 90) // well under memoryDescLimit, still long
	for i := 0; i < 40; i++ {
		body := fmt.Sprintf("---\ndescription: %s %02d\n---\n\nbody\n", desc, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("mem-%02d.md", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app := NewApp() // the memory index resolves through this app's data directory

	got := app.buildMemoryIndexContext()
	if !strings.Contains(got, "mem-00.md") {
		t.Fatal("the head of the index must survive the byte budget")
	}
	if !strings.Contains(got, "more memories omitted from index") {
		t.Fatalf("a trimmed index must report the omissions, got %q", got)
	}
	index := got[strings.Index(got, "## Memory index"):]
	if len(index) > memoryIndexMaxBytes+200 {
		t.Fatalf("index block = %d bytes, want around the %d-byte budget", len(index), memoryIndexMaxBytes)
	}
}
