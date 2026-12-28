// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	// maxAgentsMdPromptBytes bounds one instruction file injected into the system
	// prompt. Project rules are user-authored text, so they get more room than
	// CODEGRAPH.md (8 KiB) — but every request pays for them, so the cap is real.
	maxAgentsMdPromptBytes = 64 * 1024
	// minAgentsMdPromptKeep is the smallest head worth keeping when the cut lands
	// on a line boundary. Without it a file that starts with a blank line and then
	// one huge line would keep a single newline and waste the whole budget.
	minAgentsMdPromptKeep = 8 * 1024
)

// readAgentsMd reads one instruction file, bounding the injected text to
// maxAgentsMdPromptBytes. An oversized file keeps its head — rules come first —
// cut on a line boundary, never split a rune, and end with a note telling the
// model how to read the rest. Invalid UTF-8 is dropped on both paths so the
// prompt never carries raw bytes.
func readAgentsMd(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAgentsMdPromptBytes+1))
	if err != nil {
		return "", err
	}
	truncated := len(data) > maxAgentsMdPromptBytes
	if truncated {
		data = data[:maxAgentsMdPromptBytes]
		// Whole lines read better than a mid-sentence cut, but an early newline
		// must not collapse the head: below the minimum the raw window is kept.
		if end := bytes.LastIndexByte(data, '\n'); end >= minAgentsMdPromptKeep {
			data = data[:end+1]
		}
	}
	content := strings.ToValidUTF8(string(data), "")
	if !truncated {
		return content, nil
	}
	if body := strings.TrimRight(content, "\r\n"); body != "" {
		return body + "\n\n" + agentsMdTruncatedNotice(path), nil
	}
	return agentsMdTruncatedNotice(path), nil
}

// agentsMdTruncatedNotice points the model at `read` for the omitted tail. The
// size is derived from the constant that did the truncation, so the prompt text
// cannot drift away from the implementation.
func agentsMdTruncatedNotice(path string) string {
	return fmt.Sprintf("[This file exceeds %d KiB; use read for omitted content: %s]", maxAgentsMdPromptBytes/1024, filepath.ToSlash(path))
}

// loadAgentsMd loads and merges AGENTS.md files from user-level and workspace-level,
// user-scope files first, then workspace-scope, each annotated with
// <!-- From: path -->, deduplicated by absolute path.
// Fallback chain: AGENTS.md → CLAUDE.md → agents.md → claude.md（根目录内
// 逐个探测，前一个不存在才找下一个，只取第一个命中的文件）。
// 根目录文件之后按序拼接一级子目录的 AGENTS.md，每份带目录标题隔离。
// 每个文件各自按 maxAgentsMdPromptBytes 截断头部，其余部分只留一条指向 `read` 的提示。
func loadAgentsMd(workspace string, disabled ...[]string) string {
	cfg := ConfigState{}
	if len(disabled) > 0 {
		cfg.DisabledContext = disabled[0]
	}
	if workspace == "" {
		return ""
	}

	var b strings.Builder
	seen := map[string]bool{}

	collect := func(path, content, header string) bool {
		if content == "" {
			return false
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return false
		}
		key := filepath.ToSlash(abs)
		if seen[key] {
			return false
		}
		seen[key] = true
		if b.Len() > 0 {
			appendAutomaticContextText(&b, "\n\n")
		}
		appendAutomaticContextText(&b, fmt.Sprintf("<!-- From: %s -->\n", key))
		appendAutomaticContextText(&b, header)
		appendAutomaticContextText(&b, content)
		return true
	}

	tryRead := func(path string) bool {
		// Resolve first so the truncation notice and the <!-- From: --> marker name
		// the same file, whatever the caller's working directory is.
		abs, err := filepath.Abs(path)
		if err != nil {
			return false
		}
		content, err := readAgentsMd(abs)
		if err != nil {
			return false
		}
		return collect(abs, content, "")
	}

	// ── User-level: ~/.agents/AGENTS.md (fallback agents.md) ──
	if homeDir, err := os.UserHomeDir(); err == nil && cfg.ContextEnabled("user_instructions") {
		agentsDir := filepath.Join(homeDir, ".agents")
		for _, name := range []string{"AGENTS.md", "agents.md"} {
			if tryRead(filepath.Join(agentsDir, name)) {
				break
			}
		}
	}

	// ── Workspace-level: AGENTS.md → CLAUDE.md → agents.md → claude.md ──
	if cfg.ContextEnabled("project_instructions") {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md", "agents.md", "claude.md"} {
			if tryRead(filepath.Join(workspace, name)) {
				break
			}
		}
	}
	// ── First-level subdirectories: append each <subdir>/AGENTS.md after the
	// root file. Detection is direct path construction — one ReadDir plus one
	// open per subdirectory; a missing file fails fast and is skipped. Only
	// plain directories are probed (dot-dirs and symlinks are skipped), and
	// each hit is labeled with its directory so module rules stay isolated.
	if cfg.ContextEnabled("subdirectory_instructions") {
		if entries, err := os.ReadDir(workspace); err == nil {
			for _, entry := range entries {
				if b.Len() > AutomaticContextBudgetBytes {
					break // The model request will report the combined budget overflow.
				}
				if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
					continue
				}
				path, err := filepath.Abs(filepath.Join(workspace, entry.Name(), "AGENTS.md"))
				if err != nil {
					continue
				}
				content, err := readAgentsMd(path)
				if err != nil {
					continue
				}
				collect(path, content, fmt.Sprintf("### AGENTS.md under directory `%s/`\n\n", entry.Name()))
			}
		}
	}
	return b.String()
}

