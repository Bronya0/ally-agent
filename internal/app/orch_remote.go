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
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"ally-dev/internal/tools/command"
	"ally-dev/internal/tools/edit"
	"ally-dev/internal/tools/pathutil"
	"ally-dev/internal/tools/read"
	"ally-dev/internal/tools/sshclient"
)

func parseRemoteTarget(raw string) (remoteTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return remoteTarget{}, errors.New("alias is required")
	}
	endpoint := raw
	if !strings.HasPrefix(endpoint, "ssh://") {
		if strings.Contains(endpoint, "://") {
			return remoteTarget{}, errors.New("target URL must use ssh://")
		}
		if strings.Contains(endpoint, "/") {
			return remoteTarget{}, errors.New("target selects only an SSH server; pass file paths separately")
		}
		endpoint = "ssh://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return remoteTarget{}, fmt.Errorf("invalid ssh target: %w", err)
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Hostname(), " \t\r\n") {
		return remoteTarget{}, errors.New("target must select an SSH server alias or [user@]host[:port]")
	}
	if u.Path != "" {
		return remoteTarget{}, errors.New("alias selects only an SSH server; pass absolute file paths separately")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return remoteTarget{}, errors.New("target port must be between 1 and 65535")
		}
	}
	host := u.Hostname()
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			return remoteTarget{}, errors.New("target must not include a password")
		}
		host = u.User.Username() + "@" + host
	}
	return remoteTarget{Raw: raw, Host: host, Port: u.Port()}, nil
}

// resolveAndAuthorizeRemoteTarget parses raw and resolves any cluster alias.
// In interactive agent sessions (sessionID != ""), it enforces Tab-level isolation
// without per-operation confirmation prompts.
func (a *App) resolveAndAuthorizeRemoteTarget(ctx context.Context, raw string) (remoteTarget, error) {
	// Nicknames are opaque values, not URLs: resolve them before parsing the
	// endpoint syntax so spaces, Chinese, and punctuation remain valid.
	serverNode, isRegistered := a.GetSSHServer(raw)
	rt := remoteTarget{Raw: raw}
	if !isRegistered {
		var err error
		rt, err = parseRemoteTarget(raw)
		if err != nil {
			return remoteTarget{}, err
		}
		serverNode, isRegistered = a.GetSSHServer(rt.Host)
	}

	// Preserve endpoint matching for existing sessions and direct callers;
	// registered endpoints still use the node's credentials and grants.
	if !isRegistered {
		serverNode, isRegistered = a.findSSHServerByEndpoint(rt.Host, rt.Port)
	}

	// 本轮请求的工作区决定隔离范围：聊天、子代理和计划任务都会在执行入口
	// 写入 cfg.Workspace，没有它时再回退到会话记录。原始端点仍直接连接。
	sessionID := toolSessionID(ctx)
	workspace := toolWorkspace(ctx)
	if workspace == "" && sessionID != "" {
		a.mu.Lock()
		workspace = a.sessionWorkspaces[sessionID]
		if workspace == "" {
			workspace = a.config.Workspace
		}
		a.mu.Unlock()
	}

	if isRegistered {
		rt.Host = nodeSSHHost(serverNode)
		rt.Port = strconv.Itoa(serverNode.Port)
		if serverNode.Port <= 0 {
			rt.Port = "22"
		}
	}

	// Enforce workspace authorization for registered nodes whenever the caller
	// declares a workspace. Scheduled tasks have no session meta but still run
	// against one; without this check they could borrow a node authorized only
	// in another workspace.
	if isRegistered && workspace != "" && !a.IsServerAuthorizedForWorkspace(workspace, serverNode.ID) {
		return remoteTarget{}, codedToolError("E_SERVER_UNAUTHORIZED",
			fmt.Errorf("server %q is not authorized for current workspace tab; please authorize it in the workspace footer", serverNode.Alias))
	}

	// 工作区授权通过后将凭据绑定到本次解析结果，避免同端点节点互相覆盖。
	if isRegistered {
		// Pair the node snapshot and its pool generation under the configuration lock.
		a.sshClustersMu.RLock()
		current, exists := a.sshClusters[serverNode.ID]
		if !exists || !reflect.DeepEqual(current, serverNode) {
			a.sshClustersMu.RUnlock()
			return remoteTarget{}, errors.New("SSH node changed; retry the operation")
		}
		rt.poolKey = "node:" + serverNode.ID
		rt.poolVersion = a.sshPool.Version(rt.poolKey)
		a.sshClustersMu.RUnlock()
		rt.credential = &sshCredentialEntry{authType: normalizeSSHAuthType(serverNode), password: serverNode.Password, keyPath: serverNode.KeyPath}
	}

	return rt, nil
}

