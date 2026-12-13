// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Section 6: Read (was read.go + read_bridge.go)
// App-owned read orchestration that binds internal/tools/read text extraction
// to workspace path resolution, parallel batch reads, and the bounded-preview
// result shape used by the chat loop.

import (
	"ally-dev/internal/tools/read"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	openai "github.com/sashabaranov/go-openai"

	toolshared "ally-dev/internal/tools/shared"
)

// Read-range types shared between app.go's read preview helpers and the
// model-facing read tool dispatcher. They live here (not in internal/tools/read)
// because they describe the app-owned bounded-preview result shape used by the
// chat loop, not the pure file-reading algorithm in internal/tools/read.

type readRangeRequest struct {
	StartLine     int
	EndLine       int
	LineCount     int
	ContextBefore int
	ContextAfter  int
}

const (
	maxReadRangeLines         = toolshared.MaxReadRangeLines
	maxReadLineChars          = toolshared.MaxReadLineChars
	maxReportedTruncatedLines = 256
	maxReadBatchPreviewBytes  = 64 * 1024
)

type readPreviewResult struct {
	Content               string
	RawContent            string
	TotalLines            int
	StartLine             int
	EndLine               int
	NextStartLine         int
	Truncated             bool
	TruncatedLines        []int
	TruncatedLinesOmitted bool
	RangeStatus           string
	EmptyRange            bool
}

type pendingReadItem struct {
	path string
	req  ReadFileRequest
}

func collectPendingBatchReads(req BatchReadRequest) ([]pendingReadItem, error) {
	pathCount := len(req.Files)
	if pathCount == 0 {
		return nil, errors.New("read requires at least one file in files")
	}
	if pathCount > 20 {
		return nil, errors.New("too many files; max 20 per batch")
	}

	type batchReadKey struct {
		Path      string
		StartLine int
		EndLine   int
	}

	seen := map[batchReadKey]bool{}
	readKey := func(path string, readReq ReadFileRequest) batchReadKey {
		return batchReadKey{
			Path:      filepath.ToSlash(filepath.Clean(path)),
			StartLine: readReq.StartLine,
			EndLine:   readReq.EndLine,
		}
	}
	addIfNotSeen := func(key batchReadKey) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}

	pending := make([]pendingReadItem, 0, pathCount)
	for _, file := range req.Files {
		startLine, rangeErr := resolveReadStartLine(file.StartLine, file.EndLine, file.TailLines)
		if rangeErr != nil {
			// The path is what tells the model which entry to fix; the rule itself
			// lives in resolveReadStartLine.
			return nil, fmt.Errorf("%s: %w", file.Path, rangeErr)
		}
		// The range is whatever this entry asked for: there is no request-level
		// range to inherit (see BatchReadRequest).
		fileReq := ReadFileRequest{
			Path:      file.Path,
			StartLine: startLine,
			EndLine:   file.EndLine,
		}
		if addIfNotSeen(readKey(file.Path, fileReq)) {
			pending = append(pending, pendingReadItem{path: file.Path, req: fileReq})
		}
	}
	return pending, nil
}

// resolveReadStartLine folds the model-facing tailLines form into the negative
// startLine the preview pipeline already understands, so "last N lines" has one
// implementation instead of two. Mixing the two forms is rejected here rather
// than downstream: the preview would complain about a negative startLine the
// model never sent, and a model can only fix a complaint about the parameter it
// actually wrote. The value is clamped to the ceiling the preview enforces on
// negative ranges, so an oversized tailLines degrades to the deepest tail rather
// than failing.
func resolveReadStartLine(startLine, endLine, tailLines int) (int, error) {
	if tailLines > 0 && (startLine != 0 || endLine != 0) {
		return 0, fmt.Errorf("tailLines reads the last N lines and cannot be combined with startLine or endLine; drop them for a tail read")
	}
	if startLine != 0 || tailLines <= 0 {
		return startLine, nil
	}
	if tailLines > maxReadRangeLines {
		tailLines = maxReadRangeLines
	}
	return -tailLines, nil
}

func (a *App) batchReadFilesWithConfig(cfg ConfigState, req BatchReadRequest) (*BatchReadResult, error) {
	return a.batchReadFilesWithContext(context.Background(), cfg, req)
}

