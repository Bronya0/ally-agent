// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"ally-dev/internal/tools/read"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"ally-dev/internal/tools/sshclient"
)

func newRemoteProtocolTestApp(t *testing.T, handle func(ssh.Channel, <-chan *ssh.Request)) (*App, string, *hostKeyTestServer) {
	t.Helper()
	signer := hostKeyTestSigner(t)
	server := startHostKeyTestServer(t, signer, handle)
	address := net.JoinHostPort("127.0.0.1", server.port)
	a := hostKeyTestApp(t, signer.PublicKey(), address)
	a.sshCredentials.store(sshCredentialKey("127.0.0.1", server.port), sshAuthTypePassword, "pw", "")
	a.config.Workspace = t.TempDir()
	return a, address, server
}

func newSFTPTestApp(t *testing.T) (*App, string, func(string) string) {
	t.Helper()
	a, alias, _ := newRemoteProtocolTestApp(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
		defer ch.Close()
		for r := range requests {
			var subsystem struct{ Name string }
			if r.Type != "subsystem" || ssh.Unmarshal(r.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
				_ = r.Reply(false, nil)
				continue
			}
			_ = r.Reply(true, nil)
			go ssh.DiscardRequests(requests)
			server, err := sftp.NewServer(ch)
			if err == nil {
				_ = server.Serve()
				_ = server.Close()
			}
			return
		}
	})
	return a, alias, func(p string) string {
		return filepath.ToSlash(p)
	}
}

func TestRemoteSFTPReadCurrentContentAndSlots(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	root := t.TempDir()
	p := filepath.Join(root, "a 中文.txt")
	q := filepath.Join(root, "missing.txt")
	for _, middle := range []string{"before", "after"} {
		if err := os.WriteFile(p, []byte("l1\n"+middle+"\nl3\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := a.remoteReadFile(t.Context(), RemoteReadFileRequest{Alias: alias, Files: []BatchReadFileRequest{
			{Path: remotePath(p)}, {Path: remotePath(p), StartLine: 2, EndLine: 2}, {Path: remotePath(q)}, {Path: "relative"},
		}})
		if err != nil || len(r.Files) != 3 || len(r.Missing) != 1 || r.Missing[0].ErrorCode != "E_PATH_NOT_FOUND" {
			t.Fatalf("read = %+v, %v", r, err)
		}
		if !strings.Contains(r.Files[0].Content, middle) || !strings.Contains(r.Files[1].Content, middle) || strings.Contains(r.Files[1].Content, "l3") || r.Files[2].Error == "" {
			t.Fatalf("snapshot or result slots lost: %+v", r)
		}
	}
}

func TestRemoteSFTPCreateEditPreservesEncoding(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	local := filepath.Join(t.TempDir(), "parent", "中文.txt")
	p := remotePath(local)
	created, err := a.remoteCreateFile(t.Context(), RemoteCreateFileRequest{Alias: alias, Path: p, Content: "hello\n"})
	if err != nil || created.Created == nil || !*created.Created || len(created.CreatedDirs) != 1 {
		t.Fatalf("create = %+v, %v", created, err)
	}
	if _, err := a.remoteCreateFile(t.Context(), RemoteCreateFileRequest{Alias: alias, Path: p, Content: "must not overwrite"}); toolErrorCode(err) != "E_EXISTS" {
		t.Fatalf("duplicate create: %v", err)
	}
	requireTransferOriginal(t, local, []byte("hello\n"))
	old := []byte{0xff, 0xfe, 'a', 0, '\r', 0, '\n', 0}
	if err := os.WriteFile(local, old, 0600); err != nil {
		t.Fatal(err)
	}
	edited, err := a.remoteEdit(t.Context(), RemoteEditRequest{Alias: alias, Path: p, Changes: []TextChange{{OldText: "a", NewText: "b"}}})
	if err != nil || edited.Replacements != 1 {
		t.Fatalf("edit = %+v, %v", edited, err)
	}
	want := bytes.Clone(old)
	want[2] = 'b'
	requireTransferOriginal(t, local, want)
}

type readCallback struct {
	io.Reader
	once func()
}

