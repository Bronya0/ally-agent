// SPDX-License-Identifier: GPL-3.0-only

package sshclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type sessionOpenError struct{ error }

func (e *sessionOpenError) Unwrap() error { return e.error }

// A lease reserves one session slot. A failed channel open can reconnect because
// it cannot have run a command or changed a file. Nothing after open is replayed.
func (p *Pool) withTransport(ctx context.Context, key string, version uint64, cfg Config, use func(*poolEntry) error) error {
	if ctx == nil {
		return errors.New("SSH context is required")
	}
	for attempt := 0; ; attempt++ {
		setupCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		entry, err := p.acquire(setupCtx, key, version, cfg)
		cancel()
		if err != nil {
			return err
		}
		err = use(entry)
		var open *sessionOpenError
		var rejected *ssh.OpenChannelError
		reconnect := attempt == 0 && ctx.Err() == nil && errors.As(err, &open) && !errors.As(err, &rejected)
		if reconnect {
			p.mu.Lock()
			if p.entries[key] == entry {
				delete(p.entries, key)
				p.signal()
			}
			p.mu.Unlock()
		}
		p.release(entry)
		if !reconnect {
			return err
		}
	}
}

func (p *Pool) openSessionChannel(ctx context.Context, entry *poolEntry) (ssh.Channel, <-chan *ssh.Request, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-done:
		default:
			p.retireStalledChannel(entry, done)
		}
	})
	ch, requests, err := entry.client.OpenChannel("session", nil)
	close(done)
	stop()
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, context.Cause(ctx)
		}
		return nil, nil, &sessionOpenError{fmt.Errorf("open SSH channel: %w", err)}
	}
	return ch, requests, nil
}

// withSessionChannel keeps its slot until the peer closes the channel. Closing
// locally only sends a message. A stuck peer must not leak slots on a reusable
// transport or prevent cancellation from returning.
func (p *Pool) withSessionChannel(ctx context.Context, entry *poolEntry, cancelGrace time.Duration, interrupt func(ssh.Channel), receive func(*ssh.Request), use func(ssh.Channel, <-chan struct{}) error) error {
	ch, requests, err := p.openSessionChannel(ctx, entry)
	if err != nil {
		return err
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for req := range requests {
			if receive != nil {
				receive(req)
			}
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}()

	// Start the fallback before either signal or close, since both SSH
	// writes can block when a transport is no longer making progress.
	var arm sync.Once
	var fallback *time.Timer
	armFallback := func() {
		arm.Do(func() {
			fallback = time.AfterFunc(time.Second, func() {
				select {
				case <-closed:
				default:
					p.retireStalledChannel(entry, closed)
				}
			})
		})
	}
	watchDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(watchDone)
		select {
		case <-closed:
			return
		default:
		}
		armFallback()
		if interrupt != nil {
			interrupt(ch)
		}
		if cancelGrace > 0 {
			timer := time.NewTimer(cancelGrace)
			defer timer.Stop()
			select {
			case <-closed:
				return
			case <-timer.C:
			}
		}
		_ = ch.Close()
	})
	err = use(ch, closed)
	armFallback()
	_ = ch.Close()
	<-closed
	if !stop() {
		<-watchDone
	}
	fallback.Stop()
	return err
}

func copySSHOutput(channel ssh.Channel, stdout, stderr io.Writer) <-chan error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	done := make(chan error, 2)
	go func() { _, err := io.Copy(stdout, channel); done <- err }()
	go func() { _, err := io.Copy(stderr, channel.Stderr()); done <- err }()
	return done
}