func (a *App) batchReadFilesWithContext(ctx context.Context, cfg ConfigState, req BatchReadRequest) (*BatchReadResult, error) {
	pending, err := collectPendingBatchReads(req)
	if err != nil {
		return nil, err
	}

	results := make([]BatchReadResultItem, len(pending))
	var groups [][]int
	positions := map[string]int{}
	for i, p := range pending {
		key := workspaceMapCacheKey(p.path)
		if index, ok := positions[key]; ok {
			groups[index] = append(groups[index], i)
		} else {
			positions[key] = len(groups)
			groups = append(groups, []int{i})
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, clampToolConcurrency(cfg.ToolConcurrency))
	for _, indices := range groups {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			for _, i := range indices {
				results[i] = BatchReadResultItem{Req: pending[i].req, Path: pending[i].path, Error: ctx.Err().Error(), ErrorCode: "E_CANCELLED"}
			}
			continue
		}
		wg.Add(1)
		work := func() {
			defer wg.Done()
			defer func() { <-sem }()
			a.batchReadGroup(ctx, cfg, pending, indices, results)
		}
		if len(groups) == 1 {
			work()
		} else {
			go work()
		}
	}
	wg.Wait()
	return filteredBatchReadResult(results), nil
}

// filteredBatchReadResult silently drops paths that cannot represent readable
// files. Models occasionally mix directories or stale/non-existent paths into
// files[]. Keeping them out of the result also keeps those expected misses out
// of the UI, while all meaningful read failures remain visible. Filtering is
// done in place to avoid another result-sized allocation; the unused tail is
// cleared so large successful contents are not retained through duplicate
// slice slots.
func filteredBatchReadResult(results []BatchReadResultItem) *BatchReadResult {
	kept := results[:0]
	var missing []ReadPathStatus
	for _, result := range results {
		if result.ErrorCode == "E_PATH_NOT_FOUND" || result.ErrorCode == "E_IS_DIRECTORY" {
			missing = append(missing, ReadPathStatus{Path: result.Path, ErrorCode: result.ErrorCode})
			continue
		}
		kept = append(kept, result)
	}
	clear(results[len(kept):])
	result := &BatchReadResult{Files: kept, Missing: missing}
	boundBatchReadPreview(result)
	return result
}

// Trim previews at complete displayed lines. Local and SSH reads share this bound.
func boundBatchReadPreview(result *BatchReadResult) {
	broad := func(f BatchReadResultItem) bool {
		return f.Error == "" && !f.EmptyRange && f.EndLine > 0 && f.Kind == "text" && f.ContentFormat == "line_numbers" && f.Req.StartLine >= 0 && f.Req.EndLine == 0 && f.Req.LineCount == 0 && f.Req.ContextBefore == 0 && f.Req.ContextAfter == 0
	}
	total, count := 0, 0
	for _, f := range result.Files {
		if broad(f) {
			total += len(f.Content)
			count++
		}
	}
	if total <= maxReadBatchPreviewBytes {
		return
	}
	remaining := maxReadBatchPreviewBytes
	for i := range result.Files {
		f := &result.Files[i]
		if !broad(*f) {
			continue
		}
		budget := remaining / max(1, count)
		count--
		if len(f.Content) <= budget {
			remaining -= len(f.Content)
			continue
		}
		body := f.Content
		if at := strings.Index(body, "\n\n[Showing lines "); at >= 0 {
			body = body[:at]
		}
		rows := strings.Split(body, "\n")
		kept, size := 0, 0
		for _, row := range rows {
			cost := len(row)
			if kept > 0 {
				cost++
			}
			if size+cost > budget && kept > 0 {
				break
			}
			if size+cost+160 > remaining {
				break
			}
			size += cost
			kept++
			if size >= budget {
				break
			}
		}
		f.Truncated = true
		if kept == 0 {
			f.EndLine = 0
			f.NextStartLine = f.StartLine
			f.RangeStatus = "deferred"
			f.Content = fmt.Sprintf("[Batch preview budget reached. Read this path with startLine=%d.]", f.StartLine)
		} else {
			f.EndLine = f.StartLine + kept - 1
			f.NextStartLine = f.EndLine + 1
			f.RangeStatus = "truncated"
			f.Content = strings.Join(rows[:kept], "\n") + fmt.Sprintf("\n\n[Showing lines %d-%d of %d. Use startLine=%d to continue.]", f.StartLine, f.EndLine, f.TotalLines, f.NextStartLine)
		}
		remaining = max(0, remaining-len(f.Content))
		visible := f.TruncatedLines[:0]
		for _, line := range f.TruncatedLines {
			if line >= f.StartLine && line <= f.EndLine {
				visible = append(visible, line)
			}
		}
		f.TruncatedLines = visible
		f.TruncatedLinesOmitted = false
	}
}

func batchReadErrorCode(err error) string {
	if code := toolErrorCode(err); code != "" {
		return code
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "E_PATH_NOT_FOUND"
	}
	return ""
}

func (a *App) batchReadOneWithConfig(cfg ConfigState, path string, req ReadFileRequest) BatchReadResultItem {
	return a.batchReadOneWithContext(context.Background(), cfg, path, req)
}

