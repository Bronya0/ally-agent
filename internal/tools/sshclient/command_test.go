// SPDX-License-Identifier: GPL-3.0-only

package sshclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func commandFixtureExit(ch ssh.Channel, code uint32) {
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
}

func serveCommandFixture(run func(string, ssh.Channel, <-chan *ssh.Request)) func(ssh.Channel, <-chan *ssh.Request) {
	return func(ch ssh.Channel, requests <-chan *ssh.Request) {
		defer ch.Close()
		for r := range requests {
			var msg struct{ Command string }
			if r.Type != "exec" || ssh.Unmarshal(r.Payload, &msg) != nil {
				_ = r.Reply(false, nil)
				continue
			}
			_ = r.Reply(true, nil)
			if msg.Command == unixShellProbe {
				_, _ = io.WriteString(ch, "ally-shell:/bin/sh:timeout\n")
				commandFixtureExit(ch, 0)
				return
			}
			run(msg.Command, ch, requests)
			return
		}
	}
}

func newCommandTestPool(t *testing.T, handler func(ssh.Channel, <-chan *ssh.Request)) (*Pool, Config, *atomic.Int32) {
	t.Helper()
	var auth atomic.Int32
	srv := startTestServerWithHostKey(t, testSigner(t), func(c *ssh.ServerConfig) {
		c.PasswordCallback = func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { auth.Add(1); return nil, nil }
	}, handler)
	cfg := Config{Host: "test@" + srv.host, Port: srv.port, AuthMode: AuthModePassword, Password: "pw", KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts")}
	pool := NewPool()
	t.Cleanup(pool.Close)
	return pool, cfg, &auth
}

func TestPoolCancelCommandKeepsOtherSessionAndTransport(t *testing.T) {
	longStarted, peerStarted, finishPeer := make(chan struct{}), make(chan struct{}), make(chan struct{})
	signalSeen := make(chan struct{})
	var signals atomic.Int32
	pool, cfg, auth := newCommandTestPool(t, serveCommandFixture(func(line string, ch ssh.Channel, reqs <-chan *ssh.Request) {
		if strings.Contains(line, "fixture-cancel") {
			close(longStarted)
			for req := range reqs {
				var v struct{ Signal string }
				if req.Type == "signal" && !req.WantReply && ssh.Unmarshal(req.Payload, &v) == nil && v.Signal == "KILL" {
					// Keep the channel open without a remote exit receipt.
					if signals.Add(1) == 1 {
						close(signalSeen)
					}
				}
			}
			return
		}
		if strings.Contains(line, "fixture-peer") {
			close(peerStarted)
			<-finishPeer
		}
		_, _ = io.WriteString(ch, "peer output")
		commandFixtureExit(ch, 0)
	}))
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	longCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		CommandStatus
		output string
		err    error
	}
	run := func(ctx context.Context, cmd string, done chan<- outcome) {
		var buf bytes.Buffer
		status, err := pool.Command(ctx, "node", 0, cfg, cmd, "", time.Second, &buf)
		done <- outcome{status, buf.String(), err}
	}
	longDone, peerDone := make(chan outcome, 1), make(chan outcome, 1)
	go run(longCtx, "echo fixture-cancel", longDone)
	go run(ctx, "echo fixture-peer", peerDone)
	defer func() {
		select {
		case <-finishPeer:
		default:
			close(finishPeer)
		}
	}()
	for _, ready := range []chan struct{}{longStarted, peerStarted} {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("commands did not both start")
		}
	}
	cancel()
	var got outcome
	select {
	case got = <-longDone:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("cancel waited for the remote command channel to close")
	}
	select {
	case <-signalSeen:
	case <-ctx.Done():
		t.Fatal("original command channel never received KILL")
	}
	if !got.Started || got.Exited || !got.Cancelled || !errors.Is(got.err, context.Canceled) || !errors.Is(got.err, ErrResultUnknown) || signals.Load() != 1 {
		t.Fatalf("cancel outcome: %+v, %d signals", got, signals.Load())
	}
	close(finishPeer)
	got = <-peerDone
	if got.err != nil || !got.Exited || got.ExitCode != 0 || got.output != "peer output" || auth.Load() != 1 {
		t.Fatalf("peer outcome: %+v, %d authentications", got, auth.Load())
	}
	pool.Invalidate("node")
	if _, err := pool.Command(ctx, "node", 0, cfg, "echo stale", "", time.Second, io.Discard); err == nil {
		t.Fatal("stale node configuration was accepted")
	}
	if status, err := pool.Command(ctx, "node", pool.Version("node"), cfg, "echo fresh", "", time.Second, io.Discard); err != nil || status.ExitCode != 0 || auth.Load() != 2 {
		t.Fatalf("invalidated transport was reused: %+v, auth=%d, %v", status, auth.Load(), err)
	}
}