func (r *readCallback) Read(p []byte) (int, error) {
	if r.once != nil {
		r.once()
		r.once = nil
	}
	return r.Reader.Read(p)
}

func TestRemoteSFTPWriteFailureKeepsDestination(t *testing.T) {
	for _, mode := range []string{"short-input", "extra-input", "no-clobber", "stale-edit", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, alias, remotePath := newSFTPTestApp(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, alias)
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			local := filepath.Join(root, "destination.txt")
			original := []byte("untouched")
			if mode != "no-clobber" {
				if err := os.WriteFile(local, original, 0600); err != nil {
					t.Fatal(err)
				}
			}
			opts := remoteWriteOptions{overwrite: mode != "no-clobber", size: 3}
			source := &readCallback{Reader: strings.NewReader("new")}
			wantCode := ""
			switch mode {
			case "short-input":
				opts.size++
			case "extra-input":
				opts.size--
			case "stale-edit":
				opts.expectedHash = read.HashBytes(original)
				original = []byte("changed during staging")
				wantCode = "E_EDIT_CONFLICT"
				fallthrough
			case "no-clobber":
				if wantCode == "" {
					wantCode = "E_EXISTS"
				}
				source.once = func() {
					if err := os.WriteFile(local, original, 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "cancel":
				source.once = cancel
			}
			var writeErr error
			err = a.withRemoteSFTP(ctx, rt, func(ioCtx context.Context, client *sshclient.SFTPClient) error {
				_, writeErr = sftpWriteFile(ioCtx, client, remotePath(local), source, opts)
				return writeErr
			})
			if writeErr == nil || err == nil || (wantCode != "" && toolErrorCode(err) != wantCode) || (mode == "cancel" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("failed write: %v (%v)", writeErr, err)
			}
			requireTransferOriginal(t, local, original)
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(local) {
				t.Fatalf("staging was not cleaned up: %v, %v", entries, err)
			}
		})
	}
}

func TestRemoteSFTPTransferRoundTrip(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	workspace := a.config.Workspace
	remote := t.TempDir()
	files := []RemoteTransferFile{
		{LocalPath: "配置.txt", RemotePath: remotePath(filepath.Join(remote, "new", "配置.txt"))},
		{LocalPath: "payload.bin", RemotePath: remotePath(filepath.Join(remote, "payload.bin"))},
		{LocalPath: "empty", RemotePath: remotePath(filepath.Join(remote, "empty"))},
	}
	contents := [][]byte{[]byte("配置\r\n"), bytes.Repeat([]byte{0, 255, 128, 13, 10}, 14000), {}}
	mtime := time.Unix(1700000000, 0)
	var count int64
	for i, file := range files {
		local := filepath.Join(workspace, file.LocalPath)
		if err := os.WriteFile(local, contents[i], 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(local, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		count += int64(len(contents[i]))
	}
	for _, action := range []string{"upload", "download"} {
		if action == "download" {
			for i := range files {
				files[i].LocalPath = "download/" + files[i].LocalPath
			}
		}
		sink := &captureEventSink{}
		a.events = sink
		ctx := context.WithValue(t.Context(), toolExecutionMetaContextKey{}, toolExecutionMeta{toolCallID: "batch", toolName: "remote_transfer"})
		result, err := a.executeRemoteTransfer(ctx, RemoteTransferRequest{Alias: alias, Action: action, Files: files})
		if event, ok := sink.payload.(map[string]any); !ok || sink.name != toolUpdateEvent || event["transferTotal"] != count || event["toolCallId"] != "batch" {
			t.Fatalf("%s progress: %+v", action, sink)
		}
		if err != nil || result.FileCount != len(files) || result.FailedCount != 0 || result.TotalBytes != count {
			t.Fatalf("%s = %+v, %v", action, result, err)
		}
	}
	for i, file := range files {
		local := filepath.Join(workspace, file.LocalPath)
		requireTransferOriginal(t, local, contents[i])
		info, err := os.Stat(local)
		if err != nil || info.ModTime().Unix() != mtime.Unix() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o750) {
			t.Fatalf("download metadata = %v, %v", info, err)
		}
	}
}

// tempDirWithoutSymlinks returns a temp directory whose lexical path has no
// symlinked ancestors. The remote delete preflight rejects a target under a
// symlinked parent, and macOS puts temp dirs under /var, which is itself a
// link; resolving first keeps the check pointed at the symlinks a test creates.
func tempDirWithoutSymlinks(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRemoteSFTPDeletePreflight(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	root := tempDirWithoutSymlinks(t)
	p := filepath.Join(root, "first")
	dir := filepath.Join(root, "sub")
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "child"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.remoteDeletePath(t.Context(), RemoteDeletePathRequest{Alias: alias, Paths: []string{remotePath(p), remotePath(dir)}}); toolErrorCode(err) != "E_DIR_REQUIRES_RECURSIVE" {
		t.Fatalf("non-recursive directory deletion = %v, want E_DIR_REQUIRES_RECURSIVE", err)
	}
	requireTransferOriginal(t, p, []byte("old"))
	result, err := a.remoteDeletePath(t.Context(), RemoteDeletePathRequest{Alias: alias, Recursive: true, Paths: []string{remotePath(p), remotePath(dir), remotePath(filepath.Join(root, "missing"))}})
	if err != nil || result.FailedCount != 0 || len(result.Paths) != 3 {
		t.Fatalf("recursive deletion = %+v, %v", result, err)
	}
	for _, p := range []string{p, dir} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was not deleted: %v", p, err)
		}
	}
}

