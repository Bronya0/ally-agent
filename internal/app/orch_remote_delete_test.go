// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestRemoteDeleteDispatch(t *testing.T) {
	const dir = "/tmp/ally-中文 '$(literal)"
	for _, tc := range []struct {
		reply, code string
		exit        uint32
	}{
		{"deleted", "", 0},
		{"file", "", 0},
		{"rejected", "E_REMOTE_DELETE", 0},
		{"failed", "E_REMOTE_DELETE", 1},
		{"changed", "E_DELETE_BLOCKED", 42},
		{"lost", "E_SSH_RESULT_UNKNOWN", 0},
	} {
		t.Run(tc.reply, func(t *testing.T) {
			fs := sftp.InMemHandler()
			for _, p := range []string{"/tmp", dir, dir + "/nested"} {
				if err := fs.FileCmd.Filecmd(sftp.NewRequest("Mkdir", p)); err != nil {
					t.Fatal(err)
				}
			}
			var calls, subsystems atomic.Int32
			a, alias, _ := newRemoteProtocolTestApp(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
				defer ch.Close()
				r := <-requests
				if r == nil {
					return
				}
				exit := uint32(0)
				if r.Type == "subsystem" {
					_ = r.Reply(true, nil)
					go ssh.DiscardRequests(requests)
					subsystems.Add(1)
					s := sftp.NewRequestServer(ch, fs)
					defer s.Close()
					_ = s.Serve()
					return
				}
				var arg struct{ Command string }
				if r.Type != "exec" || ssh.Unmarshal(r.Payload, &arg) != nil {
					t.Error("unexpected SSH request")
					return
				}
				if strings.Contains(arg.Command, "ally-shell:%s:%s") {
					_ = r.Reply(true, nil)
					_, _ = io.WriteString(ch, "ally-shell:/bin/sh:\n")
				} else {
					calls.Add(1)
					_ = r.Reply(tc.reply != "rejected", nil)
					if tc.reply == "lost" || tc.reply == "rejected" {
						return
					}
					exit = tc.exit
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exit}))
			})
			file := dir + "/a.txt"
			if _, err := a.remoteCreateFile(t.Context(), RemoteCreateFileRequest{Alias: alias, Path: file, Content: "keep", Overwrite: true}); err != nil {
				t.Fatal(err)
			}
			subsystems.Store(0)
			paths := []string{dir, dir}
			switch tc.reply {
			case "file":
				paths = []string{file, "/tmp/missing"}
			case "lost":
				paths = []string{dir, file}
			case "deleted":
				if _, err := a.remoteDeletePath(t.Context(), RemoteDeletePathRequest{Alias: alias, Paths: []string{file, dir}}); toolErrorCode(err) != "E_DIR_REQUIRES_RECURSIVE" || calls.Load() != 0 {
					t.Fatalf("batch preflight: calls=%d, err=%v", calls.Load(), err)
				}
				subsystems.Store(0)
			}
			result, err := a.remoteDeletePath(t.Context(), RemoteDeletePathRequest{Alias: alias, Recursive: true, Paths: paths})
			if err != nil || len(result.Paths) != 2 || calls.Load() != 1 {
				t.Fatalf("exec count %d, result %+v, err %v", calls.Load(), result, err)
			}
			for i, slot := range result.Paths {
				want := tc.code
				if tc.reply == "lost" && i == 0 {
					want = "E_DELETE_BLOCKED"
				}
				if slot.OK != (want == "") || slot.ErrorCode != want {
					t.Fatalf("wrong per-path status: %+v", slot)
				}
			}
			if tc.reply == "file" && (result.Paths[0].Kind != "file" || !result.Paths[1].Absent) {
				t.Fatalf("file and missing slots: %+v", result)
			}
			// The mock exec never changes the filesystem. Any mutation is an SFTP delete.
			_, err = fs.FileList.Filelist(sftp.NewRequest("Stat", file))
			if err != nil || subsystems.Load() != 1 {
				t.Fatalf("unexpected SFTP deletion: %v, sessions=%d", err, subsystems.Load())
			}
		})
	}
}

func TestRemoteDeletePOSIX(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	root := tempDirWithoutSymlinks(t)
	run := func(script string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), sh, "-c", script)
		cmd.Dir = root
		return cmd.CombinedOutput()
	}
	out, err := run("pwd -P")
	if err != nil {
		t.Fatal(err)
	}
	parent := strings.TrimSpace(string(out))
	remove := func(p string, kind os.FileMode) ([]byte, error) {
		return run(sftpDeletion{leaf: parent + "/" + p, typeBits: kind}.command())
	}
	name := "-中文 '$(literal)"
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := remove(name, 0); err == nil {
		t.Fatalf("file deletion accepted a directory: %s", out)
	}
	if out, err := remove(name, os.ModeDir); err != nil {
		t.Fatalf("delete literal name: %s, %v", out, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target directory remained: %v", err)
	}
	if err := os.WriteFile(dir, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := remove(name, os.ModeDir); err == nil {
		t.Fatalf("accepted replacement file: %s", out)
	}
	requireTransferOriginal(t, dir, []byte("keep"))
	if out, err := remove(name, 0); err != nil {
		t.Fatalf("delete file: %s, %v", out, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file remained: %v", err)
	}

	t.Run("symlink", func(t *testing.T) {
		outside := filepath.Join(root, "outside")
		if err := os.Mkdir(outside, 0700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "link")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if out, err := remove("link", os.ModeDir); err == nil {
			t.Fatalf("accepted replacement symlink: %s", out)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("removed replacement symlink: %v", err)
		}
		if err := os.Mkdir(filepath.Join(outside, "keep"), 0700); err != nil {
			t.Fatal(err)
		}
		if out, err := remove("link/keep", os.ModeDir); err == nil {
			t.Fatalf("accepted replaced parent: %s", out)
		}
		if out, err := remove("link", os.ModeSymlink); err != nil {
			t.Fatalf("delete link: %s, %v", out, err)
		}
		if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("link remained: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
			t.Fatalf("followed a link outside the tree: %v", err)
		}
	})
}
