// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.

//go:build windows

package app

import (
	"slices"
	"testing"
)

func TestWindowsTerminalCommand(t *testing.T) {
	const workspace = `C:\开发 Workspace\R&D`
	const wt = `C:\Program Files\Terminal\wt.exe`
	for _, tc := range []struct {
		name string
		wt   string
		dir  string
		args []string
	}{
		{"new tab in existing terminal", wt, "", []string{wt, "-w", "0", "new-tab", "-d", workspace}},
		{"separate CMD without Windows Terminal", "", workspace, []string{"cmd.exe", "/d", "/c", "start", "", "cmd.exe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := windowsTerminalCommand(workspace, tc.wt)
			if cmd.Dir != tc.dir {
				t.Fatalf("launcher directory = %q, want %q", cmd.Dir, tc.dir)
			}
			if !slices.Equal(cmd.Args, tc.args) {
				t.Fatalf("args = %q, want %q", cmd.Args, tc.args)
			}
			if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&createNoWindow == 0 || cmd.SysProcAttr.HideWindow {
				t.Fatalf("launcher must avoid console flash without hiding the actual terminal: %+v", cmd.SysProcAttr)
			}
		})
	}
}