// loadCodeGraph loads CODEGRAPH.md from the workspace root if it exists.
// CODEGRAPH.md is an LLM-optimized navigation map maintained in the workspace.
func loadCodeGraph(workspace string) string {
	if workspace == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(workspace, "CODEGRAPH.md"))
	if err != nil {
		return ""
	}
	content := strings.ToValidUTF8(string(data), "")
	content = strings.TrimSpace(content)
	if len(content) <= maxCodeGraphPromptBytes {
		return content
	}
	content = content[:maxCodeGraphPromptBytes]
	// Land on a line boundary (and drop a half-cut rune) so the model never sees a
	// table row lopped in half: the graph is injected for its head — the
	// "feature → file" table — and the architecture sections are readable on
	// demand with `read`.
	if idx := strings.LastIndexByte(content, '\n'); idx > 0 {
		content = content[:idx]
	}
	content = strings.ToValidUTF8(content, "")
	return strings.TrimSpace(content) + "\n\n<!-- CODEGRAPH.md was truncated for prompt size; read it for omitted entries. Keep the full map within 8192 UTF-8 bytes when updating. -->"
}

func buildCodeGraphPromptPart(workspace string) string {
	cg := loadCodeGraph(workspace)
	if cg == "" {
		return ""
	}
	return promptBlock("code-graph", "reference-only", "Reference navigation map; verify current source before editing.\n\n"+cg)
}

// An empty path clears the background. Decode before taking the config lock,
// then publish a fresh file and the form changes in one settings transaction.
func (a *App) saveBackgroundImageFromFile(srcPath string, update func(*ConfigState)) error {
	dir := a.AppDataDir()
	var name, dest string
	var data []byte
	if srcPath != "" {
		var ext string
		var err error
		data, ext, err = ReadBackgroundImageData(srcPath)
		if err != nil {
			return err
		}
		// A readable header alone doesn't guarantee the replacement will display.
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("cannot decode background image: %w", err)
		}
		name = "background." + uuid.NewString() + "." + ext
		dest = filepath.Join(dir, name)
	}
	var previous string
	if err := a.saveSettingsConfig(func(cfg *ConfigState) error {
		previous = cfg.BackgroundImage
		update(cfg)
		cfg.BackgroundImage = name
		if dest != "" {
			return writeAtomicBytes(dest, data, 0600)
		}
		return nil
	}); err != nil {
		if dest != "" {
			_ = os.Remove(dest)
		}
		return err
	}
	// Each replacement has a fresh name. Retire only the asset this
	// transaction replaced, never other files with the same prefix.
	if managedBackgroundName(previous) {
		_ = os.Remove(filepath.Join(dir, previous))
	}
	return nil
}

// ReadBackgroundImageData applies the same byte and pixel limits on save and display.
func ReadBackgroundImageData(srcPath string) ([]byte, string, error) {
	file, err := os.Open(srcPath)
	if err != nil {
		return nil, "", fmt.Errorf("read selected image failed: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, backgroundImageMaxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read selected image failed: %w", err)
	}
	if len(data) == 0 {
		return nil, "", errors.New("selected image is empty")
	}
	if len(data) > backgroundImageMaxBytes {
		return nil, "", fmt.Errorf("image too large: %d bytes (max %d)", len(data), backgroundImageMaxBytes)
	}
	info, ext, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !backgroundImageFormat(ext) {
		return nil, "", errors.New("invalid or unsupported background image")
	}
	if info.Width <= 0 || info.Height <= 0 || info.Width > 64_000_000/info.Height {
		return nil, "", errors.New("invalid background image dimensions (max 64 megapixels)")
	}
	if ext == "jpeg" {
		ext = "jpg"
	}
	return data, ext, nil
}

// Legacy assets used background.<ext>; new ones include a UUID.
func managedBackgroundName(name string) bool {
	rest, ok := strings.CutPrefix(name, "background.")
	if !ok {
		return false
	}
	if id, ext, found := strings.Cut(rest, "."); found {
		if len(id) != 36 || uuid.Validate(id) != nil {
			return false
		}
		rest = ext
	}
	return backgroundImageFormat(rest)
}

func backgroundImageFormat(ext string) bool {
	return slices.Contains([]string{"jpeg", "jpg", "png", "webp", "gif", "bmp"}, ext)
}
