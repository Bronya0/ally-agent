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
	"os/exec"
	"syscall"
)

// createNoWindow 即 CREATE_NO_WINDOW：子进程拿不到控制台，因此不会闪出黑框。
// 不能用 SysProcAttr.HideWindow 代替它——原因见 terminalCommand 注释。
const createNoWindow = 0x08000000

// terminalCommand 优先使用 Windows Terminal，不可用时保留独立的 CMD 窗口。
func terminalCommand(path string) *exec.Cmd {
	wtPath, err := exec.LookPath("wt.exe")
	if err != nil {
		wtPath = ""
	}
	return windowsTerminalCommand(path, wtPath)
}

func windowsTerminalCommand(path, wtPath string) *exec.Cmd {
	var cmd *exec.Cmd
	if wtPath != "" {
		// 0 是最近使用的 Windows Terminal 窗口；没有窗口时由 WT 创建。
		// 旧版 WT 可能不会恢复已最小化的窗口，但标签页仍在该窗口中。
		cmd = exec.Command(wtPath, "-w", "0", "new-tab", "-d", path)
	} else {
		// Keep the independent interactive console, but pass the directory to
		// CreateProcess rather than letting cmd parse it as command text.
		// Disable AutoRun only for the launcher, not the interactive shell.
		cmd = exec.Command("cmd.exe", "/d", "/c", "start", "", "cmd.exe")
		cmd.Dir = path
	}
	// HideWindow 会沿激活链隐藏新开的终端窗口；CREATE_NO_WINDOW
	// 只让启动器不闪黑框，不隐藏真正显示的终端。
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd
}