func (a *App) batchReadOneWithContext(ctx context.Context, cfg ConfigState, path string, req ReadFileRequest) BatchReadResultItem {
	results := make([]BatchReadResultItem, 1)
	a.batchReadGroup(ctx, cfg, []pendingReadItem{{path: path, req: req}}, []int{0}, results)
	return results[0]
}

func (a *App) batchReadGroup(ctx context.Context, cfg ConfigState, pending []pendingReadItem, indices []int, results []BatchReadResultItem) {
	var readErr error
	defer func() {
		if p := recover(); p != nil {
			readErr = codedToolError("E_TOOL_PANIC", fmt.Errorf("read panic: %v", p))
		}
		if readErr != nil {
			for _, i := range indices {
				results[i] = BatchReadResultItem{Req: pending[i].req, Path: pending[i].path, Error: readErr.Error(), ErrorCode: batchReadErrorCode(readErr)}
			}
		}
	}()
	a.mu.Lock()
	if a.fileReadSlots == nil {
		a.fileReadSlots = make(chan struct{}, maxToolConcurrency)
	}
	slots := a.fileReadSlots
	a.mu.Unlock()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		readErr = codedToolError("E_CANCELLED", ctx.Err())
		return
	}
	if err := ctx.Err(); err != nil {
		readErr = codedToolError("E_CANCELLED", err)
		return
	}
	req := pending[indices[0]].req
	for _, i := range indices {
		if pending[i].req.StartLine < 0 {
			req = pending[i].req
			break
		}
	}
	var snapshot readFileSnapshot
	snapshot, readErr = a.loadReadFileSnapshot(cfg, req)
	if readErr != nil {
		return
	}
	for _, i := range indices {
		item := pending[i]
		result, err := snapshot(item.req)
		if err != nil {
			results[i] = BatchReadResultItem{Req: item.req, Path: item.path, Error: err.Error(), ErrorCode: batchReadErrorCode(err)}
		} else {
			results[i] = batchReadResultItem(item.req, result)
		}
	}
}

func batchReadResultItem(req ReadFileRequest, result ReadFileResult) BatchReadResultItem {
	return BatchReadResultItem{
		Req:                   req,
		Path:                  result.Path,
		Content:               result.Content,
		Text:                  result.Text,
		Kind:                  result.Kind,
		ContentFormat:         result.ContentFormat,
		Type:                  result.Type,
		Editable:              result.Editable,
		StartLine:             result.StartLine,
		EndLine:               result.EndLine,
		NextStartLine:         result.NextStartLine,
		Size:                  result.Size,
		TotalLines:            result.TotalLines,
		LineEnding:            result.LineEnding,
		Truncated:             result.Truncated,
		TruncatedLines:        result.TruncatedLines,
		TruncatedLinesOmitted: result.TruncatedLinesOmitted,
		RangeStatus:           result.RangeStatus,
		EmptyRange:            result.EmptyRange,
		DataURL:               result.DataURL,
	}
}

