// SPDX-License-Identifier: GPL-3.0-only

package sshclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type CommandStatus struct {
	Started   bool
	Exited    bool
	ExitCode  int
	Signal    string
	Shell     string
	TimedOut  bool
	Cancelled bool
	Duration  time.Duration
}

var ErrCancelSignalWrite = errors.New("could not write SSH KILL request")

type commandPlatform struct {
	shell   string
	timeout string
	windows bool
}

// The probe is read-only and contains no user bytes. The result is cached on
// the authenticated transport, so a replacement connection probes again.
const unixShellProbe = `sh -c 'case "$(uname -s 2>/dev/null)" in MSYS*|MINGW*|CYGWIN*) exit 1;; esac; if [ -x /bin/bash ]; then s=/bin/bash; else s=/bin/sh; fi; t=; for n in timeout gtimeout; do if LC_ALL=C "$n" --version 2>/dev/null | grep -q "GNU coreutils"; then t=$n; break; fi; done; printf "ally-shell:%s:%s\n" "$s" "$t"'`

func isWin32OpenSSH(client *ssh.Client) bool {
	return strings.HasPrefix(string(client.ServerVersion()), "SSH-2.0-OpenSSH_for_Windows")
}

func (p *Pool) commandPlatform(ctx context.Context, entry *poolEntry) (commandPlatform, error) {
	if isWin32OpenSSH(entry.client) {
		return commandPlatform{shell: "default", windows: true}, nil
	}
	entry.platformMu.Lock()
	if entry.platform.shell != "" {
		platform := entry.platform
		entry.platformMu.Unlock()
		return platform, nil
	}
	if done := entry.platformProbe; done != nil {
		entry.platformMu.Unlock()
		select {
		case <-done:
			return p.commandPlatform(ctx, entry)
		case <-ctx.Done():
			return commandPlatform{}, context.Cause(ctx)
		}
	}
	entry.platformProbe = make(chan struct{})
	entry.platformMu.Unlock()
	defer func() {
		entry.platformMu.Lock()
		close(entry.platformProbe)
		entry.platformProbe = nil
		entry.platformMu.Unlock()
	}()
	var platform commandPlatform
	probe := func(command string) (string, error) {
		output := &limitedWriter{limit: 8192}
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		status, err := p.execOnTransport(probeCtx, entry, command, output, io.Discard, nil)
		if err != nil {
			if errors.Is(err, ErrResultUnknown) {
				if probeCtx.Err() != nil {
					return "", fmt.Errorf("probe remote shell: %w", context.Cause(probeCtx))
				}
				return "", errors.New("SSH disconnected during shell detection, before the requested command was sent")
			}
			return "", fmt.Errorf("probe remote shell: %w", err)
		}
		if !status.Exited || status.ExitCode != 0 {
			return "", nil
		}
		return string(output.Bytes()), nil
	}
	text, err := probe(unixShellProbe)
	if err != nil {
		return platform, err
	}
	for line := range strings.Lines(text) {
		shell, timer, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || shell != "ally-shell" {
			continue
		}
		shell, timer, _ = strings.Cut(timer, ":")
		if (shell == "/bin/bash" || shell == "/bin/sh") && (timer == "" || timer == "timeout" || timer == "gtimeout") {
			platform = commandPlatform{shell: shell, timeout: timer}
			break
		}
	}
	if platform.shell == "" {
		text, err = probe(`cmd.exe /d /c echo ALLY_WINDOWS_SHELL`)
		if err != nil {
			return platform, err
		}
		if strings.TrimSpace(text) == "ALLY_WINDOWS_SHELL" {
			platform = commandPlatform{shell: "default", windows: true}
		} else {
			return platform, errors.New("could not select a remote shell: SSH must allow sh or a Windows OpenSSH command shell")
		}
	}
	entry.platformMu.Lock()
	entry.platform = platform
	entry.platformMu.Unlock()
	return platform, nil
}

// ShellQuote quotes one literal argument for a POSIX shell.
func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func (platform commandPlatform) commandLine(command, shell string, timeout time.Duration) (line, usedShell string, err error) {
	if platform.windows {
		if shell != "" {
			return "", "", errors.New("on Windows omit shell to use the server's configured shell")
		}
		return command, platform.shell, nil
	}
	if shell == "" {
		shell = platform.shell
	}
	args := ShellQuote(shell) + " -c " + ShellQuote(command)
	if platform.timeout != "" {
		// The local timer owns the timeout result. The remote timer is a
		// backstop for disconnects or servers that ignore SSH signals.
		seconds := strconv.FormatInt(int64(timeout/time.Second)+1, 10)
		args = platform.timeout + " --preserve-status -k 1s " + seconds + "s " + args
	}
	// exec in the login shell keeps GNU timeout on the SSH session's original
	// process group. A fork here could let the watchdog escape a session KILL.
	return "exec sh -c " + ShellQuote("exec "+args+" </dev/null 2>&1"), shell, nil
}

type lockedOutput struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *lockedOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(data)
}

