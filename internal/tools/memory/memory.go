// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
// Package memory holds pure frontmatter helpers for Ally's global memory
// Markdown files (YAML frontmatter + body). Nothing here may depend on App
// state, ConfigState, or any *App receiver: callers feed in raw memory file
// text and receive structured results. File listing and the index cache live
// in runtime.go.
package memory

import (
	"strings"

	"ally-dev/internal/tools/shared"
)

// ParseMarkdown splits a memory Markdown file into (description, body).
// `description` is extracted from the YAML frontmatter `description:` field;
// `body` is everything after the closing `---`. If no frontmatter is present,
// description is empty and body is the whole input.
func ParseMarkdown(text string) (string, string) {
	content := strings.TrimPrefix(text, "\uFEFF")
	// Match complete delimiter lines, not longer Markdown rules such as
	// "-----". Non-frontmatter profiles must keep their full text.
	first, rest, ok := strings.Cut(content, "\n")
	if !ok || strings.TrimRight(first, " \t\r") != "---" {
		return "", text
	}
	desc := ""
	for rest != "" {
		line, next, _ := strings.Cut(rest, "\n")
		if strings.TrimRight(line, " \t\r") == "---" {
			return desc, next
		}
		if desc == "" {
			desc = shared.ParseFrontmatterField(strings.TrimSpace(line), "description")
		}
		rest = next
	}
	return "", text
}
