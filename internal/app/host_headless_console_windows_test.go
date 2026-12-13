// SPDX-License-Identifier: GPL-3.0-only
//go:build windows

package app

import (
	"context"
	"net"
	"net/url"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestHeadlessConsoleInterrupt(t *testing.T) {
	// Never broadcast a control event to the developer's terminal.
	if os.Getenv("ALLY_TEST_PRIVATE_CONSOLE") != "1" {
		home := redirectAppStateDir(t)
		t.Setenv("ALLY_DATA_DIR", home)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHeadlessConsoleInterrupt$")
		cmd.Env = append(os.Environ(), "ALLY_TEST_PRIVATE_CONSOLE=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private console: %v\n%s", err, out)
		}
		return
	}
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var pid uint32
	count, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pid)), 1)
	if count != 1 || pid != uint32(os.Getpid()) {
		t.Fatal("expected an isolated console")
	}
	input, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	h := windows.Handle(input.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		t.Fatal(err)
	}
	raw := mode &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT)
	if err := windows.SetConsoleMode(h, raw); err != nil {
		t.Fatal(err)
	}
	restore := enableConsoleInterrupt(h)
	if restore == nil || windows.GetConsoleMode(h, &mode) != nil || mode != raw|windows.ENABLE_PROCESSED_INPUT {
		t.Fatal("Ctrl+C still goes to the line editor")
	}
	restore()
	if windows.GetConsoleMode(h, &mode) != nil || mode != raw {
		t.Fatal("prompt mode not restored")
	}
	// Reproduce start /b's inherited ignore flag before registering the handler.
	if ok, _, err := kernel.NewProc("SetConsoleCtrlHandler").Call(0, 1); ok == 0 {
		t.Fatal(err)
	}
	ctx, stop := headlessConsoleContext()
	defer stop()
	out := &headlessOutput{urls: make(chan string, 4)}
	done := make(chan error, 1)
	go func() { done <- NewApp().serveHeadless(ctx, ServerConfig{Host: "127.0.0.1", Token: "test"}, out) }()
	var base string
	select {
	case base = <-out.urls:
	case err := <-done:
		t.Fatalf("startup failed: %v", err)
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	addr, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", addr.Host)
	if err != nil {
		t.Fatalf("port still occupied: %v", err)
	}
	ln.Close()
	next := NewApp()
	if err := next.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	defer next.runtime.lock.Unlock()
}