// imageMimeFromHeader detects a supported image type from magic bytes. It
// returns "" when the data is not one of the supported image formats. The
// read tool uses this instead of trusting the file extension so renamed or
// extension-less image files still work.
func imageMimeFromHeader(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if len(data) >= 3 && bytes.Equal(data[:3], []byte("\xFF\xD8\xFF")) {
		return "image/jpeg"
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return "image/gif"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	if len(data) >= 2 && bytes.Equal(data[:2], []byte("BM")) {
		return "image/bmp"
	}
	return ""
}

// imageDataURL builds a data:image/<mime>;base64,... URL for the raw bytes.
// The returned value is empty when the file exceeds maxReadImageBytes so
// oversized images degrade to a text notice instead of blowing up context.
func imageDataURL(mime string, data []byte) string {
	if len(data) > maxReadImageBytes {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// injectableImageMime reports whether the MIME type can be sent as a
// data:image URL to every supported provider (OpenAI Chat, Responses,
// Anthropic). BMP is deliberately excluded: OpenAI Chat rejects image/bmp
// with a 400, so a BMP read stays a metadata notice with no DataURL.
func injectableImageMime(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// readImageWithConfig reads an image file and returns a ReadFileResult whose
// Kind is "image", Content is a short text notice, and DataURL carries the
// base64 data URL for multimodal model input. Non-editable.
func (a *App) readImageWithConfig(cfg ConfigState, path string, req ReadFileRequest, mime string) (ReadFileResult, error) {
	// Stat before reading: os.ReadFile has no size limit, so a huge file whose
	// first bytes look like an image would be pulled into memory in full and
	// then discarded by the maxReadImageBytes guard — one plain read call could
	// take the whole process down. The size also feeds the notice, so an
	// oversized image still reports its real size.
	info, err := os.Stat(path)
	if err != nil {
		return ReadFileResult{}, err
	}
	name := filepath.Base(path)
	notice := fmt.Sprintf("[Image: %s (%s, %d bytes)]", name, strings.ToUpper(strings.TrimPrefix(mime, "image/")), info.Size())
	var dataURL, sha256Hex string
	switch {
	case !injectableImageMime(mime):
		notice += " (format not supported for image input)"
	case info.Size() > maxReadImageBytes:
		notice += " (too large to send as image input)"
	default:
		file, err := os.Open(path)
		if err != nil {
			return ReadFileResult{}, err
		}
		data, err := io.ReadAll(io.LimitReader(file, maxReadImageBytes+1))
		file.Close()
		if err != nil {
			return ReadFileResult{}, err
		}
		if len(data) > maxReadImageBytes {
			notice += " (too large to send as image input)"
		} else {
			dataURL = imageDataURL(mime, data)
			sha256Hex = read.HashBytes(data)
		}
	}
	if sha256Hex == "" {
		// Unsupported/oversized images still use a bounded streaming hash.
		sha256Hex, err = read.HashFile(path)
		if err != nil {
			return ReadFileResult{}, err
		}
	}
	return ReadFileResult{
		Path:          displayPathForConfig(cfg, path),
		Content:       notice,
		Text:          notice,
		Kind:          "image",
		ContentFormat: "image",
		Type:          strings.TrimPrefix(mime, "image/"),
		Editable:      false,
		SHA256:        sha256Hex,
		Size:          info.Size(),
		DataURL:       dataURL,
	}, nil
}

// imageInjectionMarker prefixes the text lead of the synthesized image-input
// message so the rest of the pipeline can recognize it:
//   - runChat appends one such message per tool batch and nothing strips it
//     afterwards: the images stay in the in-memory history for the whole
//     session, so every later request keeps seeing them and the request prefix
//     stays stable (see the append site in app.go);
//   - sanitizeHistoryMessagesForDisk drops the message entirely so saved
//     history never contains "images were provided" text without the actual
//     images (the NUL marker is not JSON-portable either).
//
// The NUL prefix cannot appear in normal model/user text.
const imageInjectionMarker = "\x00ally-image-input\x00"

// isImageInjectionMessage reports whether m is a synthesized image-input
// message created by readImageInjectionMessage.
func isImageInjectionMessage(m *openai.ChatCompletionMessage) bool {
	if m == nil || m.Role != openai.ChatMessageRoleUser || len(m.MultiContent) == 0 {
		return false
	}
	first := m.MultiContent[0]
	return first.Type == openai.ChatMessagePartTypeText && strings.HasPrefix(first.Text, imageInjectionMarker)
}

// readImageInjectionMessage builds a user message that carries image files
// read by the preceding tool batch into multimodal model context. Returns nil
// when the batch contains no readable image DataURLs.
//
// The message is appended right after the tool-result messages, so every
// provider adapter sees the images in a user turn immediately following the
// tool results (Anthropic merges it into the same user turn; OpenAI/Responses
// accept a new user message). The text lead carries imageInjectionMarker so
// the message is recognized as transient (see isImageInjectionMessage).
func readImageInjectionMessage(results []readImageCandidate) *openai.ChatCompletionMessage {
	var parts []openai.ChatMessagePart
	var names []string
	for _, r := range results {
		if r.DataURL == "" {
			continue
		}
		names = append(names, r.Path)
		parts = append(parts, openai.ChatMessagePart{
			Type: openai.ChatMessagePartTypeImageURL,
			ImageURL: &openai.ChatMessageImageURL{
				URL:    r.DataURL,
				Detail: openai.ImageURLDetailAuto,
			},
		})
	}
	if len(parts) == 0 {
		return nil
	}
	lead := imageInjectionMarker + "The following images are provided by the tool calls above in this order:\n" + strings.Join(names, "\n")
	parts = append([]openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: lead}}, parts...)
	return &openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, MultiContent: parts}
}

// readImageCandidate is one image file to inject into model context.
type readImageCandidate struct {
	Path    string
	DataURL string
}

// collectReadImages extracts image DataURLs from a completed tool result so
// the run loop can inject them as image parts into model context. The read
// tool returns one candidate per image file; the screenshot tool contributes
// its captured frame.
func collectReadImages(name string, result *toolResult) []readImageCandidate {
	if result == nil || !result.OK || result.Data == nil {
		return nil
	}
	switch normalizeToolName(name) {
	case "ask":
		r, ok := result.Data.(AskResult)
		if !ok {
			return nil
		}
		var out []readImageCandidate
		for _, answer := range r.Answers {
			for i, image := range answer.Images {
				label := fmt.Sprintf("image %d", i+1)
				if i < len(answer.ImageNames) && strings.TrimSpace(answer.ImageNames[i]) != "" {
					label = answer.ImageNames[i]
				}
				out = append(out, readImageCandidate{Path: fmt.Sprintf("Answer to %s (%s), %s", answer.QuestionID, answer.Question, label), DataURL: image})
			}
		}
		return out
	case "read":
		var r BatchReadResult
		if !decodeToolData(result.Data, &r) {
			return nil
		}
		var out []readImageCandidate
		for _, f := range r.Files {
			if f.DataURL != "" {
				out = append(out, readImageCandidate{Path: f.Path, DataURL: f.DataURL})
			}
		}
		return out
	case "screenshot":
		var r ScreenshotResult
		if !decodeToolData(result.Data, &r) || r.DataURL == "" {
			return nil
		}
		label := r.Source
		if r.Title != "" {
			label = fmt.Sprintf("window %q", r.Title)
		} else if r.Source == "region" {
			label = fmt.Sprintf("region %dx%d", r.Width, r.Height)
		} else if r.Source == "display" {
			label = fmt.Sprintf("display %d", r.Display)
		}
		return []readImageCandidate{{Path: "screenshot: " + label, DataURL: r.DataURL}}
	default:
		return nil
	}
}

// resolveReadFilePath is shared by explicit reads and edit recovery snapshots.
func resolveReadFilePath(cfg ConfigState, requested string) (string, error) {
	path, err := resolveReadPath(cfg, requested)
	if err != nil {
		return "", err
	}
	// 密钥/凭据位置不读：与命令围栏共用同一份判定（pathutil）——模型能把
	// 密钥喂给下一个请求，而出网是开着的。
	if blocked, reason := blockedSensitiveRead(path); blocked {
		return "", codedToolError("E_PROTECTED_PATH", fmt.Errorf("安全围栏已拦截：这是密钥/凭据位置（%s），不读。\n检测到的目标：%s\n处理方式：确需该凭据请你自己手动查看；让 Ally 干活时用专门的工具（例如 ssh_cluster）。", reason, filepath.ToSlash(path)))
	}
	return path, nil
}

type readFileSnapshot func(ReadFileRequest) (ReadFileResult, error)

func (a *App) readFileWithConfig(cfg ConfigState, req ReadFileRequest) (ReadFileResult, error) {
	snapshot, err := a.loadReadFileSnapshot(cfg, req)
	if err != nil {
		return ReadFileResult{}, err
	}
	return snapshot(req)
}

func (a *App) loadReadFileSnapshot(cfg ConfigState, req ReadFileRequest) (readFileSnapshot, error) {
	path, err := resolveReadFilePath(cfg, req.Path)
	if err != nil {
		return nil, err
	}
	// Detect images by content before the text read (which rejects binary).
	// Only probe when the extension plausibly matches an image so non-image
	// files keep the single-pass text path. The probe reads only the first 12
	// bytes (enough for every magic number below) so a large fake image (e.g.
	// a 1GB text file named .png) costs one tiny read instead of a full read
	// plus the text read.
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		f, openErr := os.Open(path)
		if openErr != nil {
			return nil, openErr
		}
		probe := make([]byte, 12)
		n, readErr := f.Read(probe)
		f.Close()
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		if mime := imageMimeFromHeader(probe[:n]); mime != "" {
			result, err := a.readImageWithConfig(cfg, path, req, mime)
			if err != nil {
				return nil, err
			}
			return func(ReadFileRequest) (ReadFileResult, error) { return result, nil }, nil
		}
		// Fall through: not actually an image, treat as text.
	}
	// Office/PDF documents are deliberately not parsed by the read tool. Fail
	// fast with a coded, actionable error so the model converts the file to
	// Markdown with the ally-anydoc skill and reads the converted output instead of
	// receiving a generic E_BINARY_FILE failure.
	if documentExtensionInRead(path) {
		return nil, codedToolError("E_DOCUMENT_UNSUPPORTED",
			fmt.Errorf("%s is an office/PDF document; read only supports plain text files. Convert it to Markdown first: load the ally-anydoc skill (e.g. npx -y @firecrawl/anydoc %s -o converted.md), then read converted.md", filepath.Base(path), filepath.Base(path)))
	}
	data, info, err := readTextFile(path)
	if err != nil {
		if toolErrorCode(err) == "E_FILE_TOO_LARGE" && req.StartLine < 0 {
			tail, size, tailErr := read.ReadTextTail(path)
			if tailErr != nil {
				return nil, tailErr
			}
			return func(rangeReq ReadFileRequest) (ReadFileResult, error) {
				if rangeReq.StartLine >= 0 {
					return ReadFileResult{}, err
				}
				return buildReadOnlyTailResult(displayPathForConfig(cfg, path), tail, size, -rangeReq.StartLine), nil
			}, nil
		}
		return nil, err
	}
	text, ending, _ := normalizeText(data)
	hash := read.HashBytes(data)
	displayPath := displayPathForConfig(cfg, path)
	return func(rangeReq ReadFileRequest) (ReadFileResult, error) {
		return formatTextReadResult(displayPath, text, ending, hash, info.Size(), rangeReq)
	}, nil
}

