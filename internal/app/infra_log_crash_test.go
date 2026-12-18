// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestErrorLogCapturesStandardLogAndUncaughtPanic(t *testing.T) {
	if os.Getenv("ALLY_LOG_CRASH_TEST") == "1" {
		if _, _, err := InitErrorLogger(); err != nil {
			panic(err)
		}
		log.Print("standard log marker")
		done := make(chan struct{})
		go func() { panic("uncaught goroutine marker") }()
		<-done
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestErrorLogCapturesStandardLogAndUncaughtPanic$")
	cmd.Env = append(os.Environ(), "ALLY_LOG_CRASH_TEST=1", "ALLY_DATA_DIR="+dir)
	if err := cmd.Run(); err == nil {
		t.Fatal("expected child to crash")
	}
	b, err := os.ReadFile(filepath.Join(dir, "logs", errorLogFileName(todayDate())))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"standard log marker", "uncaught goroutine marker", "goroutine"} {
		if !strings.Contains(string(b), marker) {
			t.Fatalf("log missing %q: %s", marker, b)
		}
	}
}

func TestErrorLogRetention(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"error-2026-12-11.log", "error-2026-12-12.log", "error-2026-12-18.log", "error-2026-12-19.log", "error-other.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cleanupOldErrorLogs(dir, "2026-12-18")
	if _, err := os.Stat(filepath.Join(dir, "error-2026-12-11.log")); !os.IsNotExist(err) {
		t.Fatalf("expired log retained: %v", err)
	}
	for _, name := range []string{"error-2026-12-12.log", "error-2026-12-18.log", "error-2026-12-19.log", "error-other.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
