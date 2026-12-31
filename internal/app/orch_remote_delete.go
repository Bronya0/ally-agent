// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"ally-dev/internal/tools/sshclient"
)

type sftpDeletion struct {
	leaf     string // canonical parent and the requested final name
	resolved string // used only for the protection checks
	typeBits os.FileMode
	absent   bool
}

func protectedRemoteDeletion(p string, dir bool) string {
	norm := strings.ToLower(p)
	if windowsRemotePath(norm) {
		norm = norm[3:]
	}
	parts := strings.Split(strings.Trim(norm, "/"), "/")
	for _, tmp := range []string{"/tmp", "/var/tmp", "/private/tmp", "/private/var/tmp"} {
		if norm == tmp {
			return "refusing to delete a temporary directory root"
		}
		if strings.HasPrefix(norm, tmp+"/") {
			return ""
		}
	}
	// macOS places per-user temporary directories here.
	if strings.HasPrefix(norm, "/private/var/folders/") && len(parts) >= 6 && parts[5] == "t" {
		if len(parts) == 6 {
			return "refusing to delete a temporary directory root"
		}
		return ""
	}
	if norm == "/" || norm == "" {
		return "refusing to delete the filesystem root"
	}
	if len(parts) == 1 {
		return "refusing to delete a top-level filesystem directory"
	}
	if len(parts) == 2 && dir {
		return "refusing to delete a second-level filesystem directory"
	}
	for _, target := range protectedLocations {
		if target.remove && (norm == target.path || strings.HasPrefix(norm, target.path+"/")) {
			return "refusing to delete protected system target " + target.path
		}
	}
	return ""
}

func prepareSFTPDeletion(client *sshclient.SFTPClient, p string, recursive bool) (sftpDeletion, error) {
	leaf, missingParents, err := sftpResolveParent(client, p)
	if err != nil {
		return sftpDeletion{}, err
	}
	parent := path.Dir(leaf)
	if len(missingParents) > 0 {
		parent = path.Dir(missingParents[0])
	}
	if err := verifySFTPDeleteParent(client, parent); err != nil {
		return sftpDeletion{}, err
	}
	item := sftpDeletion{leaf: leaf, resolved: leaf, absent: len(missingParents) > 0}
	dir := path.Ext(leaf) == ""
	if !item.absent {
		info, err := client.Lstat(wireRemotePath(leaf))
		switch {
		case errors.Is(err, os.ErrNotExist):
			item.absent = true
		case err != nil:
			return item, sftpPathError(p, err)
		default:
			item.typeBits, dir = info.Mode().Type(), info.IsDir()
			if item.typeBits&os.ModeSymlink != 0 {
				item.resolved, dir, err = resolveSFTPDeletionLink(client, leaf)
				if err != nil {
					return item, err
				}
			}
		}
	}
	for _, candidate := range []string{p, leaf, item.resolved} {
		if reason := protectedRemoteDeletion(candidate, dir); reason != "" {
			return item, codedToolError("E_DELETE_BLOCKED", fmt.Errorf("%s (requested %q, resolved to %q)", reason, p, item.resolved))
		}
	}
	if item.typeBits.IsDir() && !recursive {
		return item, codedToolError("E_DIR_REQUIRES_RECURSIVE", fmt.Errorf("%s is a directory; set recursive=true", p))
	}
	return item, nil
}

func resolveSFTPDeletionLink(client *sshclient.SFTPClient, leaf string) (string, bool, error) {
	resolved, info, err := sftpFollowLeaf(client, leaf)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	if resolved == "/" || (windowsRemotePath(resolved) && len(resolved) == 3) {
		return resolved, true, nil
	}
	parent := path.Dir(resolved)
	if info == nil {
		// A dangling link still has a lexical target. Inspect its nearest
		// existing parent for a hidden path alias before applying the guard.
		_, missing, err := sftpResolveParent(client, resolved)
		if err != nil {
			return "", false, err
		}
		if len(missing) > 0 {
			parent = path.Dir(missing[0])
		}
	}
	if err := verifySFTPDeleteParent(client, parent); err != nil {
		return "", false, err
	}
	if info == nil {
		return resolved, path.Ext(resolved) == "", nil
	}
	return resolved, info.IsDir(), nil
}