func buildReadOnlyTailResult(path string, data []byte, size int64, lines int) ReadFileResult {
	text, _, _ := normalizeText(data)
	parts, _ := splitLines(text)
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	body := strings.Join(parts, "\n")
	if len(body) > maxReadPreviewBytes {
		body = tailString(body, maxReadPreviewBytes)
	}
	notice := fmt.Sprintf("[Read-only tail, up to %d lines within the last %d bytes; absolute line numbers unavailable. Not an edit snapshot.]\n", lines, read.MaxTailBytes)
	return ReadFileResult{Path: path, Content: notice + body, Kind: "text", ContentFormat: "text", Editable: false, Size: size, Truncated: true, RangeStatus: "read_only_tail"}
}

// buildTextReadResult formats an already decoded text snapshot.
func buildTextReadResult(path string, data []byte, size int64, req ReadFileRequest) (ReadFileResult, error) {
	text, ending, _ := normalizeText(data)
	return formatTextReadResult(path, text, ending, read.HashBytes(data), size, req)
}

func formatTextReadResult(path, text, ending, sha256Hex string, size int64, req ReadFileRequest) (ReadFileResult, error) {
	preview, err := formatLineNumberReadPreviewRangeWithBudget(text, readRangeRequest{
		StartLine:     req.StartLine,
		EndLine:       req.EndLine,
		LineCount:     req.LineCount,
		ContextBefore: req.ContextBefore,
		ContextAfter:  req.ContextAfter,
	}, maxReadPreviewBytes)
	if err != nil {
		return ReadFileResult{}, err
	}
	return ReadFileResult{
		Path:                  path,
		Content:               preview.Content,
		RawContent:            preview.RawContent,
		Kind:                  "text",
		ContentFormat:         "line_numbers",
		Editable:              true,
		StartLine:             preview.StartLine,
		EndLine:               preview.EndLine,
		NextStartLine:         preview.NextStartLine,
		TotalLines:            preview.TotalLines,
		SHA256:                sha256Hex,
		Size:                  size,
		LineEnding:            ending,
		Truncated:             preview.Truncated,
		TruncatedLines:        preview.TruncatedLines,
		TruncatedLinesOmitted: preview.TruncatedLinesOmitted,
		RangeStatus:           preview.RangeStatus,
		EmptyRange:            preview.EmptyRange,
	}, nil
}