// Command sends exactly one noninteractive exec request. Explicit cancellation
// of a running command returns after the KILL write, not after an exit receipt.
func (p *Pool) Command(ctx context.Context, key string, version uint64, cfg Config, command, shell string, timeout time.Duration, output io.Writer) (CommandStatus, error) {
	status := CommandStatus{ExitCode: -1}
	if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) || timeout <= 0 {
		return status, errors.New("SSH command requires non-empty text without NUL and a positive timeout")
	}
	if output == nil {
		output = io.Discard
	}
	merged := &lockedOutput{w: output}
	type outcome struct {
		status CommandStatus
		err    error
	}
	done := make(chan outcome, 1)
	var once sync.Once
	finish := func(status CommandStatus, err error) {
		once.Do(func() { done <- outcome{status, err} })
	}
	// The worker keeps the pool lease until channel teardown, even when the
	// caller has already moved on after writing KILL.
	go func(status CommandStatus) {
		err := p.withTransport(ctx, key, version, cfg, func(entry *poolEntry) error {
			platform, err := p.commandPlatform(ctx, entry)
			if err != nil {
				return err
			}
			line, usedShell, err := platform.commandLine(command, shell, timeout)
			if err != nil {
				return err
			}
			started := time.Now()
			runCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			status, err = p.execOnTransport(runCtx, entry, line, merged, merged, func(sendErr error) {
				finish(CommandStatus{Started: true, Cancelled: true, ExitCode: -1, Shell: usedShell, Duration: time.Since(started)}, sendErr)
			})
			status.Duration = time.Since(started)
			status.Shell = usedShell
			return err
		})
		finish(status, err)
	}(status)
	result := <-done
	// The caller may now finalize its output log. Discard any bytes that
	// arrive while the SSH channel is still being closed in the background.
	merged.mu.Lock()
	merged.w = io.Discard
	merged.mu.Unlock()
	return result.status, result.err
}

func (p *Pool) execOnTransport(ctx context.Context, entry *poolEntry, line string, stdout, stderr io.Writer, onCancelWritten func(error)) (CommandStatus, error) {
	status := CommandStatus{ExitCode: -1}
	receipt := CommandStatus{ExitCode: -1}
	var causeAtExit error
	var accepted, exited atomic.Bool
	var grace time.Duration
	var interrupt func(ssh.Channel)
	if onCancelWritten != nil {
		grace = 400 * time.Millisecond
		var once sync.Once
		interrupt = func(ch ssh.Channel) {
			if accepted.Load() && !exited.Load() {
				once.Do(func() {
					_, sendErr := ch.SendRequest("signal", false, ssh.Marshal(struct{ Signal string }{"KILL"}))
					if ctx.Err() == context.Canceled {
						if sendErr != nil {
							sendErr = fmt.Errorf("%w: %w", ErrCancelSignalWrite, sendErr)
						}
						onCancelWritten(errors.Join(context.Cause(ctx), ErrResultUnknown, sendErr))
					}
				})
			}
		}
	}
	var outputDone <-chan error
	err := p.withSessionChannel(ctx, entry, grace, interrupt, func(req *ssh.Request) {
		if receipt.Exited {
			return
		}
		switch req.Type {
		case "exit-status":
			var v struct{ Status uint32 }
			if ssh.Unmarshal(req.Payload, &v) == nil {
				receipt.Exited, receipt.ExitCode = true, int(v.Status)
			}
		case "exit-signal":
			var v struct {
				Signal            string
				CoreDumped        bool
				Message, Language string
			}
			if ssh.Unmarshal(req.Payload, &v) == nil && v.Signal != "" {
				receipt.Exited, receipt.Signal = true, v.Signal
			}
		}
		if receipt.Exited {
			causeAtExit = context.Cause(ctx)
			exited.Store(true)
		}
	}, func(ch ssh.Channel, closed <-chan struct{}) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		outputDone = copySSHOutput(ch, stdout, stderr)
		ok, err := ch.SendRequest("exec", true, ssh.Marshal(struct{ Command string }{line}))
		if err != nil {
			return errors.Join(ErrResultUnknown, err)
		}
		if !ok {
			return errors.New("SSH server rejected the exec request")
		}
		status.Started = true
		accepted.Store(true)
		// The exec acknowledgement can race the cancellation watcher.
		if interrupt != nil && ctx.Err() != nil {
			interrupt(ch)
		}
		// No input prompts, including on Windows.
		_ = ch.CloseWrite()
		<-closed
		return nil
	})
	if outputDone != nil {
		err = errors.Join(err, <-outputDone, <-outputDone)
	}
	if receipt.Exited {
		status.Started, status.Exited = true, true
		status.ExitCode, status.Signal = receipt.ExitCode, receipt.Signal
		if errors.Is(err, ErrResultUnknown) {
			err = fmt.Errorf("exec acknowledgement was interrupted after a confirmed exit: %v", err)
		}
		if causeAtExit == nil && ctx.Err() != nil {
			err = errors.Join(err, fmt.Errorf("collection interrupted after command exit: %w", context.Cause(ctx)))
		}
	} else {
		causeAtExit = context.Cause(ctx)
		if status.Started {
			err = errors.Join(ErrResultUnknown, errors.New("SSH channel closed without an exit status"), err)
		}
	}
	if causeAtExit != nil {
		status.TimedOut = errors.Is(causeAtExit, context.DeadlineExceeded)
		status.Cancelled = errors.Is(causeAtExit, context.Canceled)
		if err != nil {
			err = errors.Join(causeAtExit, err)
		}
	}
	return status, err
}