func (item sftpDeletion) result(p string, recursive bool, err error) DeleteResult {
	slot := DeleteResult{Deleted: p, Path: p, ResolvedPath: item.resolved, Recursive: recursive, OK: err == nil, Absent: item.absent}
	if !item.absent {
		slot.WasSymlink = item.typeBits&os.ModeSymlink != 0
		if item.typeBits.IsDir() {
			slot.Kind = "directory"
		} else {
			slot.Kind = "file"
		}
	}
	if err != nil {
		err = remoteSSHError(err)
		slot.Error, slot.ErrorCode = err.Error(), toolErrorCode(err)
	}
	return slot
}

func verifySFTPDirectory(client *sshclient.SFTPClient, dir string) error {
	resolved, err := sftpRealPath(client, dir)
	if err != nil {
		return err
	}
	if !sameRemotePath(dir, resolved) {
		return fmt.Errorf("remote directory %q changed its destination to %q", dir, resolved)
	}
	info, err := client.Lstat(wireRemotePath(dir))
	if err != nil {
		return sftpPathError(dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("remote directory %q was replaced by a non-directory", dir)
	}
	return nil
}

// Some servers implement REALPATH with lexical normalization only.
func verifySFTPDeleteParent(client *sshclient.SFTPClient, dir string) error {
	for ; dir != "/"; dir = path.Dir(dir) {
		info, err := client.Lstat(wireRemotePath(dir))
		if err != nil {
			return sftpPathError(dir, err)
		}
		if !info.IsDir() {
			return codedToolError("E_DELETE_BLOCKED", fmt.Errorf("remote deletion parent %q is no longer a plain directory", dir))
		}
	}
	return nil
}

// Pin the physical parent and pass one literal ./name, never a shell pattern.
// Only a directory confirmed by preflight can receive the recursive flag.
func (item sftpDeletion) command() string {
	check, flags := `[ ! -L "$leaf" ] && [ ! -d "$leaf" ]`, "-f"
	switch {
	case item.typeBits.IsDir():
		check, flags = `[ ! -L "$leaf" ] && [ -d "$leaf" ]`, "-rf"
	case item.typeBits&os.ModeSymlink != 0:
		check = `[ -L "$leaf" ]`
	}
	return fmt.Sprintf(`parent=%s
leaf=%s
cd -P "$parent" && [ "$PWD" = "$parent" ] && %s || exit 42
exec rm %s "$leaf"`, sshclient.ShellQuote(path.Dir(item.leaf)), sshclient.ShellQuote("./"+path.Base(item.leaf)), check, flags)
}

func (a *App) removeRemotePath(ctx context.Context, rt remoteTarget, item sftpDeletion) error {
	cfg := a.remoteConnectionConfig(rt)
	key, version := a.remotePoolIdentity(rt, cfg)
	output := &limitedBuffer{limit: 512}
	status, err := a.sshPool.Command(ctx, key, version, cfg, item.command(), "/bin/sh", 10*time.Minute, output)
	switch {
	case !status.Started && !errors.Is(err, sshclient.ErrResultUnknown):
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return codedToolError("E_REMOTE_DELETE", fmt.Errorf("cannot start rm for %q: %w", item.leaf, err))
	case !status.Exited || err != nil:
		return codedToolError("E_SSH_RESULT_UNKNOWN", fmt.Errorf("%q: %w", item.leaf, sshclient.ErrResultUnknown))
	case status.ExitCode == 42:
		return codedToolError("E_DELETE_BLOCKED", fmt.Errorf("cannot verify path %q after preflight", item.leaf))
	case status.ExitCode != 0:
		return codedToolError("E_REMOTE_DELETE", fmt.Errorf("deletion of %q may be incomplete (exit %d): %s", item.leaf, status.ExitCode, strings.TrimSpace(output.String())))
	default:
		return nil
	}
}
