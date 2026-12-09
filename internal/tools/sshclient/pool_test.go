package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestPoolInvalidationDuringDial(t *testing.T) {
	started := make(chan struct{})
	unblock := make(chan struct{})
	defer close(unblock)
	server := startTestServer(t, func(c *ssh.ServerConfig) {
		c.PasswordCallback = func(_ ssh.ConnMetadata, _ []byte) (*ssh.Permissions, error) {
			close(started)
			<-unblock
			return nil, nil
		}
	})
	cfg := Config{Host: "test@" + server.host, Port: server.port, AuthMode: AuthModePassword, Password: "pw", KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts")}
	p := NewPool()
	defer p.Close()
	done := make(chan error, 1)
	go func() {
		_, err := p.Command(t.Context(), "node", 0, cfg, "echo old", "", time.Second, io.Discard)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("dial ended before authentication: %v", err)
	}
	p.Invalidate("node")
	if err := <-done; err == nil {
		t.Fatal("in-flight connection survived invalidation")
	}
	p.mu.Lock()
	_, exists := p.entries["node"]
	p.mu.Unlock()
	if exists {
		t.Fatal("invalidated connection entered pool")
	}
}

func TestPoolCanceledUnansweredOpenIsRetiredAndClosed(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(testSigner(t))
	opened := make(chan struct{})
	go func() {
		for i := 0; ; i++ {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if i > 0 {
				go serveTestConnection(conn, config, serveCommandFixture(func(_ string, ch ssh.Channel, _ <-chan *ssh.Request) {
					_, _ = io.WriteString(ch, "fresh")
					commandFixtureExit(ch, 0)
				}))
				continue
			}
			go func() {
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for range channels {
					close(opened)
					_ = server.Wait()
					return
				}
			}()
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	cfg := Config{Host: "test@127.0.0.1", Port: fmt.Sprint(addr.Port), AuthMode: AuthModePassword, Password: "pw", KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts")}
	p := NewPool()
	p.openGrace = 25 * time.Millisecond
	defer p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	defer cancel()
	go func() {
		_, err := p.Command(ctx, "node", 0, cfg, "echo fixture", "", time.Second, io.Discard)
		done <- err
	}()
	select {
	case <-opened:
	case err := <-done:
		t.Fatalf("session ended before channel open: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open: %v", err)
	}
	var output bytes.Buffer
	result, err := p.Command(t.Context(), "node", 0, cfg, "echo fresh", "", time.Second, &output)
	if err != nil || result.ExitCode != 0 || output.String() != "fresh" {
		t.Fatalf("replacement connection: %q %+v %v", &output, result, err)
	}
	deadline, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	for {
		p.mu.Lock()
		remaining, changed := len(p.all), p.changed
		p.mu.Unlock()
		if remaining == 1 {
			break
		}
		select {
		case <-changed:
		case <-deadline.Done():
			t.Fatal("stalled transport remained in pool")
		}
	}
}

func TestStreamActivityTimeoutAfterLastProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		activity := &streamActivity{started: time.Now()}
		go activity.watch(ctx, cancel, streamIdleTimeout)

		time.Sleep(streamIdleTimeout / 2) // synctest uses virtual time
		activity.progress()
		time.Sleep(streamIdleTimeout / 2)
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatalf("active transfer interrupted: %v", context.Cause(ctx))
		}
		time.Sleep(streamIdleTimeout / 2)
		synctest.Wait()
		if err := context.Cause(ctx); !errors.Is(err, ErrStreamIdle) {
			t.Fatalf("stalled transfer did not time out: %v", err)
		}
	})
}