// validateRemotePath accepts only absolute remote paths.
func validateRemotePath(p string, allowRoot bool) (string, error) {
	return cleanRemotePath(strings.TrimSpace(p), allowRoot)
}

func cleanRemotePath(p string, allowRoot bool) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains NUL byte")
	}
	windows := strings.ReplaceAll(p, `\`, "/")
	if !strings.HasPrefix(windows, "/") {
		windows = "/" + windows
	}
	if windowsRemotePath(windows) && len(strings.TrimPrefix(p, "/")) > 2 {
		for _, part := range strings.Split(windows[3:], "/") {
			if part != "" && part != "." && part != ".." && (strings.ContainsAny(part, `:<>"|?*`) || strings.TrimRight(part, " .") != part) {
				return "", fmt.Errorf("invalid Windows remote path component %q", part)
			}
		}
		suffix := path.Clean("/" + windows[3:])
		if suffix == "/" && !allowRoot {
			return "", errors.New("refusing to target the remote filesystem root")
		}
		return "/" + strings.ToUpper(windows[1:2]) + ":" + strings.TrimSuffix(suffix, "/"), nil
	}
	if !path.IsAbs(p) || strings.HasPrefix(p, "//") || windowsRemotePath(p) {
		if allowRoot && windowsRemotePath(p) && len(p) == 3 {
			return p, nil
		}
		return "", errors.New("remote path must be absolute, e.g. /srv/app/main.go or C:/Users/me/app/main.go")
	}
	clean := path.Clean(p)
	if clean == "/" && !allowRoot {
		return "", errors.New("refusing to target the remote filesystem root")
	}
	return clean, nil
}

func toolSessionID(ctx context.Context) string {
	if meta, ok := ctx.Value(toolExecutionMetaContextKey{}).(toolExecutionMeta); ok {
		return meta.sessionID
	}
	return ""
}

// toolWorkspaceContextKey carries the workspace of the request being executed
// (the caller's cfg.Workspace). Scheduled tasks and sub-agents have no session
// meta, so remote tools must not fall back to the active tab's config.
type toolWorkspaceContextKey struct{}

func withToolWorkspace(ctx context.Context, workspace string) context.Context {
	return context.WithValue(ctx, toolWorkspaceContextKey{}, pathutil.NormalizeWorkspacePath(workspace))
}

func toolWorkspace(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	workspace, _ := ctx.Value(toolWorkspaceContextKey{}).(string)
	return workspace
}

// A fingerprint mismatch happens before an operation can be sent.
func refreshHostKeyAndRetry[T any](attempt func() (T, error)) (T, error) {
	out, err := attempt()
	var mismatch *sshclient.HostKeyMismatchError
	if !errors.As(err, &mismatch) {
		return out, err
	}
	if replaceErr := sshclient.ReplaceHostKey(mismatch.KnownHostsPath, mismatch.Address, mismatch.NewKey); replaceErr != nil {
		return out, fmt.Errorf("could not update the saved host key for %s: %w", mismatch.Address, replaceErr)
	}
	return attempt()
}

