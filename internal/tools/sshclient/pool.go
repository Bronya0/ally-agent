// SPDX-License-Identifier: GPL-3.0-only

package sshclient

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Pool holds authenticated transports; every operation gets a separate session.
type Pool struct {
	mu        sync.Mutex
	entries   map[string]*poolEntry
	all       map[*poolEntry]bool
	versions  map[string]uint64
	changed   chan struct{}
	closed    bool
	openGrace time.Duration
}
type poolEntry struct {
	key           string
	client        *ssh.Client
	dialing       bool
	active        int
	idle          *time.Timer
	idleSince     time.Time
	dialCancel    context.CancelFunc
	platformMu    sync.Mutex
	platform      commandPlatform
	platformProbe chan struct{}
}

var ErrResultUnknown = errors.New("SSH operation may have executed; inspect the remote state before retrying")

const poolLimit = 16
const sessionsPerConnection = 4
const poolIdle = 5 * time.Minute
const canceledOpenGrace = 5 * time.Second

func NewPool() *Pool {
	return &Pool{entries: make(map[string]*poolEntry), all: make(map[*poolEntry]bool), versions: make(map[string]uint64), changed: make(chan struct{}), openGrace: canceledOpenGrace}
}
func (p *Pool) signal()                   { close(p.changed); p.changed = make(chan struct{}) }
func (p *Pool) Version(key string) uint64 { p.mu.Lock(); defer p.mu.Unlock(); return p.versions[key] }

// Invalidate removes a transport from admission; existing sessions finish normally.
func (p *Pool) Invalidate(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.versions[key]++
	if e := p.entries[key]; e != nil {
		delete(p.entries, key)
		if e.idle != nil {
			e.idle.Stop()
		}
		if e.dialCancel != nil {
			e.dialCancel()
		}
		if e.active == 0 && e.client != nil {
			delete(p.all, e)
			_ = e.client.Close()
		}
	}
	p.signal()
}
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	for e := range p.all {
		if e.dialCancel != nil {
			e.dialCancel()
		}
		if e.idle != nil {
			e.idle.Stop()
		}
		if e.client != nil {
			_ = e.client.Close()
		}
		if e.active == 0 {
			delete(p.all, e)
		}
	}
	clear(p.entries)
	p.signal()
}
func connect(ctx context.Context, cfg Config) (*ssh.Client, error) {
	ep, err := resolveEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	methods, closeAgent, err := authMethods(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer closeAgent()
	known := cfg.KnownHostsPath
	if known == "" {
		known, err = DefaultKnownHostsPath()
		if err != nil {
			return nil, err
		}
	}
	callback, err := newHostKeyCallback(ep.host, ep.port, known)
	if err != nil {
		return nil, err
	}
	return dial(ctx, ep, methods, callback)
}
func (p *Pool) acquire(ctx context.Context, key string, version uint64, cfg Config) (*poolEntry, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, errors.New("SSH connection pool is closed")
		}
		if p.versions[key] != version {
			p.mu.Unlock()
			return nil, errors.New("SSH node changed; retry the operation")
		}
		e := p.entries[key]
		if e != nil && !e.dialing && e.active < sessionsPerConnection {
			e.active++
			p.signal()
			if e.idle != nil {
				e.idle.Stop()
				e.idle = nil
			}
			p.mu.Unlock()
			return e, nil
		}
		if e == nil && len(p.all) >= poolLimit {
			var oldest *poolEntry
			for _, v := range p.entries {
				if !v.dialing && v.active == 0 && (oldest == nil || v.idleSince.Before(oldest.idleSince)) {
					oldest = v
				}
			}
			if oldest != nil {
				delete(p.entries, oldest.key)
				delete(p.all, oldest)
				if oldest.idle != nil {
					oldest.idle.Stop()
				}
				_ = oldest.client.Close()
			}
		}
		if e == nil && len(p.all) < poolLimit {
			e = &poolEntry{key: key, dialing: true, active: 1}
			p.entries[key] = e
			p.all[e] = true
			dialCtx, cancel := context.WithCancel(ctx)
			e.dialCancel = cancel
			p.mu.Unlock()
			client, err := connect(dialCtx, cfg)
			cancel()
			p.mu.Lock()
			e.dialCancel = nil
			valid := !p.closed && p.versions[key] == version && p.entries[key] == e
			if err != nil || !valid {
				delete(p.all, e)
				if p.entries[key] == e {
					delete(p.entries, key)
				}
				if client != nil {
					_ = client.Close()
				}
				p.signal()
				p.mu.Unlock()
				if err != nil {
					return nil, err
				}
				return nil, errors.New("SSH node changed during connection")
			}
			e.client = client
			e.dialing = false
			p.signal()
			p.mu.Unlock()
			go func() {
				_ = client.Wait()
				p.mu.Lock()
				if p.entries[key] == e {
					delete(p.entries, key)
					if e.active == 0 {
						delete(p.all, e)
					}
					p.signal()
				}
				p.mu.Unlock()
			}()
			return e, nil
		}
		ch := p.changed
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}
func (p *Pool) release(e *poolEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e.active--
	if e.active == 0 {
		if p.entries[e.key] != e || p.closed {
			delete(p.all, e)
			_ = e.client.Close()
		} else {
			e.idleSince = time.Now()
			var timer *time.Timer
			timer = time.AfterFunc(poolIdle, func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				if p.entries[e.key] == e && e.active == 0 && e.idle == timer {
					delete(p.entries, e.key)
					delete(p.all, e)
					_ = e.client.Close()
					p.signal()
				}
			})
			e.idle = timer
		}
	}
	p.signal()
}

// retireStalledChannel stops admitting work while giving any other active
// channels a bounded opportunity to finish on this transport.
func (p *Pool) retireStalledChannel(e *poolEntry, done <-chan struct{}) {
	p.mu.Lock()
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
		p.signal()
	}
	others := e.active > 1
	p.mu.Unlock()
	if !others {
		_ = e.client.Close()
		return
	}
	go func() {
		timer := time.NewTimer(p.openGrace)
		defer timer.Stop()
		for {
			p.mu.Lock()
			others, changed := e.active > 1, p.changed
			p.mu.Unlock()
			if !others {
				select {
				case <-done:
				default:
					_ = e.client.Close()
				}
				return
			}
			select {
			case <-done:
				return
			case <-changed:
			case <-timer.C:
				_ = e.client.Close()
				return
			}
		}
	}()
}
