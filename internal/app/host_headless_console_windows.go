// SPDX-License-Identifier: GPL-3.0-only
//go:build windows

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Release builds use the GUI subsystem. Reuse the invoking shell's console
// without opening a window; keep valid redirected output handles unchanged.
func attachHeadlessConsole() {
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	kernel.NewProc("AttachConsole").Call(uintptr(^uint32(0))) // ATTACH_PARENT_PROCESS
	for _, stream := range []struct {
		file **os.File
		id   uint32
		name string
	}{{&os.Stdout, windows.STD_OUTPUT_HANDLE, "stdout"}, {&os.Stderr, windows.STD_ERROR_HANDLE, "stderr"}} {
		if _, err := (*stream.file).Stat(); err == nil {
			continue
		}
		if handle, err := windows.GetStdHandle(stream.id); err == nil && handle != 0 && handle != windows.InvalidHandle {
			*stream.file = os.NewFile(uintptr(handle), stream.name)
		}
	}
}

func headlessConsoleContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	// AttachConsole resets Go's console handlers. Register once for the lifetime
	// of this process and leave HTTP shutdown and checkpointing to RunHeadless.
	setHandler := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")
	finished := make(chan struct{})
	handler := windows.NewCallback(func(event uint32) uintptr {
		switch event {
		case windows.CTRL_C_EVENT, windows.CTRL_BREAK_EVENT:
			go cancel()
		case windows.CTRL_CLOSE_EVENT, windows.CTRL_LOGOFF_EVENT, windows.CTRL_SHUTDOWN_EVENT:
			// Windows can terminate the process as soon as this callback returns.
			go cancel()
			<-finished
		default:
			return 0
		}
		return 1
	})
	if ok, _, err := setHandler.Call(handler, 1); ok == 0 {
		fmt.Fprintln(os.Stderr, "Ctrl+C unavailable:", err)
		return ctx, cancel
	}
	// CMD's start /b passes down an ignore-Ctrl+C flag.
	setHandler.Call(0, 0)
	restore := enablePowerShellInterrupt()
	return ctx, func() {
		cancel()
		if restore != nil {
			restore()
		}
		setHandler.Call(handler, 0)
		close(finished)
	}
}

// Interactive PowerShell 7 may return to PSReadLine immediately for a GUI
// executable. Only adjust that shell's raw prompt, never redirected jobs or
// other terminal hosts. No reader competes with the shell for keystrokes.
func enablePowerShellInterrupt() func() {
	var mode uint32
	if windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &mode) != nil {
		return nil
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getppid()))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(parent)
	var path [windows.MAX_PATH]uint16
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(parent, 0, &path[0], &size) != nil || !strings.EqualFold(filepath.Base(windows.UTF16ToString(path[:size])), "pwsh.exe") {
		return nil
	}
	input, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	restore := enableConsoleInterrupt(windows.Handle(input.Fd()))
	if restore == nil {
		input.Close()
		return nil
	}
	return func() { restore(); input.Close() }
}

func enableConsoleInterrupt(h windows.Handle) func() {
	var original, current uint32
	if windows.GetConsoleMode(h, &original) != nil || original&(windows.ENABLE_PROCESSED_INPUT|windows.ENABLE_LINE_INPUT) != 0 {
		return nil
	}
	// Some hosts report ERROR_INVALID_PARAMETER for the shell's existing
	// echo-without-line mode even when they apply the change. Check the result.
	enabled := original | windows.ENABLE_PROCESSED_INPUT
	_ = windows.SetConsoleMode(h, enabled)
	if windows.GetConsoleMode(h, &current) != nil || current != enabled {
		fmt.Fprintln(os.Stderr, "Shell handles Ctrl+C. Stop with Ctrl+Break or POST /api/v1/shutdown.")
		return nil
	}
	return func() {
		// Don't overwrite a new mode selected by the shell while we were running.
		if windows.GetConsoleMode(h, &current) == nil && current == enabled {
			_ = windows.SetConsoleMode(h, original)
		}
	}
}
