// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"ally-dev/internal/tools/read"
	"ally-dev/internal/tools/sshclient"
	"github.com/pkg/sftp"
)

const remoteMetadataTimeout = 60 * time.Second

func (a *App) withRemoteSFTP(ctx context.Context, rt remoteTarget, use func(context.Context, *sshclient.SFTPClient) error) error {
	cfg := a.remoteConnectionConfig(rt)
	key, version := a.remotePoolIdentity(rt, cfg)
	_, err := refreshHostKeyAndRetry(func() (struct{}, error) {
		return struct{}{}, a.sshPool.SFTP(ctx, key, version, cfg, use)
	})
	switch {
	case errors.Is(err, sshclient.ErrSFTPUnavailable):
		return codedToolError("E_SFTP_UNAVAILABLE", fmt.Errorf("%s has no available SFTP subsystem; enable SFTP for SSH file operations: %w", rt.Raw, err))
	default:
		return remoteSSHError(err)
	}
}

func remoteSSHError(err error) error {
	if err == nil || toolErrorCode(err) != "" {
		return err
	}
	switch {
	case errors.Is(err, sshclient.ErrStreamIdle):
		return codedToolError("E_TRANSFER_TIMEOUT", err)
	case errors.Is(err, context.DeadlineExceeded):
		return codedToolError("E_REMOTE_TIMEOUT", err)
	case errors.Is(err, context.Canceled):
		return codedToolError("E_CANCELLED", err)
	default:
		return err
	}
}

func sftpPathError(p string, err error) error {
	if toolErrorCode(err) != "" {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		return codedToolError("E_PATH_NOT_FOUND", fmt.Errorf("%s: %w", p, err))
	}
	if errors.Is(err, os.ErrPermission) {
		return codedToolError("E_PERMISSION", fmt.Errorf("%s: %w", p, err))
	}
	return fmt.Errorf("SFTP %s: %w", p, err)
}

// The drive root is represented as /C: internally, so standard path.Dir and
// path.Join keep the volume. Win32 OpenSSH needs the slash for a root request.
func wireRemotePath(p string) string {
	if windowsRemotePath(p) && len(p) == 3 {
		return p + "/"
	}
	return p
}

func windowsRemotePath(p string) bool {
	return len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' && (len(p) == 3 || p[3] == '/')
}