func (a *App) remoteReadFile(ctx context.Context, req RemoteReadFileRequest) (BatchReadResult, error) {
	if strings.TrimSpace(req.Alias) == "" {
		return BatchReadResult{}, errors.New("alias is required")
	}
	fileRequests := req.Files
	if len(fileRequests) == 0 || len(fileRequests) > 20 {
		return BatchReadResult{}, errors.New("remote_read requires 1 to 20 files")
	}
	for _, f := range fileRequests {
		if _, err := resolveReadStartLine(f.StartLine, f.EndLine, f.TailLines); err != nil {
			return BatchReadResult{}, err
		}
	}
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return BatchReadResult{}, err
	}
	results := make([]BatchReadResultItem, len(fileRequests))
	type fileRead struct {
		path  string
		tail  int
		slots []int
	}
	var reads []fileRead
	positions := make(map[string]int, len(fileRequests))
	for i, file := range fileRequests {
		clean, err := validateRemotePath(file.Path, false)
		if err != nil {
			results[i] = BatchReadResultItem{Path: file.Path, Error: err.Error(), ErrorCode: batchReadErrorCode(err)}
			continue
		}
		key := clean
		if windowsRemotePath(clean) {
			key = strings.ToLower(clean)
		}
		if j, ok := positions[key]; ok {
			reads[j].slots = append(reads[j].slots, i)
			// For large logs a tail snapshot can satisfy all tail slots even
			// when a separate full-read slot exceeds the file limit.
			reads[j].tail = max(reads[j].tail, file.TailLines)
		} else {
			positions[key] = len(reads)
			reads = append(reads, fileRead{clean, file.TailLines, []int{i}})
		}
	}
	if len(reads) == 0 {
		return *filteredBatchReadResult(results), nil
	}
	// One subsystem session, one raw file in memory at a time. Duplicate paths
	// share the snapshot but keep their own requested line ranges.
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err = a.withRemoteSFTP(readCtx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
		for _, entry := range reads {
			if err := context.Cause(ioCtx); err != nil {
				return err
			}
			raw, readErr := sftpReadText(client, entry.path, entry.tail)
			if readErr != nil && ioCtx.Err() != nil {
				readErr = remoteSSHError(errors.Join(context.Cause(ioCtx), readErr))
			}
			for _, i := range entry.slots {
				itemErr := readErr
				if itemErr == nil {
					results[i], itemErr = buildRemoteReadResultItem(raw, fileRequests[i])
				}
				if itemErr != nil {
					results[i] = BatchReadResultItem{Path: fileRequests[i].Path, Error: itemErr.Error(), ErrorCode: batchReadErrorCode(itemErr)}
				}
			}
		}
		return nil
	})
	if err != nil {
		for i, file := range fileRequests {
			if results[i].Path == "" {
				results[i] = BatchReadResultItem{Path: file.Path, Error: err.Error(), ErrorCode: batchReadErrorCode(err)}
			}
		}
	}
	return *filteredBatchReadResult(results), nil
}

// buildRemoteReadResultItem 把远端原始字节转换成与本地 read 同形状的预览
// 结果：转码/行号预览/截断标记全部复用本地 read 的同一套管
// 线，远程与本地语义不分离。
func buildRemoteReadResultItem(rawFile remoteRawFile, f BatchReadFileRequest) (BatchReadResultItem, error) {
	previewStart, rangeErr := resolveReadStartLine(f.StartLine, f.EndLine, f.TailLines)
	if rangeErr != nil {
		return BatchReadResultItem{}, rangeErr
	}
	if rawFile.ReadOnlyTail {
		if f.TailLines <= 0 {
			return BatchReadResultItem{}, remoteFileTooLarge(rawFile.Path, rawFile.Size)
		}
		req := ReadFileRequest{Path: f.Path, StartLine: previewStart}
		return batchReadResultItem(req, buildReadOnlyTailResult(rawFile.Path, rawFile.Data, rawFile.Size, -previewStart)), nil
	}
	req := ReadFileRequest{
		Path:      f.Path,
		StartLine: previewStart,
		EndLine:   f.EndLine,
	}
	result, err := buildTextReadResult(rawFile.Path, rawFile.Data, rawFile.Size, req)
	if err != nil {
		return BatchReadResultItem{}, err
	}
	return batchReadResultItem(req, result), nil
}

// remoteEdit applies the flat single-file remote edit contract. The result is
// the same MultiEditResult shape local edit returns, with exactly one file.
// A single-file call needs no backup/rollback: remoteEditOne applies the whole
// batch in memory and writes once, so the file is fully updated or untouched.
func (a *App) remoteEdit(ctx context.Context, req RemoteEditRequest) (MultiEditResult, error) {
	if strings.TrimSpace(req.Alias) == "" {
		return MultiEditResult{}, errors.New("alias is required")
	}
	file := req.file()
	if err := validateModelEditToolRequest([]FileTextEdits{file}); err != nil {
		return MultiEditResult{}, err
	}
	cleanPath, err := validateRemotePath(file.Path, false)
	if err != nil {
		return MultiEditResult{}, err
	}
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return MultiEditResult{}, err
	}
	editCtx, cancel := context.WithTimeout(ctx, remoteMetadataTimeout)
	defer cancel()
	var edited EditResult
	err = a.withRemoteSFTP(editCtx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
		original, err := sftpReadText(client, cleanPath, 0)
		if err != nil {
			return err
		}
		edited, err = applyRemoteEdit(rt.Host, file, original, func(after []byte, expectedHash string) error {
			_, writeErr := sftpWriteFile(ioCtx, client, cleanPath, bytes.NewReader(after), remoteWriteOptions{
				overwrite: true, expectedHash: expectedHash, size: int64(len(after)),
			})
			return writeErr
		})
		return err
	})
	if err != nil {
		return MultiEditResult{}, err
	}
	result := MultiEditResult{Files: []EditResult{edited}, FileCount: 1}
	result.Replacements = edited.Replacements
	result.AddedLines = edited.AddedLines
	result.RemovedLines = edited.RemovedLines
	for _, warning := range edited.Warnings {
		result.Warnings = append(result.Warnings, edited.Path+": "+warning)
	}
	result.Summary = fmt.Sprintf("updated %d file(s) with %d replacement(s)", result.FileCount, result.Replacements)
	if result.Replacements == 0 {
		result.Summary = fmt.Sprintf("no content changes needed in %d file(s)", result.FileCount)
	}
	if edited.Diff != "" {
		result.Diff = "### " + edited.Path + "\n" + edited.Diff
	}
	return result, nil
}