// documentExtensionInRead reports whether path looks like an office/PDF
// document the read tool deliberately does not parse. Reading one returns a
// coded E_DOCUMENT_UNSUPPORTED error pointing at the ally-anydoc skill instead of a
// generic binary-file failure.
func documentExtensionInRead(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".docx", ".pptx", ".xlsx", ".pdf":
		return true
	default:
		return false
	}
}

func countPlainTextLines(text string) int {
	if text == "" {
		return 0
	}
	lines := strings.Count(text, "\n") + 1
	if strings.HasSuffix(text, "\n") {
		lines--
	}
	return lines
}

func formatLineNumberReadPreviewRangeWithBudget(content string, req readRangeRequest, budgetBytes int) (readPreviewResult, error) {
	if req.LineCount > 0 && req.EndLine > 0 {
		return readPreviewResult{}, errors.New("lineCount and endLine are mutually exclusive")
	}
	if req.ContextBefore < 0 || req.ContextAfter < 0 {
		return readPreviewResult{}, errors.New("contextBefore/contextAfter must be non-negative")
	}

	tailRequest := req.StartLine < 0
	if tailRequest {
		if req.StartLine < -maxReadRangeLines {
			return readPreviewResult{}, fmt.Errorf("negative startLine must be between -%d and -1", maxReadRangeLines)
		}
		if req.EndLine != 0 || req.LineCount != 0 || req.ContextBefore != 0 || req.ContextAfter != 0 {
			return readPreviewResult{}, errors.New("negative startLine cannot be combined with endLine, lineCount, or context ranges")
		}
	}

	if len(content) == 0 {
		return readPreviewResult{
			Content:     "File is empty. Use create with overwrite=true to write content.",
			TotalLines:  0,
			StartLine:   1,
			EndLine:     0,
			RangeStatus: "empty_file",
			EmptyRange:  true,
		}, nil
	}

	// Count visible lines without strings.Split. A split would allocate one
	// string header per line (about 16 MiB for one million short lines) even
	// when the caller requests only a tiny range near EOF.
	total := countPlainTextLines(content)

	startLine := req.StartLine
	if tailRequest {
		tailCount := -startLine
		startLine = total - tailCount + 1
		if startLine < 1 {
			startLine = 1
		}
	} else {
		if startLine <= 0 {
			startLine = 1
		}
		if req.EndLine > 0 && req.EndLine < startLine {
			// Models occasionally reverse an explicit range. Normalize it before
			// the EOF check so 100..20 on a 50-line file safely becomes 20..50.
			req.EndLine, startLine = startLine, req.EndLine
		}
	}
	if startLine > total {
		return readPreviewResult{
			Content:     fmt.Sprintf("startLine %d is beyond end of file (%d lines total).", startLine, total),
			TotalLines:  total,
			StartLine:   startLine,
			EndLine:     0,
			RangeStatus: "beyond_eof",
			EmptyRange:  true,
		}, nil
	}

	baseEnd := total
	if !tailRequest {
		switch {
		case req.EndLine > 0:
			baseEnd = req.EndLine
		case req.LineCount > 0:
			baseEnd = startLine + req.LineCount - 1
		case req.ContextBefore > 0 || req.ContextAfter > 0:
			baseEnd = startLine
		}
	}

	start := startLine - req.ContextBefore
	if start < 1 {
		start = 1
	}
	end := baseEnd + req.ContextAfter
	if end > total {
		end = total
	}
	if end < start {
		return readPreviewResult{
			Content:     fmt.Sprintf("Requested range %d-%d is empty.", start, end),
			TotalLines:  total,
			StartLine:   start,
			EndLine:     0,
			RangeStatus: "empty_range",
			EmptyRange:  true,
		}, nil
	}

	rangeLimited := false
	if end-start+1 > maxReadRangeLines {
		end = start + maxReadRangeLines - 1
		rangeLimited = true
	}

	var rangeStartOffset int
	if tailRequest {
		rangeStartOffset = lineStartOffsetFromTail(content, total, start)
	} else {
		rangeStartOffset = lineStartOffset(content, start)
	}
	lineOffset := rangeStartOffset
	var numbered strings.Builder
	if budgetBytes > 0 {
		numbered.Grow(min(budgetBytes, len(content)-rangeStartOffset))
	}

	rawBudget := budgetBytes
	if rawBudget <= 0 {
		rawBudget = maxToolOutput
	}
	var raw strings.Builder
	raw.Grow(min(rawBudget, len(content)-rangeStartOffset))
	rawBytes := 0
	appendRaw := func(line string, newline bool) {
		if rawBytes >= rawBudget {
			return
		}
		remaining := rawBudget - rawBytes
		if newline && len(line)+1 <= remaining {
			raw.WriteString(line)
			raw.WriteByte('\n')
			rawBytes += len(line) + 1
			return
		}
		prefix := utf8Prefix(line, remaining)
		raw.WriteString(prefix)
		rawBytes += len(prefix)
	}

	actualEnd := start - 1
	budgetLimited := false
	truncatedLines := make([]int, 0, 2)
	truncatedLinesOmitted := false
	recordTruncatedLine := func(lineNum int) {
		if len(truncatedLines) < maxReportedTruncatedLines {
			truncatedLines = append(truncatedLines, lineNum)
		} else {
			truncatedLinesOmitted = true
		}
	}

	for lineNum := start; lineNum <= end; lineNum++ {
		lineEnd := len(content)
		nextOffset := len(content)
		if rel := strings.IndexByte(content[lineOffset:], '\n'); rel >= 0 {
			lineEnd = lineOffset + rel
			nextOffset = lineEnd + 1
		}
		lineContent := content[lineOffset:lineEnd]
		renderedLine, rawLine, lineWasTruncated := truncateReadLine(lineContent, maxReadLineChars)

		var prefixBuf [12]byte
		prefixStr := strconv.AppendInt(prefixBuf[:0], int64(lineNum), 10)
		prefixLen := len(prefixStr) + 2 // "N" + ": "
		separatorBytes := 0
		if numbered.Len() > 0 {
			separatorBytes = 1
		}
		needed := separatorBytes + prefixLen + len(renderedLine)
		if budgetBytes > 0 && numbered.Len()+needed > budgetBytes {
			budgetLimited = true
			if numbered.Len() == 0 {
				remaining := budgetBytes
				if remaining >= len(prefixStr) {
					numbered.Write(prefixStr)
					remaining -= len(prefixStr)
					if remaining >= 2 {
						numbered.WriteString(": ")
						remaining -= 2
					} else if remaining > 0 {
						numbered.WriteByte(':')
						remaining = 0
					}
				} else if remaining > 0 {
					numbered.Write(prefixStr[:remaining])
					remaining = 0
				}
				numbered.WriteString(utf8Prefix(renderedLine, remaining))
				raw.Reset()
				raw.WriteString(utf8Prefix(rawLine, rawBudget))
				rawBytes = raw.Len()
				actualEnd = start
				if lineWasTruncated {
					recordTruncatedLine(lineNum)
				}
			}
			break
		}

		if separatorBytes != 0 {
			numbered.WriteByte('\n')
		}
		numbered.Write(prefixStr)
		numbered.WriteString(": ")
		numbered.WriteString(renderedLine)
		appendRaw(rawLine, nextOffset > lineEnd)
		actualEnd = lineNum
		lineOffset = nextOffset
		if lineWasTruncated {
			recordTruncatedLine(lineNum)
		}
	}

	result := numbered.String()
	rawContent := raw.String()

	nextStartLine := 0
	requestedFullFile := req.EndLine == 0 && req.LineCount == 0 && req.ContextBefore == 0 && req.ContextAfter == 0 && !tailRequest
	pagedRequest := req.LineCount > 0
	if actualEnd < total && (budgetLimited || rangeLimited || pagedRequest || requestedFullFile) {
		nextStartLine = actualEnd + 1
		result += fmt.Sprintf("\n\n[Showing lines %d-%d of %d. Use startLine=%d to continue.]", start, actualEnd, total, nextStartLine)
	}

	status := "ok"
	if budgetLimited || rangeLimited || len(truncatedLines) > 0 || truncatedLinesOmitted {
		status = "truncated"
	}
	return readPreviewResult{
		Content:               result,
		RawContent:            rawContent,
		TotalLines:            total,
		StartLine:             start,
		EndLine:               actualEnd,
		NextStartLine:         nextStartLine,
		Truncated:             nextStartLine > 0 || budgetLimited || rangeLimited || len(truncatedLines) > 0 || truncatedLinesOmitted,
		TruncatedLines:        truncatedLines,
		TruncatedLinesOmitted: truncatedLinesOmitted,
		RangeStatus:           status,
	}, nil
}