func TestPoolCommandTimeoutWithoutExitDoesNotReplay(t *testing.T) {
	var calls atomic.Int32
	pool, cfg, auth := newCommandTestPool(t, serveCommandFixture(func(_ string, ch ssh.Channel, reqs <-chan *ssh.Request) {
		calls.Add(1)
		_, _ = io.WriteString(ch, "partial output")
		// A server that cannot signal its command may close the channel
		// without reporting how the process ended.
		ssh.DiscardRequests(reqs)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const budget = 35 * time.Millisecond
	var output bytes.Buffer
	status, err := pool.Command(ctx, "node", 0, cfg, "echo side-effect", "", budget, &output)
	if !errors.Is(err, ErrResultUnknown) || !errors.Is(err, context.DeadlineExceeded) || !status.Started || status.Exited || !status.TimedOut || status.Cancelled || status.ExitCode != -1 {
		t.Fatalf("timeout: %+v, %v", status, err)
	}
	if calls.Load() != 1 || auth.Load() != 1 || output.String() != "partial output" {
		t.Fatalf("calls=%d auth=%d output=%q", calls.Load(), auth.Load(), output.String())
	}
}

func TestPoolCommandUnacknowledgedExecIsUnknown(t *testing.T) {
	var calls atomic.Int32
	sent := make(chan struct{})
	pool, cfg, _ := newCommandTestPool(t, func(ch ssh.Channel, reqs <-chan *ssh.Request) {
		defer ch.Close()
		for r := range reqs {
			var msg struct{ Command string }
			if r.Type != "exec" || ssh.Unmarshal(r.Payload, &msg) != nil {
				continue
			}
			if msg.Command == unixShellProbe {
				_ = r.Reply(true, nil)
				_, _ = io.WriteString(ch, "ally-shell:/bin/sh:\n")
				commandFixtureExit(ch, 0)
				return
			}
			if calls.Add(1) == 1 {
				close(sent)
			}
			// Leave the exec reply unknown and wait for channel close.
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := pool.Command(ctx, "node", 0, cfg, "echo maybe-started", "", 2*time.Second, io.Discard)
		done <- err
	}()
	select {
	case <-sent:
	case err := <-done:
		t.Fatalf("exec was never sent: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, ErrResultUnknown) || !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("unacknowledged execution: %v, %d calls", err, calls.Load())
	}
}

func TestPoolWindowsCommandWithoutSFTP(t *testing.T) {
	const cmd = `echo "中文 & %USERNAME%" & exit /b 7`
	var seen string
	pool, cfg, auth := newCommandTestPool(t, func(ch ssh.Channel, requests <-chan *ssh.Request) {
		defer ch.Close()
		for req := range requests {
			if req.Type != "exec" {
				_ = req.Reply(false, nil)
				return
			}
			var v struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &v)
			_ = req.Reply(true, nil)
			switch v.Command {
			case unixShellProbe:
				commandFixtureExit(ch, 1)
			case `cmd.exe /d /c echo ALLY_WINDOWS_SHELL`:
				_, _ = io.WriteString(ch, "ALLY_WINDOWS_SHELL\r\n")
				commandFixtureExit(ch, 0)
			default:
				seen = v.Command
				_, _ = io.WriteString(ch.Stderr(), "native stderr")
				commandFixtureExit(ch, 7)
			}
			return
		}
	})
	if err := pool.SFTP(t.Context(), "node", 0, cfg, nil); !errors.Is(err, ErrSFTPUnavailable) {
		t.Fatalf("SFTP rejection: %v", err)
	}
	var output bytes.Buffer
	status, err := pool.Command(t.Context(), "node", 0, cfg, cmd, "", time.Second, &output)
	if err != nil || status.ExitCode != 7 || seen != cmd || output.String() != "native stderr" || auth.Load() != 1 {
		t.Fatalf("Windows exec: %+v, command=%q, output=%q, auth=%d, %v", status, seen, &output, auth.Load(), err)
	}
}

func TestPoolCommandKeepsExitReceiptWhenOutputCollectionIsCancelled(t *testing.T) {
	received := make(chan struct{})
	var signals atomic.Int32
	pool, cfg, _ := newCommandTestPool(t, serveCommandFixture(func(_ string, ch ssh.Channel, reqs <-chan *ssh.Request) {
		_, _ = io.WriteString(ch, "parent output")
		commandFixtureExit(ch, 0)
		// Wait until the client has processed the exit status, then behave
		// like a command whose descendant still holds an output handle.
		_, _ = ch.SendRequest("fixture-barrier", true, nil)
		close(received)
		for req := range reqs {
			if req.Type == "signal" {
				signals.Add(1)
			}
		}
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	type outcome struct {
		status CommandStatus
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		status, err := pool.Command(ctx, "node", 0, cfg, "echo parent", "", 3*time.Second, &output)
		done <- outcome{status, err}
	}()
	select {
	case result := <-done:
		t.Fatalf("command ended before fixture reported its receipt: %+v", result)
	case <-received:
	}
	cancel()
	got := <-done
	if !got.status.Exited || got.status.ExitCode != 0 || got.status.Cancelled || !errors.Is(got.err, context.Canceled) || errors.Is(got.err, ErrResultUnknown) {
		t.Fatalf("confirmed exit with interrupted output collection: %+v, %v", got.status, got.err)
	}
	if signals.Load() != 0 || output.String() != "parent output" {
		t.Fatalf("signals=%d, output=%q", signals.Load(), output.String())
	}
}
