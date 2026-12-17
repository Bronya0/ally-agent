// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"ally-dev/internal/tools/pathutil"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/internal/tools/sshclient"
)

type RemoteTransferFile struct {
	LocalPath  string `json:"localPath"`
	RemotePath string `json:"remotePath"`
}

type RemoteTransferRequest struct {
	Alias     string               `json:"alias"`
	Action    string               `json:"action"`
	Files     []RemoteTransferFile `json:"files"`
	Overwrite bool                 `json:"overwrite,omitempty"`
}

type RemoteTransferFileResult struct {
	RemoteTransferFile
	OK         bool   `json:"ok"`
	Skipped    bool   `json:"skipped,omitempty"`
	TotalBytes int64  `json:"totalBytes"`
	Error      string `json:"error,omitempty"`
	ErrorCode  string `json:"errorCode,omitempty"`
}

type RemoteTransferResult struct {
	Action       string                     `json:"action"`
	Alias        string                     `json:"alias"`
	Files        []RemoteTransferFileResult `json:"files"`
	TotalBytes   int64                      `json:"totalBytes"`
	FileCount    int                        `json:"fileCount"`
	FailedCount  int                        `json:"failedCount"`
	SkippedCount int                        `json:"skippedCount"`
	Summary      string                     `json:"summary"`
}

type remoteTransferStats struct {
	TotalBytes int64
	Mode       uint32
	ModTime    int64
}

type remoteTransferFilePlan struct {
	RemoteTransferFile
	localAbs string
}

func planRemoteTransferFiles(workspace, action string, files []RemoteTransferFile) ([]remoteTransferFilePlan, error) {
	if len(files) == 0 || len(files) > toolshared.RemoteTransferFileLimit {
		return nil, codedToolError("E_BAD_ARGS", fmt.Errorf("files must contain 1 to %d file mappings", toolshared.RemoteTransferFileLimit))
	}
	plan := make([]remoteTransferFilePlan, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		if strings.TrimSpace(file.LocalPath) == "" || strings.TrimSpace(file.RemotePath) == "" {
			return nil, codedToolError("E_BAD_ARGS", errors.New("each file requires localPath and remotePath"))
		}
		remotePath, err := validateRemotePath(file.RemotePath, false)
		if err != nil {
			return nil, codedToolError("E_BAD_ARGS", err)
		}
		localAbs, err := pathutil.SafeJoin(pathRuntime, []string{workspace}, file.LocalPath)
		if err != nil {
			return nil, codedToolError("E_PATH_OUTSIDE", err)
		}
		rel, err := filepath.Rel(workspace, localAbs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, codedToolError("E_PATH_OUTSIDE", errors.New("localPath must name a file inside the workspace"))
		}
		_, localAbs, err = resolveLocalTransferPath(workspace, localAbs)
		if err != nil {
			return nil, err
		}
		key := remotePath
		if windowsRemotePath(key) {
			key = strings.ToLower(key)
		}
		if action == "download" {
			key = pathutil.CanonicalPath(localAbs)
			if pathutil.IsWindows {
				key = strings.ToLower(key)
			}
		}
		if seen[key] {
			return nil, codedToolError("E_BAD_ARGS", errors.New("files must not contain duplicate destinations"))
		}
		seen[key] = true
		plan = append(plan, remoteTransferFilePlan{RemoteTransferFile: RemoteTransferFile{LocalPath: filepath.ToSlash(rel), RemotePath: remotePath}, localAbs: localAbs})
	}
	return plan, nil
}

// Size discovery is best effort. Leave validation and stop-on-error ordering to the batch.
func remoteTransferSize(ctx context.Context, client *sshclient.SFTPClient, workspace, action string, plan []remoteTransferFilePlan) (int64, bool) {
	var root *os.Root
	if action == "upload" {
		var err error
		root, err = os.OpenRoot(workspace)
		if err != nil {
			return 0, false
		}
		defer root.Close()
	}
	var total int64
	for _, file := range plan {
		if blocked, _ := blockedSensitiveRead(file.localAbs); blocked || ctx.Err() != nil {
			return 0, false
		}
		var info os.FileInfo
		var err error
		if action == "upload" {
			rel, e := filepath.Rel(workspace, file.localAbs)
			if e != nil {
				return 0, false
			}
			info, err = root.Lstat(rel)
		} else {
			info, err = client.Lstat(wireRemotePath(file.RemotePath))
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || total+info.Size() < total {
			return 0, false
		}
		total += info.Size()
	}
	return total, true
}

type transferCounter struct{ bytes atomic.Int64 }

func (c *transferCounter) Write(p []byte) (int, error) {
	c.bytes.Add(int64(len(p)))
	return len(p), nil
}

func (a *App) trackRemoteTransfer(ctx context.Context, meta toolExecutionMeta, total int64) (*transferCounter, func()) {
	counter := &transferCounter{}
	emit := func(done int64) {
		a.emit(toolUpdateEvent, map[string]any{
			"runId": meta.runID, "sessionId": meta.sessionID, "toolBatchId": meta.toolBatchID,
			"toolCallIndex": meta.toolCallIndex, "toolCallId": meta.toolCallID, "name": meta.toolName,
			"transferBytes": done, "transferTotal": total,
		})
	}
	emit(0)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var last int64
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n := counter.bytes.Load(); n != last {
					emit(n)
					last = n
				}
			}
		}
	}()
	return counter, func() { close(stop); <-stopped }
}