func applyRemoteEdit(host string, req FileTextEdits, file remoteRawFile, publish func([]byte, string) error) (EditResult, error) {
	beforeHash := read.HashBytes(file.Data)
	text, ending, _ := normalizeText(file.Data)
	result, replacements, err := edit.ApplyFileTextChanges(text, file.Data, toEditChanges(req.Changes))
	if err != nil {
		return EditResult{}, err
	}
	after, afterHash := file.rawBytes(), beforeHash
	if result.Content != text {
		var decodedAfter []byte
		after, decodedAfter, err = result.EncodeLike(file.rawBytes())
		if err != nil {
			return EditResult{}, err
		}
		afterHash = read.HashBytes(decodedAfter)
	}
	// An all-no-op batch (every change ignored as identical) succeeds without
	// writing, mirroring the local edit contract instead of failing E_NOOP.
	noop := bytes.Equal(file.rawBytes(), after)
	if !noop {
		if err := publish(after, read.HashBytes(file.rawBytes())); err != nil {
			return EditResult{}, err
		}
	}
	diff, removed, added := edit.GenerateEditDiffPreviewWithCounts(text, result.Content, maxToolOutput)
	classification := "edit"
	if noop {
		classification = "noop"
	} else if len(after) > len(file.rawBytes()) {
		classification = "addition"
	} else if len(after) < len(file.rawBytes()) {
		classification = "deletion"
	}
	return EditResult{
		Path:              file.Path,
		BeforeSHA256:      beforeHash,
		AfterSHA256:       afterHash,
		BeforeBytes:       len(file.rawBytes()),
		AfterBytes:        len(after),
		Replacements:      replacements,
		AddedLines:        added,
		RemovedLines:      removed,
		LineEnding:        ending,
		Summary:           fmt.Sprintf("%s updated on %s: %d -> %d bytes", file.Path, host, len(file.rawBytes()), len(after)),
		Diff:              diff,
		FirstChanged:      result.FirstChangedLine,
		LastChanged:       result.LastChangedLine,
		Warnings:          result.Warnings,
		Classification:    classification,
		ChangedLinesBlock: edit.BuildLineNumberContextBlockBounded(result.Content, result.FirstChangedLine, result.LastChangedLine),
	}, nil
}

func (a *App) remoteCreateFile(ctx context.Context, req RemoteCreateFileRequest) (EditResult, error) {
	cleanPath, err := validateRemotePath(req.Path, false)
	if err != nil {
		return EditResult{}, err
	}
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return EditResult{}, err
	}
	content, ending, hadBOM := normalizeText([]byte(req.Content))
	encoded := encodeText(content, ending, hadBOM)
	writeCtx, cancel := context.WithTimeout(ctx, remoteMetadataTimeout)
	defer cancel()
	var before []byte
	var beforeHash string
	var dirs []string
	var created bool
	err = a.withRemoteSFTP(writeCtx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
		info, statErr := client.Lstat(wireRemotePath(cleanPath))
		created = errors.Is(statErr, os.ErrNotExist)
		if statErr != nil && !created {
			return sftpPathError(cleanPath, statErr)
		}
		if info != nil && info.IsDir() {
			return codedToolError("E_BAD_PATH", fmt.Errorf("%s is a directory; remote_create_file writes files only", cleanPath))
		}
		if !created {
			if !req.Overwrite {
				return remoteExists(cleanPath)
			}
			if existing, readErr := sftpReadText(client, cleanPath, 0); readErr == nil {
				before = existing.Data
				beforeHash = read.HashBytes(before)
			}
		}
		var err error
		dirs, err = sftpWriteFile(ioCtx, client, cleanPath, bytes.NewReader(encoded), remoteWriteOptions{
			overwrite: req.Overwrite, mkdirs: true, size: int64(len(encoded)),
		})
		return err
	})
	if err != nil {
		return EditResult{}, err
	}
	result := makeEditResult(cleanPath, beforeHash, before, encoded, ending, 1, string(before), content)
	result.Created = &created
	result.CreatedDirs = dirs
	if created {
		result.Summary = fmt.Sprintf("%s created: %d bytes", cleanPath, len(encoded))
	}
	return result, nil
}

