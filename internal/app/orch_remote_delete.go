// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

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

func (item sftpDeletion) execute(ctx context.Context, client *sshclient.SFTPClient) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := verifySFTPDeleteParent(client, path.Dir(item.leaf)); err != nil {
		return err
	}
	info, err := client.Lstat(item.leaf)
	if err != nil {
		return sftpPathError(item.leaf, err)
	}
	if info.Mode().Type() != item.typeBits {
		return fmt.Errorf("remote deletion target %q changed after preflight", item.leaf)
	}
	if item.typeBits&os.ModeSymlink != 0 {
		resolved, _, err := resolveSFTPDeletionLink(client, item.leaf)
		if err != nil || !sameRemotePath(resolved, item.resolved) {
			return fmt.Errorf("remote symlink %q changed after deletion preflight", item.leaf)
		}
	}
	if info.IsDir() {
		if err := removeSFTPTree(ctx, client, item.leaf); err != nil {
			return fmt.Errorf("recursive deletion of %s did not finish; some entries may have been deleted: %w", item.leaf, err)
		}
		return nil
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := client.RemoveFile(item.leaf); err != nil {
		return sftpCommitError(item.leaf, err)
	}
	return nil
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

// Some servers implement REALPATH with lexical normalization only. LSTAT all
// canonical ancestors before deletion, including after returning from a child.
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

func removeSFTPTree(ctx context.Context, client *sshclient.SFTPClient, dir string) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if reason := protectedRemoteDeletion(dir, true); reason != "" {
		return codedToolError("E_DELETE_BLOCKED", fmt.Errorf("%s (%q)", reason, dir))
	}
	if err := verifySFTPDeleteParent(client, dir); err != nil {
		return err
	}
	entries, err := client.ReadDirContext(ctx, dir)
	if err != nil {
		return sftpPathError(dir, err)
	}
	for _, entry := range entries {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		name := entry.Name()
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || (windowsRemotePath(dir) && strings.ContainsAny(name, "\\:")) {
			return fmt.Errorf("invalid SFTP directory entry %q in %q", name, dir)
		}
		child := path.Join(dir, name)
		if entry.IsDir() {
			if err := removeSFTPTree(ctx, client, child); err != nil {
				return err
			}
			continue
		}
		if reason := protectedRemoteDeletion(child, false); reason != "" {
			return codedToolError("E_DELETE_BLOCKED", fmt.Errorf("%s (%q)", reason, child))
		}
		if err := verifySFTPDeleteParent(client, dir); err != nil {
			return err
		}
		info, err := client.Lstat(wireRemotePath(child))
		if err != nil {
			return sftpPathError(child, err)
		}
		if info.Mode().Type() != entry.Mode().Type() {
			return fmt.Errorf("remote deletion target %q changed during traversal", child)
		}
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := client.RemoveFile(child); err != nil {
			return sftpCommitError(child, err)
		}
	}
	if err := verifySFTPDeleteParent(client, dir); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := client.RemoveDirectory(dir); err != nil {
		return sftpCommitError(dir, err)
	}
	return nil
}
