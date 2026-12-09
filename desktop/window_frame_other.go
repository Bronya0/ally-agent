// SPDX-License-Identifier: GPL-3.0-only
//go:build !windows

package desktop

import (
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
)

func configureWindowFrame(win *mygo.Window, header s.Color) {}