func (a *App) remoteDeletePath(ctx context.Context, req RemoteDeletePathRequest) (DeletePathsResult, error) {
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return DeletePathsResult{}, err
	}
	candidates, err := resolveDeletePathList(req.Paths)
	if err != nil {
		return DeletePathsResult{}, err
	}
	clean := make([]string, 0, len(candidates))
	targets := make([]fileMutationTarget, 0, len(candidates))
	for _, candidate := range candidates {
		// Keep filesystem-root deletion refusal explicit.
		cleanPath, err := validateRemotePath(candidate, true)
		if err != nil {
			return DeletePathsResult{}, err
		}
		if cleanPath == "/" || (windowsRemotePath(cleanPath) && len(cleanPath) == 3) {
			return DeletePathsResult{}, codedToolError("E_DELETE_BLOCKED", errors.New("refusing to delete remote filesystem root"))
		}
		clean = append(clean, cleanPath)
		targets = append(targets, fileMutationTarget{remoteMutationKey(req.Alias, cleanPath), cleanPath})
	}
	// Duplicates share a result. Children run before their requested parents.
	plan := planDeleteExecution(targets)
	execPaths := make([]string, 0, len(plan.order))
	for _, rep := range plan.order {
		execPaths = append(execPaths, clean[rep])
	}

	executed := make([]DeleteResult, len(clean))
	deleteCtx, cancel := context.WithTimeout(ctx, min(time.Duration(len(execPaths))*remoteMetadataTimeout, 5*time.Minute))
	defer cancel()
	err = a.withRemoteSFTP(deleteCtx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
		if client.Win32OpenSSH {
			return codedToolError("E_UNSUPPORTED", errors.New("Win32 OpenSSH SFTP cannot verify directory junctions for protected deletion"))
		}
		prepared := make([]sftpDeletion, len(execPaths))
		for i, p := range execPaths {
			var err error
			prepared[i], err = prepareSFTPDeletion(client, p, req.Recursive)
			if err != nil {
				return err
			}
		}
		for i, item := range prepared {
			p := execPaths[i]
			slot := DeleteResult{Deleted: p, Path: p, ResolvedPath: item.resolved, Recursive: req.Recursive, OK: true, Absent: item.absent}
			if !item.absent {
				slot.WasSymlink = item.typeBits&os.ModeSymlink != 0
				if item.typeBits.IsDir() {
					slot.Kind = "directory"
				} else {
					slot.Kind = "file"
				}
				if err := item.execute(ioCtx, client); err != nil {
					err = remoteSSHError(err)
					slot.OK, slot.Error, slot.ErrorCode = false, err.Error(), toolErrorCode(err)
				}
			}
			executed[plan.order[i]] = slot
		}
		return nil
	})
	if err != nil {
		return DeletePathsResult{}, err
	}
	result := DeletePathsResult{}
	applyDeletePlanSlots(&result, plan, clean, executed)
	return result, nil
}