// Close the subsystem after committing the second file, before its success
// response can reach the client. Keep the backing filesystem for inspection.
type dropSFTPCommitReply struct {
	sftp.FileCmder
	ch      ssh.Channel
	commits *atomic.Int32
}

func (f dropSFTPCommitReply) PosixRename(req *sftp.Request) error {
	if err := f.FileCmder.(sftp.PosixRenameFileCmder).PosixRename(req); err != nil {
		return err
	}
	f.commits.Add(1)
	if path.Base(req.Target) == "second.txt" {
		_ = f.ch.Close()
	}
	return nil
}

func TestRemoteSFTPLostCommitReplyRetainsBatchResults(t *testing.T) {
	var commits atomic.Int32
	backend := sftp.InMemHandler()
	a, alias, _ := newRemoteProtocolTestApp(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
		defer ch.Close()
		r := <-requests
		if r == nil || r.Type != "subsystem" {
			return
		}
		_ = r.Reply(true, nil)
		go ssh.DiscardRequests(requests)
		handlers := backend
		handlers.FileCmd = dropSFTPCommitReply{handlers.FileCmd, ch, &commits}
		server := sftp.NewRequestServer(ch, handlers)
		defer server.Close()
		_ = server.Serve()
	})
	req := RemoteTransferRequest{Alias: alias, Action: "upload", Overwrite: true}
	for _, name := range []string{"first.txt", "second.txt", "third.txt"} {
		if err := os.WriteFile(filepath.Join(a.config.Workspace, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		req.Files = append(req.Files, RemoteTransferFile{LocalPath: name, RemotePath: "/work/" + name})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := a.executeRemoteTransfer(ctx, req)
	if err != nil || result.FileCount != 1 || result.FailedCount != 1 || result.SkippedCount != 1 {
		t.Fatalf("batch result: %+v, %v", result, err)
	}
	if !result.Files[0].OK || result.Files[1].ErrorCode != "E_SSH_RESULT_UNKNOWN" || !result.Files[2].Skipped || commits.Load() != 2 {
		t.Fatalf("publication outcomes: %+v; %d commits", result.Files, commits.Load())
	}
	r, err := a.remoteReadFile(ctx, RemoteReadFileRequest{Alias: alias, Files: []BatchReadFileRequest{{Path: "/work/second.txt"}, {Path: "/work/third.txt"}}})
	if err != nil || len(r.Files) != 1 || !strings.Contains(r.Files[0].Content, "second.txt") || len(r.Missing) != 1 || r.Missing[0].Path != "/work/third.txt" {
		t.Fatalf("remote state after lost response: %+v, %v", r, err)
	}
	if body := modelBodyRemoteTransfer("remote_transfer", &toolResult{OK: true, Data: result}, ""); !strings.Contains(body, "E_SSH_RESULT_UNKNOWN") {
		t.Fatalf("unknown commit outcome not delivered to model: %s", body)
	}
}

type remoteDeleteFault struct {
	sftp.FileCmder
	ch    ssh.Channel
	calls chan<- string
	lost  bool
}

func (f remoteDeleteFault) Filecmd(req *sftp.Request) error {
	switch req.Method {
	case "Remove", "Rmdir":
		f.calls <- req.Method
	}
	if req.Method != "Remove" {
		return f.FileCmder.Filecmd(req)
	}
	if err := f.FileCmder.Filecmd(req); err != nil {
		return err
	}
	if f.lost {
		return f.ch.Close()
	}
	// Model a regular file replaced by an empty directory as the request
	// arrives. The server refuses unlink; an RMDIR fallback would remove it.
	if err := f.FileCmder.Filecmd(&sftp.Request{Method: "Mkdir", Filepath: req.Filepath}); err != nil {
		return err
	}
	return sftp.ErrSSHFxPermissionDenied
}

func TestRemoteSFTPUnlinkDoesNotFallBackOrReplay(t *testing.T) {
	for _, test := range []struct {
		name, code string
		lost       bool
	}{
		{"path-replaced", "E_PERMISSION", false},
		{"reply-lost", "E_SSH_RESULT_UNKNOWN", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const target = "/tmp/ally-test/target.txt"
			calls := make(chan string, 4)
			backend := sftp.InMemHandler()
			for _, dir := range []string{"/tmp", "/tmp/ally-test"} {
				if err := backend.FileCmd.Filecmd(&sftp.Request{Method: "Mkdir", Filepath: dir}); err != nil {
					t.Fatal(err)
				}
			}
			a, alias, _ := newRemoteProtocolTestApp(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
				defer ch.Close()
				r := <-requests
				if r == nil || r.Type != "subsystem" {
					return
				}
				_ = r.Reply(true, nil)
				go ssh.DiscardRequests(requests)
				handlers := backend
				handlers.FileCmd = remoteDeleteFault{handlers.FileCmd, ch, calls, test.lost}
				server := sftp.NewRequestServer(ch, handlers)
				defer server.Close()
				_ = server.Serve()
			})
			// The fault handler applies only to the target, not the staging file.
			if _, err := a.remoteCreateFile(t.Context(), RemoteCreateFileRequest{Alias: alias, Path: target, Content: "data", Overwrite: true}); err != nil {
				t.Fatal(err)
			}
			result, err := a.remoteDeletePath(t.Context(), RemoteDeletePathRequest{Alias: alias, Paths: []string{target}})
			if err != nil || len(result.Paths) != 1 || result.Paths[0].ErrorCode != test.code || result.FailedCount != 1 {
				t.Fatalf("delete outcome = %+v, %v", result, err)
			}
			if len(calls) != 1 || <-calls != "Remove" {
				t.Fatal("file deletion did not use exactly one unlink request")
			}
			list, err := backend.FileList.Filelist(sftp.NewRequest("Stat", target))
			if test.lost {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("lost reply did not follow a committed unlink: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("replacement directory was removed: %v", err)
			}
			infos := make([]os.FileInfo, 1)
			if n, _ := list.ListAt(infos, 0); n != 1 || !infos[0].IsDir() {
				t.Fatalf("replacement directory was removed: %v", infos)
			}
		})
	}
}

func TestRemoteSFTPDeleteChecksSymlinkParentsOnLexicalServer(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	tree := tempDirWithoutSymlinks(t)
	outside := tempDirWithoutSymlinks(t)
	file := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tree, "linked-parent")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS == "windows" && !errors.Is(err, os.ErrExist) {
			t.Skipf("directory symlinks are unavailable: %v", err)
		}
		t.Fatal(err)
	}
	ctx := t.Context()
	_, err := a.remoteDeletePath(ctx, RemoteDeletePathRequest{Alias: alias, Paths: []string{remotePath(filepath.Join(link, "keep.txt"))}})
	if toolErrorCode(err) != "E_DELETE_BLOCKED" {
		t.Fatalf("deletion through a lexical symlink parent = %v", err)
	}
	result, err := a.remoteDeletePath(ctx, RemoteDeletePathRequest{Alias: alias, Paths: []string{remotePath(link)}})
	if err != nil || len(result.Paths) != 1 || !result.Paths[0].OK || !result.Paths[0].WasSymlink {
		t.Fatalf("delete the link itself: %+v, %v", result, err)
	}
	requireTransferOriginal(t, file, []byte("keep"))
}