func (a *App) executeRemoteTransfer(ctx context.Context, req RemoteTransferRequest) (RemoteTransferResult, error) {
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	if req.Action != "upload" && req.Action != "download" {
		return RemoteTransferResult{}, codedToolError("E_BAD_ARGS", errors.New("action must be 'upload' or 'download'"))
	}
	if strings.TrimSpace(req.Alias) == "" {
		return RemoteTransferResult{}, codedToolError("E_BAD_ARGS", errors.New("alias is required"))
	}
	rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, req.Alias)
	if err != nil {
		return RemoteTransferResult{}, err
	}
	workspace := a.remoteLocalWorkspace(ctx)
	if workspace == "" {
		return RemoteTransferResult{}, errors.New("no workspace configured for local transfer")
	}
	plan, err := planRemoteTransferFiles(workspace, req.Action, req.Files)
	if err != nil {
		return RemoteTransferResult{}, err
	}
	var result RemoteTransferResult
	err = a.withRemoteSFTP(ctx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
		var counter *transferCounter
		if meta, ok := ctx.Value(toolExecutionMetaContextKey{}).(toolExecutionMeta); ok && meta.toolCallID != "" && a.events != nil {
			if total, known := remoteTransferSize(ioCtx, client, workspace, req.Action, plan); known {
				var stop func()
				counter, stop = a.trackRemoteTransfer(ioCtx, meta, total)
				defer stop()
			}
		}
		result = runRemoteTransferBatch(ioCtx, req, plan, func(file remoteTransferFilePlan) (int64, error) {
			return transferRemoteFile(ioCtx, req.Action, workspace, file.localAbs, file.RemotePath, req.Overwrite,
				func(p remoteTransferSpec, src io.Reader, dst io.Writer) (remoteTransferStats, error) {
					if req.Action == "upload" {
						if counter != nil {
							src = io.TeeReader(src, counter)
						}
						_, err := sftpWriteFile(ioCtx, client, p.path, src, remoteWriteOptions{
							overwrite: req.Overwrite, mkdirs: true, size: p.TotalBytes,
							mode: os.FileMode(p.Mode), mtime: time.Unix(p.ModTime, 0),
						})
						if err != nil {
							return remoteTransferStats{}, err
						}
						return p.remoteTransferStats, nil
					}
					if counter != nil {
						dst = io.MultiWriter(dst, counter)
					}
					return sftpDownloadFile(ioCtx, client, p.path, dst)
				})
		})
		return nil
	})
	return result, err
}

// Stop on the first error, retaining completed files and marking the rest skipped.
func runRemoteTransferBatch(ctx context.Context, req RemoteTransferRequest, plan []remoteTransferFilePlan, transfer func(remoteTransferFilePlan) (int64, error)) RemoteTransferResult {
	result := RemoteTransferResult{Action: req.Action, Alias: req.Alias, Files: make([]RemoteTransferFileResult, len(plan)), SkippedCount: len(plan)}
	for i, file := range plan {
		result.Files[i] = RemoteTransferFileResult{RemoteTransferFile: file.RemoteTransferFile, Skipped: true}
	}
	for i, file := range plan {
		item := &result.Files[i]
		if err := remoteSSHError(context.Cause(ctx)); err != nil {
			item.Error = fmt.Sprintf("not transferred: %v", err)
			item.ErrorCode = toolErrorCode(err)
			break
		}
		item.Skipped = false
		result.SkippedCount--
		var err error
		item.TotalBytes, err = transfer(file)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil && !errors.Is(err, cause) && toolErrorCode(err) == "" {
				err = errors.Join(cause, err)
			}
			err = remoteSSHError(err)
			item.Error, item.ErrorCode = err.Error(), toolErrorCode(err)
			result.FailedCount++
			break
		}
		item.OK = true
		result.FileCount++
		result.TotalBytes += item.TotalBytes
	}
	result.Summary = fmt.Sprintf("%d files transferred, %d failed, %d not transferred (%d bytes)", result.FileCount, result.FailedCount, result.SkippedCount, result.TotalBytes)
	return result
}

// Resolve parents before opening a bounded workspace handle. Keep the leaf
// name so atomic download replacement never follows a destination symlink.
func resolveLocalTransferPath(workspace, localAbs string) (string, string, error) {
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", "", err
	}
	parent, err := evalExistingPrefix(filepath.Dir(localAbs))
	if err != nil {
		return "", "", err
	}
	if !pathutil.InsideRoot(root, parent) {
		return "", "", codedToolError("E_PATH_OUTSIDE", errors.New("local transfer parent resolves outside workspace"))
	}
	parentRel, err := filepath.Rel(root, parent)
	if err != nil {
		return "", "", err
	}
	return workspace, filepath.Join(workspace, parentRel, filepath.Base(localAbs)), nil
}