func sameRemotePath(a, b string) bool {
	if windowsRemotePath(a) && windowsRemotePath(b) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func sftpRealPath(client *sshclient.SFTPClient, p string) (string, error) {
	resolved, err := client.RealPath(wireRemotePath(p))
	if err != nil {
		return "", sftpPathError(p, err)
	}
	return cleanRemotePath(resolved, true)
}

// Resolve an existing parent, recording only the suffix that needs creation.
// The paths used for writes are anchored at the resolved parent.
func sftpResolveParent(client *sshclient.SFTPClient, p string) (string, []string, error) {
	parent := path.Dir(p)
	var missing []string
	for {
		info, err := client.Stat(wireRemotePath(parent))
		if err == nil {
			if !info.IsDir() {
				return "", nil, fmt.Errorf("remote parent %q is not a directory", parent)
			}
			dir, err := sftpRealPath(client, parent)
			if err != nil {
				return "", nil, err
			}
			dirs := make([]string, 0, len(missing))
			for i := len(missing) - 1; i >= 0; i-- {
				dir = path.Join(dir, missing[i])
				dirs = append(dirs, dir)
			}
			return path.Join(dir, path.Base(p)), dirs, nil
		}
		if !errors.Is(err, os.ErrNotExist) || parent == "/" || (windowsRemotePath(parent) && len(parent) == 3) {
			return "", nil, sftpPathError(parent, err)
		}
		missing = append(missing, path.Base(parent))
		parent = path.Dir(parent)
	}
}

// Follow the final link explicitly. Win32 and several other SFTP servers
// return lexical paths from REALPATH even when the leaf is a symlink.
func sftpFollowLeaf(client *sshclient.SFTPClient, leaf string) (string, os.FileInfo, error) {
	for hop := 0; hop < 40; hop++ {
		info, err := client.Lstat(wireRemotePath(leaf))
		if err != nil {
			return leaf, nil, sftpPathError(leaf, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return leaf, info, nil
		}
		target, err := client.ReadLink(wireRemotePath(leaf))
		if err != nil {
			return leaf, nil, sftpPathError(leaf, err)
		}
		if windowsRemotePath(leaf) {
			target = strings.ReplaceAll(target, `\`, "/")
		}
		if !path.IsAbs(target) && !(windowsRemotePath(leaf) && windowsRemotePath("/"+target)) {
			target = path.Dir(leaf) + "/" + target
			if strings.HasPrefix(target, "//") && path.Dir(leaf) == "/" {
				target = target[1:]
			}
		}
		leaf, err = cleanRemotePath(target, true)
		if err != nil {
			return leaf, nil, err
		}
		if leaf != "/" && !(windowsRemotePath(leaf) && len(leaf) == 3) {
			leaf, _, err = sftpResolveParent(client, leaf)
			if err != nil {
				return leaf, nil, err
			}
		}
	}
	return leaf, nil, fmt.Errorf("too many symbolic links resolving %q", leaf)
}

func sftpOpenRegular(client *sshclient.SFTPClient, p string) (*sftp.File, os.FileInfo, error) {
	info, err := client.Lstat(wireRemotePath(p))
	if err != nil {
		return nil, nil, sftpPathError(p, err)
	}
	return sftpOpenChecked(client, p, info)
}

func sftpOpenChecked(client *sshclient.SFTPClient, p string, info os.FileInfo) (*sftp.File, os.FileInfo, error) {
	if info.IsDir() {
		return nil, nil, codedToolError("E_IS_DIRECTORY", fmt.Errorf("%s is a directory", p))
	}
	if !info.Mode().IsRegular() {
		return nil, nil, codedToolError("E_NOT_REGULAR_FILE", fmt.Errorf("%s must be a regular file", p))
	}
	file, err := client.Open(wireRemotePath(p))
	if err != nil {
		return nil, nil, sftpPathError(p, err)
	}
	opened, err := file.Stat()
	if err == nil && (!opened.Mode().IsRegular() || opened.Size() != info.Size() || !opened.ModTime().Equal(info.ModTime())) {
		err = errors.New("remote file changed before it could be opened")
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, sftpPathError(p, err)
	}
	return file, opened, nil
}

var errRemoteSizeLimit = errors.New("remote file exceeds the read size limit")

type remoteContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r remoteContextReader) Read(p []byte) (int, error) {
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type remoteBoundedWriter struct {
	ctx  context.Context
	w    io.Writer
	left int64
}

func (w *remoteBoundedWriter) Write(p []byte) (int, error) {
	if w.ctx != nil && w.ctx.Err() != nil {
		return 0, context.Cause(w.ctx)
	}
	if int64(len(p)) > w.left {
		return 0, errRemoteSizeLimit
	}
	n, err := w.w.Write(p)
	w.left -= int64(n)
	return n, err
}

// pkg/sftp WriteTo issues another FSTAT to tune parallelism. Small files
// fit in one packet, so read directly while retaining the bounded writer.
func copySFTPFile(file *sftp.File, size int64, dst io.Writer) (int64, error) {
	if size <= 32*1024 {
		return io.Copy(dst, struct{ io.Reader }{file})
	}
	return file.WriteTo(dst)
}

func sftpReadText(client *sshclient.SFTPClient, p string, tailLines int) (remoteRawFile, error) {
	info, err := client.Stat(wireRemotePath(p))
	if err != nil {
		return remoteRawFile{}, sftpPathError(p, err)
	}
	return sftpReadCheckedText(client, p, tailLines, info)
}

func sftpReadCheckedText(client *sshclient.SFTPClient, p string, tailLines int, info os.FileInfo) (remoteRawFile, error) {
	file, info, err := sftpOpenChecked(client, p, info)
	if err != nil {
		return remoteRawFile{}, err
	}
	defer file.Close()
	size := info.Size()
	if size < 0 {
		return remoteRawFile{}, fmt.Errorf("invalid file size for %s", p)
	}
	tail := size > maxReadFileBytes && tailLines > 0
	if size > maxReadFileBytes && !tail {
		return remoteRawFile{}, remoteFileTooLarge(p, size)
	}
	n := size
	if tail {
		n = 128 * 1024
	}
	var raw []byte
	if tail {
		var header [2]byte
		if _, err := file.ReadAt(header[:], 0); err != nil {
			return remoteRawFile{}, sftpPathError(p, err)
		}
		if header == [2]byte{0xff, 0xfe} || header == [2]byte{0xfe, 0xff} {
			return remoteRawFile{}, codedToolError("E_FILE_TOO_LARGE", errors.New("large-file tails require UTF-8"))
		}
		raw = make([]byte, n)
		if _, err := file.ReadAt(raw, size-n); err != nil {
			return remoteRawFile{}, sftpPathError(p, err)
		}
		for i := 0; i < 3 && len(raw) != 0 && raw[0]&0xc0 == 0x80; i++ {
			raw = raw[1:]
		}
	} else {
		var output bytes.Buffer
		output.Grow(int(n))
		if _, err := copySFTPFile(file, info.Size(), &remoteBoundedWriter{w: &output, left: maxReadFileBytes}); err != nil {
			if errors.Is(err, errRemoteSizeLimit) {
				return remoteRawFile{}, remoteFileTooLarge(p, size)
			}
			return remoteRawFile{}, sftpPathError(p, err)
		}
		raw = output.Bytes()
		size = int64(len(raw))
	}
	decoded, err := read.DecodeTextBytes(raw)
	if err != nil {
		return remoteRawFile{}, err
	}
	_, ending, _ := normalizeText(decoded)
	return remoteRawFile{Path: p, Data: decoded, RawData: raw, ReadOnlyTail: tail, Size: size, Mode: int(info.Mode().Perm()), ModTime: info.ModTime().UTC().Format(time.RFC3339), LineEnding: ending}, nil
}

func remoteFileTooLarge(p string, size int64) error {
	return codedToolError("E_FILE_TOO_LARGE", fmt.Errorf("%s exceeds the %d byte read limit (stat: %d bytes); use tailLines for UTF-8 logs", p, maxReadFileBytes, size))
}

type remoteWriteOptions struct {
	overwrite    bool
	mkdirs       bool
	expectedHash string
	size         int64
	mode         *os.FileMode
	onExisting   func(string, os.FileInfo)
	mtime        time.Time
}

func sftpCommitError(p string, err error) error {
	var status *sftp.StatusError
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) ||
		(errors.As(err, &status) && status.FxCode() != sftp.ErrSSHFxNoConnection && status.FxCode() != sftp.ErrSSHFxConnectionLost && status.FxCode() != sftp.ErrSSHFxBadMessage) {
		return sftpPathError(p, err)
	}
	return codedToolError("E_SSH_RESULT_UNKNOWN", fmt.Errorf("%s: %w: %w", p, sshclient.ErrResultUnknown, err))
}

func sftpCheckEditSnapshot(client *sshclient.SFTPClient, p, expected string) error {
	file, info, err := sftpOpenRegular(client, p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || toolErrorCode(err) == "E_NOT_REGULAR_FILE" || toolErrorCode(err) == "E_IS_DIRECTORY" {
			return codedToolError("E_EDIT_CONFLICT", fmt.Errorf("%s changed before commit: %w", p, err))
		}
		return err
	}
	defer file.Close()
	digest := sha256.New()
	if info.Size() <= maxReadFileBytes {
		_, err = copySFTPFile(file, info.Size(), &remoteBoundedWriter{w: digest, left: maxReadFileBytes})
		if err != nil && !errors.Is(err, errRemoteSizeLimit) {
			return err
		}
		if err == nil && fmt.Sprintf("%x", digest.Sum(nil)) == expected {
			return nil
		}
	}
	return codedToolError("E_EDIT_CONFLICT", fmt.Errorf("%s changed before commit; inspect the current file before retrying", p))
}

// Stage and verify every byte before publishing. Existing destinations are never
// truncated in place and a no-overwrite commit cannot clobber a competing file.
func sftpWriteFile(ctx context.Context, client *sshclient.SFTPClient, p string, source io.Reader, options remoteWriteOptions) (_ []string, err error) {
	fsyncVersion, _ := client.HasExtension("fsync@openssh.com")
	extension := "hardlink@openssh.com"
	if options.overwrite {
		extension = "posix-rename@openssh.com"
	}
	if version, _ := client.HasExtension(extension); version != "1" {
		return nil, codedToolError("E_UNSUPPORTED", fmt.Errorf("SFTP server cannot publish this write safely without %s", extension))
	}
	lexical, missing, err := sftpResolveParent(client, p)
	if err != nil {
		return nil, err
	}
	target := lexical
	mode := os.FileMode(0o644)
	if len(missing) == 0 {
		info, statErr := client.Lstat(lexical)
		if statErr == nil {
			if info.IsDir() {
				return nil, codedToolError("E_BAD_PATH", fmt.Errorf("%s is a directory", p))
			}
			if !options.overwrite {
				return nil, remoteExists(p)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, info, err = sftpFollowLeaf(client, lexical)
				if err != nil {
					return nil, err
				}
			}
			if !info.Mode().IsRegular() {
				return nil, codedToolError("E_NOT_REGULAR_FILE", fmt.Errorf("destination %s must be a regular file", p))
			}
			mode = info.Mode().Perm()
			if options.onExisting != nil {
				options.onExisting(target, info)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, sftpPathError(p, statErr)
		} else if options.expectedHash != "" {
			return nil, codedToolError("E_EDIT_CONFLICT", fmt.Errorf("%s disappeared before commit", p))
		}
	}
	if options.mode != nil {
		mode = *options.mode
	}
	if len(missing) > 0 && !options.mkdirs {
		return nil, sftpPathError(path.Dir(p), os.ErrNotExist)
	}
	var made []string
	published := false
	defer func() {
		if published || err == nil {
			return
		}
		// Attempt only empty directories whose creation was acknowledged.
		for i := len(made) - 1; i >= 0; i-- {
			dir := made[i]
			if removeErr := client.RemoveDirectory(dir); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				if !errors.Is(err, sshclient.ErrResultUnknown) {
					err = errors.Join(err, fmt.Errorf("could not clean up newly created parent %s: %w", dir, removeErr))
				}
				break
			}
		}
	}()
	for _, dir := range missing {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		if err := client.Mkdir(dir); err != nil {
			if errors.Is(sftpCommitError(dir, err), sshclient.ErrResultUnknown) {
				return nil, codedToolError("E_REMOTE_CLEANUP", fmt.Errorf("parent creation was interrupted at %s, which may now exist. The destination was not published: %w", dir, err))
			}
			info, statErr := client.Lstat(dir)
			if statErr != nil || !info.IsDir() {
				return nil, sftpPathError(dir, err)
			}
		} else {
			made = append(made, dir)
		}
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := verifySFTPDirectory(client, path.Dir(target)); err != nil {
		return nil, err
	}
	stage := path.Join(path.Dir(target), ".ally-tmp-"+rand.Text())
	file, err := client.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		stageErr := sftpCommitError(stage, err)
		if errors.Is(stageErr, sshclient.ErrResultUnknown) {
			return nil, codedToolError("E_REMOTE_CLEANUP", fmt.Errorf("staging may have created %s; destination was not published: %w", stage, err))
		}
		return nil, stageErr
	}
	defer func() {
		if published && options.overwrite {
			// The successful rename consumed the staging entry.
			return
		}
		if cleanupErr := removeSFTPStage(client, stage); cleanupErr != nil {
			cleanupErr = fmt.Errorf("remote staging file may remain at %s: %w", stage, cleanupErr)
			if published {
				err = codedToolError("E_REMOTE_CLEANUP", fmt.Errorf("destination %s was published: %w", p, cleanupErr))
			} else {
				err = errors.Join(err, cleanupErr)
			}
		}
	}()
	// Set restrictive permissions before streaming any data, even when the
	// server's umask would otherwise expose a newly opened staging file.
	if !windowsRemotePath(target) {
		err = file.Chmod(0o600)
	}
	if err == nil {
		input := &io.LimitedReader{R: remoteContextReader{ctx, source}, N: options.size + 1}
		var written int64
		if options.size <= 32*1024 {
			written, err = file.ReadFrom(input)
		} else {
			written, err = file.ReadFromWithConcurrency(input, 32)
		}
		if err == nil && written != options.size {
			err = fmt.Errorf("incomplete input: wrote %d of %d bytes", written, options.size)
		}
	}
	if err == nil {
		err = context.Cause(ctx)
	}
	if err == nil && !windowsRemotePath(target) {
		err = file.Chmod(mode)
	}
	if err == nil && options.mtime.Unix() > 0 {
		err = client.Chtimes(stage, options.mtime, options.mtime)
	}
	// Atomic publication also works on servers without the fsync extension.
	// On those servers Close must still acknowledge every completed write.
	if err == nil && fsyncVersion == "1" {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, sftpPathError(p, err)
	}
	if err := verifySFTPDirectory(client, path.Dir(target)); err != nil {
		return nil, err
	}
	if options.expectedHash != "" {
		if err := sftpCheckEditSnapshot(client, target, options.expectedHash); err != nil {
			return nil, err
		}
	}
	if options.overwrite {
		resolved, _, resolveErr := sftpFollowLeaf(client, p)
		if resolveErr != nil && !(errors.Is(resolveErr, os.ErrNotExist) && options.expectedHash == "") {
			return nil, resolveErr
		}
		// Resolve the caller's path again in case a parent or leaf link
		// changed while staging. The write stays bound to the selected file.
		resolvedParent, _, err := sftpResolveParent(client, resolved)
		if err != nil {
			return nil, err
		}
		if !sameRemotePath(resolvedParent, target) {
			return nil, codedToolError("E_EDIT_CONFLICT", fmt.Errorf("%s changed its destination before commit", p))
		}
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if options.overwrite {
		if err := client.PosixRename(stage, target); err != nil {
			return nil, sftpCommitError(p, err)
		}
		published = true
	} else {
		if err := client.Link(stage, target); err != nil {
			commitErr := sftpCommitError(p, err)
			if toolErrorCode(commitErr) != "E_SSH_RESULT_UNKNOWN" {
				if _, statErr := client.Lstat(target); statErr == nil {
					return nil, remoteExists(p)
				}
			}
			return nil, commitErr
		}
		published = true
	}
	return made, nil
}

func removeSFTPStage(client *sshclient.SFTPClient, stage string) error {
	if err := verifySFTPDirectory(client, path.Dir(stage)); err != nil {
		return err
	}
	info, err := client.Lstat(stage)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("the staging path was replaced by a non-regular file")
	}
	if err := client.RemoveFile(stage); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func remoteExists(p string) error {
	return codedToolError("E_EXISTS", fmt.Errorf("%s already exists; set overwrite=true only if replacing it is intended", p))
}