// lineStartOffsetFromTail locates a visible line by scanning backwards. It
// avoids materializing line indexes and makes negative startLine reads cheap for
// files with many lines: one forward count plus one bounded-memory reverse scan.
func lineStartOffsetFromTail(content string, totalLines, startLine int) int {
	if startLine <= 1 {
		return 0
	}
	needed := totalLines - startLine + 1
	if needed <= 0 {
		return len(content)
	}
	index := len(content) - 1
	if index >= 0 && content[index] == '\n' {
		index--
	}
	found := 0
	for ; index >= 0; index-- {
		if content[index] != '\n' {
			continue
		}
		found++
		if found == needed {
			return index + 1
		}
	}
	return 0
}

// truncateReadLine keeps a bounded, UTF-8-valid preview of a single line. The
// scan stops as soon as the line exceeds the cap, so short lines pay only one
// pass and very long lines do not allocate a proportional copy.
func truncateReadLine(line string, maxChars int) (rendered, raw string, truncated bool) {
	if maxChars <= 0 || line == "" {
		return line, line, false
	}
	const marker = "..."
	const markerChars = 3
	keepChars := maxChars - markerChars
	if keepChars <= 0 {
		return marker, "", true
	}
	cutByte := -1
	count := 0
	for index := range line {
		count++
		if count == keepChars+1 {
			cutByte = index
		}
		if count > maxChars {
			if cutByte < 0 {
				return marker, "", true
			}
			return line[:cutByte] + marker, line[:cutByte], true
		}
	}
	return line, line, false
}

// lineStartOffset returns the byte offset of a visible 1-based line. Callers
// validate lineNum against countPlainTextLines first. It performs one linear
// scan and allocates no per-line metadata.
func lineStartOffset(content string, lineNum int) int {
	if lineNum <= 1 {
		return 0
	}
	offset := 0
	for current := 1; current < lineNum; current++ {
		rel := strings.IndexByte(content[offset:], '\n')
		if rel < 0 {
			return len(content)
		}
		offset += rel + 1
	}
	return offset
}

func utf8Prefix(text string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	// Step back only over an incomplete trailing rune (at most UTFMax-1
	// bytes). Bytes earlier in the text must not shorten the prefix: validation
	// output and git diffs may legitimately be GBK, and walking back to the
	// first invalid byte would drop almost everything.
	for back := 0; back < utf8.UTFMax-1 && cut > 0 && !utf8.RuneStart(text[cut]); back++ {
		cut--
	}
	return text[:cut]
}