type remoteTransferSpec struct {
	path string
	remoteTransferStats
}

type remoteTransferStream func(remoteTransferSpec, io.Reader, io.Writer) (remoteTransferStats, error)

func sftpDownloadFile(ctx context.Context, client *sshclient.SFTPClient, p string, destination io.Writer) (remoteTransferStats, error) {
	file, info, err := sftpOpenRegular(client, p, false)
	if err != nil {
		return remoteTransferStats{}, err
	}
	defer file.Close()
	read, err := file.WriteTo(&remoteBoundedWriter{ctx: ctx, w: destination, left: info.Size()})
	if err != nil {
		return remoteTransferStats{}, sftpPathError(p, err)
	}
	if read != info.Size() {
		return remoteTransferStats{}, fmt.Errorf("remote download source %s changed size: read %d, expected %d bytes", p, read, info.Size())
	}
	return remoteTransferStats{TotalBytes: read, Mode: uint32(info.Mode().Perm()), ModTime: info.ModTime().Unix()}, nil
}

func transferRemoteFile(ctx context.Context, action, workspace, localAbs, remotePath string, overwrite bool, run remoteTransferStream) (int64, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	localRel, err := filepath.Rel(workspace, localAbs)
	if err != nil || localRel == "." || localRel == ".." || strings.HasPrefix(localRel, ".."+string(filepath.Separator)) {
		return 0, codedToolError("E_PATH_OUTSIDE", errors.New("localPath must name a file inside the workspace"))
	}
	payload := remoteTransferSpec{path: remotePath}
	if blocked, reason := blockedSensitiveRead(localAbs); blocked {
		return 0, codedToolError("E_PROTECTED_PATH", fmt.Errorf("%s rejected: %s", action, reason))
	}
	if action == "upload" {
		info, err := root.Lstat(localRel)
		if err != nil {
			return 0, toolshared.PathError(localAbs, err)
		}
		if !info.Mode().IsRegular() {
			return 0, codedToolError("E_BAD_ARGS", errors.New("upload source must be a regular file; directories and symlinks are not supported"))
		}
		file, err := root.Open(localRel)
		if err != nil {
			return 0, toolshared.PathError(localAbs, err)
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil {
			return 0, err
		}
		if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return 0, errors.New("local source changed before transfer")
		}
		payload.TotalBytes, payload.Mode, payload.ModTime = opened.Size(), uint32(opened.Mode().Perm()&^0o022), opened.ModTime().Unix()
		if payload.Mode == 0 {
			payload.Mode = 0o644
		}
		stats, err := run(payload, io.NewSectionReader(file, 0, opened.Size()), nil)
		if err != nil {
			return 0, err
		}
		if stats.TotalBytes != opened.Size() {
			return 0, errors.New("remote transfer byte count does not match the source; inspect the destination before retrying")
		}
		return stats.TotalBytes, nil
	}
	if info, err := root.Lstat(localRel); err == nil {
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return 0, codedToolError("E_BAD_ARGS", errors.New("download destination must be a file path"))
		}
		if !overwrite {
			return 0, codedToolError("E_EXISTS", errors.New("local destination already exists; set overwrite=true to replace it"))
		}
	} else if !os.IsNotExist(err) {
		return 0, toolshared.PathError(localAbs, err)
	}
	if err := root.MkdirAll(filepath.Dir(localRel), 0o755); err != nil {
		return 0, err
	}
	tmpPath := filepath.Join(filepath.Dir(localRel), ".ally-tmp-"+rand.Text())
	file, err := root.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer root.Remove(tmpPath)
	defer file.Close()
	stats, err := run(payload, nil, file)
	if err != nil {
		return 0, err
	}
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() != stats.TotalBytes {
		return 0, errors.New("remote transfer byte count does not match the downloaded file")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := file.Sync(); err != nil {
		return 0, err
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	mode := os.FileMode(stats.Mode) & 0o777 &^ 0o022
	if mode == 0 {
		mode = 0o644
	}
	if err := root.Chmod(tmpPath, mode); err != nil {
		return 0, err
	}
	if stats.ModTime > 0 {
		mtime := time.Unix(stats.ModTime, 0)
		if err := root.Chtimes(tmpPath, mtime, mtime); err != nil {
			return 0, err
		}
	}
	if err := context.Cause(ctx); err != nil {
		return 0, err
	}
	if overwrite {
		err = root.Rename(tmpPath, localRel)
	} else {
		err = root.Link(tmpPath, localRel)
	}
	if err != nil {
		if os.IsExist(err) {
			return 0, codedToolError("E_EXISTS", errors.New("local destination already exists; set overwrite=true to replace it"))
		}
		return 0, fmt.Errorf("publish downloaded file: %w", toolshared.PathError(localAbs, err))
	}
	return stats.TotalBytes, nil
}
