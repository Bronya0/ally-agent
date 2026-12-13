// SPDX-License-Identifier: GPL-3.0-only
//go:build !windows

package app

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func attachHeadlessConsole() {}

func headlessConsoleContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