func TestRemoteCommandSavesRecoverableLocalLog(t *testing.T) {
	const beginning = "BEGIN�\n"
	const ending = "\n�FINAL_ERROR\n"
	output := beginning + strings.Repeat("中", maxToolOutput) + ending
	a, alias, server := newRemoteProtocolTestApp(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
		defer ch.Close()
		r := <-requests
		if r == nil || r.Type != "exec" {
			return
		}
		_ = r.Reply(true, nil)
		var args struct{ Command string }
		_ = ssh.Unmarshal(r.Payload, &args)
		code := uint32(3)
		if strings.Contains(args.Command, "ally-shell:%s:%s") {
			_, _ = io.WriteString(ch, "ally-shell:/bin/bash:\n")
			code = 0
		} else {
			_, _ = io.WriteString(ch, output)
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
	})
	for i := 0; i < 2; i++ {
		result, err := a.remoteRunCommand(t.Context(), RemoteRunCommandRequest{Alias: alias, Command: "echo example"})
		if err != nil || result.ExitCode != 3 || result.OutputFileIncomplete || !result.OutputFileLocal || !result.Truncated {
			t.Fatalf("command status = %+v, %v", result, err)
		}
		if !strings.HasPrefix(result.Output, beginning) || !strings.HasSuffix(result.Output, ending) || !utf8.ValidString(result.Output) || len(result.Output) > maxToolOutput {
			t.Fatal("command output boundaries lost")
		}
		log, err := os.ReadFile(result.OutputFilePath)
		if err != nil || string(log) != output {
			t.Fatalf("full local log: %d bytes, %v", len(log), err)
		}
		if outcome := renderCommandResultForModel(result); !strings.Contains(outcome, "log-location=local") || !strings.Contains(outcome, "FINAL_ERROR") {
			t.Fatal("model cannot identify the local log and final error")
		}
	}
	if n := server.connections.Load(); n != 1 {
		t.Fatalf("command used %d transports", n)
	}
}

