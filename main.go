// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"fmt"
	"os"

	"ally-dev/desktop"
	"ally-dev/internal/app"
)

// main 是程序入口：--headless 走无头模式，否则启动桌面窗口。
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--print-api-token" {
		os.Exit(app.RunPrintAPIToken())
	}
	if len(os.Args) == 2 && (os.Args[1] == "--migrate-sessions" || os.Args[1] == "--migrate-data") {
		os.Exit(app.RunSessionMigration())
	}
	args, headless, err := app.SplitHeadlessArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if headless {
		os.Exit(app.RunHeadless(args))
	}
	// 启动桌面主循环
	desktop.Run()
}