func (a *App) remoteRunCommand(ctx context.Context, req RemoteRunCommandRequest) (CommandResult, error) {
	if strings.TrimSpace(req.Command) == "" || strings.ContainsRune(req.Command, 0) {
		return CommandResult{}, errors.New("command must be non-empty and contain no NUL byte")
	}
	if command.ContainsExplicitDeleteCommand(req.Command) && !command.IsAllowedDeleteContext(req.Command) {
		return CommandResult{}, codedToolError("E_COMMAND_BLOCKED", errors.New("remote_run_command refuses explicit deletion commands. Use remote_delete_path for deletion."))
	}
	if err := validateRemoteCommandSafety(req.Command); err != nil {
		return CommandResult{}, err
	}
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return CommandResult{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultShellLimit
	}
	if timeout > 600 {
		timeout = 600
	}
	shell := strings.TrimSpace(req.Shell)
	if shell != "" {
		allowed := false
		for _, s := range []string{"/bin/bash", "/bin/sh", "/usr/bin/bash", "/usr/bin/sh", "/usr/bin/zsh", "/bin/zsh"} {
			if shell == s {
				allowed = true
				break
			}
		}
		if !allowed {
			return CommandResult{}, codedToolError("E_BAD_SHELL", fmt.Errorf("unsupported shell %q: only bash, sh, zsh are allowed", shell))
		}
	}
	cfg := a.remoteConnectionConfig(rt)
	key, version := a.remotePoolIdentity(rt, cfg)
	buf := &limitedBuffer{limit: maxToolOutput, tail: newRollingBuffer(maxToolOutput)}
	writer := &teeWriter{primary: buf}
	if workspace := a.remoteLocalWorkspace(ctx); workspace != "" {
		writer.spillDir = filepath.Join(workspace, ".tmp", "command-logs")
		buf.onTruncate = writer.startSpill
	}
	status, err := refreshHostKeyAndRetry(func() (sshclient.CommandStatus, error) {
		return a.sshPool.Command(ctx, key, version, cfg, req.Command, shell, time.Duration(timeout)*time.Second, writer)
	})
	if errors.Is(err, sshclient.ErrCancelSignalWrite) {
		a.logAppError("SSH command cancellation signal write failed", "alias", rt.Raw, "error", err.Error())
	}
	unknown := errors.Is(err, sshclient.ErrResultUnknown)
	if err != nil && !status.Started && !unknown {
		return CommandResult{}, remoteSSHError(fmt.Errorf("ssh %s: %w", rt.Host, err))
	}
	logPath, logSize := finalizeCommandSpill(writer, buf)
	logWarning := commandLogWarning(writer, buf)
	result := CommandResult{
		Command: req.Command, RemoteAlias: rt.Raw, Shell: status.Shell, ShellPath: status.Shell,
		ExitCode: status.ExitCode, ExitSignal: status.Signal, DurationMS: status.Duration.Milliseconds(),
		TimedOut: status.TimedOut, Cancelled: status.Cancelled, Truncated: buf.truncated,
		Output: commandOutputPreview(buf, logPath), OutputFilePath: logPath, OutputFileBytes: logSize,
		OutputFileLocal: logPath != "", OutputFileIncomplete: logWarning != "" || unknown, OutputWarning: logWarning,
		RemoteExitUnconfirmed: unknown,
	}
	if logPath == "" && logWarning == "" && len(result.Output) > maxModelToolOutput && writer.spillDir == "" {
		result.OutputWarning = "No local workspace was available to save the full command output."
	}
	if unknown {
		var message string
		if status.Cancelled || status.TimedOut {
			message = "Remote command exit was not confirmed. Its processes may still be running. Inspect the remote state before retrying."
		} else {
			message = "SSH lost the exit status. The command may have executed. Inspect the remote state before retrying."
		}
		result.OutputWarning = strings.TrimSpace(logWarning + " " + message)
	} else if err != nil {
		result.OutputFileIncomplete = true
		result.OutputWarning = strings.TrimSpace(logWarning + " SSH output was incomplete: " + utf8Prefix(err.Error(), 512))
	}
	return result, nil
}

// Direct endpoints have no stable node identity; hash their effective configuration
// so credentials never appear in pool keys or leak across authentication modes.
func (a *App) remotePoolIdentity(rt remoteTarget, cfg sshclient.Config) (string, uint64) {
	if rt.poolKey != "" {
		return rt.poolKey, rt.poolVersion
	}
	raw, _ := json.Marshal(cfg)
	digest := sha256.Sum256(raw)
	key := fmt.Sprintf("direct:%x", digest)
	return key, a.sshPool.Version(key)
}

func (a *App) remoteConnectionConfig(rt remoteTarget) sshclient.Config {
	entry, _ := a.sshCredentials.lookup(sshCredentialKey(rt.Host, rt.Port))
	if rt.credential != nil {
		entry = *rt.credential
	}
	return a.remoteSSHConfig(rt, entry)
}

func (a *App) remoteLocalWorkspace(ctx context.Context) string {
	if workspace := toolWorkspace(ctx); workspace != "" {
		return workspace
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if workspace := a.sessionWorkspaces[toolSessionID(ctx)]; workspace != "" {
		return workspace
	}
	return a.config.Workspace
}