func TestRemoteSFTPMixedLargeFileRanges(t *testing.T) {
	a, alias, remotePath := newSFTPTestApp(t)
	file, err := os.CreateTemp(t.TempDir(), "*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = file.WriteAt([]byte(strings.Repeat("line\n", 27000)+"last line\n"), maxReadFileBytes); err != nil {
		t.Fatal(err)
	}
	path := remotePath(file.Name())
	for _, tailIndex := range []int{0, 1} {
		files := []BatchReadFileRequest{{Path: path}, {Path: path}}
		files[tailIndex].TailLines = 1
		got, err := a.remoteReadFile(t.Context(), RemoteReadFileRequest{Alias: alias, Files: files})
		if err != nil || len(got.Files) != 2 || !strings.Contains(got.Files[tailIndex].Content, "last line") || got.Files[1-tailIndex].ErrorCode != "E_FILE_TOO_LARGE" {
			t.Fatalf("mixed read: %+v %v", got, err)
		}
	}
}

func TestRemoteTransferProgressCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &captureEventSink{}
		a := &App{events: sink}
		counter, stop := a.trackRemoteTransfer(t.Context(), toolExecutionMeta{}, 100)
		defer stop()
		counter.Write(make([]byte, 15))
		<-time.After(500 * time.Millisecond)
		synctest.Wait()
		if sink.count != 1 || sink.payload.(map[string]any)["transferBytes"] != int64(0) {
			t.Fatalf("initial progress: %+v", sink)
		}
		counter.Write(make([]byte, 25))
		<-time.After(500 * time.Millisecond)
		synctest.Wait()
		if sink.count != 2 || sink.payload.(map[string]any)["transferBytes"] != int64(40) {
			t.Fatalf("one second progress: %+v", sink)
		}
	})
}
