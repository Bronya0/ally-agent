// SPDX-License-Identifier: GPL-3.0-only

package sshclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var ErrSFTPUnavailable = errors.New("SSH server rejected the SFTP subsystem")

// SFTPClient keeps the transport's server dialect with the subsystem. Stock
// Win32 OpenSSH does not expose directory junctions through SFTP LSTAT.
type SFTPClient struct {
	sftpFileOps
	wire         *sftpWire
	removeMu     sync.Mutex
	Win32OpenSSH bool
}

// Keep the library's file-or-directory Remove and recursive RemoveAll out of
// the tool layer. Each deletion method below has exactly one allowed effect.
type sftpFileOps interface {
	HasExtension(string) (string, bool)
	Stat(string) (os.FileInfo, error)
	Lstat(string) (os.FileInfo, error)
	ReadLink(string) (string, error)
	RealPath(string) (string, error)
	ReadDirContext(context.Context, string) ([]os.FileInfo, error)
	Open(string) (*sftp.File, error)
	OpenFile(string, int) (*sftp.File, error)
	Mkdir(string) error
	Chtimes(string, time.Time, time.Time) error
	Link(string, string) error
	PosixRename(string, string) error
	RemoveDirectory(string) error
}

func (c *SFTPClient) RemoveDirectory(path string) error {
	c.removeMu.Lock()
	defer c.removeMu.Unlock()
	return c.sftpFileOps.RemoveDirectory(path)
}

func (c *SFTPClient) RemoveFile(path string) error {
	c.removeMu.Lock()
	defer c.removeMu.Unlock()
	c.wire.unlink.Store(&path)
	defer c.wire.unlink.Store(nil)
	return c.sftpFileOps.RemoveDirectory(path)
}

// SFTP v3 REMOVE and RMDIR have identical request bodies and status replies.
// pkg/sftp exposes only a single-packet RMDIR, so select the REMOVE opcode at
// the wire boundary and let the client match request IDs and decode the reply.
// Reject unexpected framing before sending bytes during an unlink request.
type sftpWire struct {
	io.WriteCloser
	unlink atomic.Pointer[string]
}

func (w *sftpWire) Write(packet []byte) (int, error) {
	const fxpRemove, fxpRmdir = 13, 15
	if name := w.unlink.Load(); name != nil {
		if len(packet) < 13 || packet[4] != fxpRmdir ||
			int(binary.BigEndian.Uint32(packet[:4])) != len(packet)-4 ||
			int(binary.BigEndian.Uint32(packet[9:13])) != len(packet)-13 || string(packet[13:]) != *name {
			return 0, errors.New("unexpected SFTP file removal request framing")
		}
		packet = bytes.Clone(packet)
		packet[4] = fxpRemove
		w.unlink.Store(nil)
	}
	return w.WriteCloser.Write(packet)
}

// SFTP opens an independent subsystem channel on the shared transport. The
// idle budget follows server replies, so local buffering cannot hide a stall.
func (p *Pool) SFTP(ctx context.Context, key string, version uint64, cfg Config, use func(context.Context, *SFTPClient) error) error {
	return p.withTransport(ctx, key, version, cfg, func(entry *poolEntry) error {
		runCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		startup := time.AfterFunc(15*time.Second, func() {
			cancel(fmt.Errorf("start SFTP subsystem: %w", context.DeadlineExceeded))
		})
		defer startup.Stop()
		activity := &streamActivity{started: time.Now()}
		var client *sftp.Client
		var stderrDone chan struct{}
		err := p.withSessionChannel(runCtx, entry, 400*time.Millisecond, nil, nil, func(ch ssh.Channel, _ <-chan struct{}) error {
			if err := runCtx.Err(); err != nil {
				return err
			}
			stderrDone = make(chan struct{})
			go func() { _, _ = io.Copy(io.Discard, ch.Stderr()); close(stderrDone) }()
			ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
			if err != nil {
				return fmt.Errorf("request SFTP subsystem: %w", err)
			}
			if !ok {
				return ErrSFTPUnavailable
			}
			wire := &sftpWire{WriteCloser: ch}
			client, err = sftp.NewClientPipe(streamReader{Reader: ch, activity: activity}, wire, sftp.UseFstat(true))
			if err != nil {
				return fmt.Errorf("initialize SFTP subsystem: %w", err)
			}
			if !startup.Stop() {
				return fmt.Errorf("start SFTP subsystem: %w", context.DeadlineExceeded)
			}
			if err := context.Cause(runCtx); err != nil {
				return err
			}
			activity.progress()
			go activity.watch(runCtx, cancel, streamIdleTimeout)
			return use(runCtx, &SFTPClient{sftpFileOps: client, wire: wire, Win32OpenSSH: isWin32OpenSSH(entry.client)})
		})
		if client != nil {
			_ = client.Close()
		}
		if stderrDone != nil {
			<-stderrDone
		}
		if err != nil && context.Cause(runCtx) != nil {
			return errors.Join(context.Cause(runCtx), err)
		}
		return err
	})
}

// ErrStreamIdle means no file bytes moved for the stream's idle budget.
var ErrStreamIdle = errors.New("SSH stream made no progress")

// Bound a transfer's silence without imposing a total size or duration cap.
const streamIdleTimeout = 2 * time.Minute

type streamActivity struct {
	started time.Time
	last    atomic.Int64 // monotonic time since started
}

func (a *streamActivity) progress() {
	a.last.Store(int64(time.Since(a.started)))
}

func (a *streamActivity) watch(ctx context.Context, cancel context.CancelCauseFunc, idle time.Duration) {
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			last := time.Duration(a.last.Load())
			remaining := idle - (time.Since(a.started) - last)
			if remaining <= 0 {
				cancel(fmt.Errorf("%w for %s", ErrStreamIdle, idle))
				return
			}
			timer.Reset(remaining)
		}
	}
}

type streamReader struct {
	io.Reader
	activity *streamActivity
}

func (r streamReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 {
		r.activity.progress()
	}
	return n, err
}
