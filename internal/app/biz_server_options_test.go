package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestServerOptionsHigherPriorityPortOverridesInvalidEnvironment(t *testing.T) {
	t.Setenv("ALLY_SERVER_HOST", "")
	t.Setenv("WAILS_SERVER_HOST", "")
	t.Setenv("ALLY_SERVER_PORT", "invalid")
	config := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(config, []byte(`{"port":49003}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--port", "49003"}, {"--config", config}} {
		if got, err := loadServerOptions(args, io.Discard); err != nil || got.Port != 49003 {
			t.Fatalf("valid higher-priority port was rejected: %v, %v", got.Port, err)
		}
	}
	if _, err := loadServerOptions(nil, io.Discard); err == nil || !strings.Contains(err.Error(), "ALLY_SERVER_PORT") {
		t.Fatalf("invalid default port not reported: %v", err)
	}
}

func TestServerOptionsPrecedenceAndValidation(t *testing.T) {
	t.Setenv("ALLY_SERVER_HOST", "")
	t.Setenv("ALLY_SERVER_PORT", "")
	t.Setenv("WAILS_SERVER_HOST", "")
	t.Setenv("WAILS_SERVER_PORT", "")
	dir := t.TempDir()
	config := filepath.Join(dir, "server.json")
	secret := filepath.Join(dir, "token")
	if err := os.WriteFile(secret, []byte("file-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"host":"0.0.0.0","port":49001,"maxRuns":12,"token":"config-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadServerOptions([]string{"--config", config, "--port", "49002", "--token-file", secret, "--data-dir", dir}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 49002 || cfg.Token != "file-secret" || cfg.DataDir != dir || cfg.MaxRuns != 12 {
		t.Fatal("server options did not honor explicit overrides")
	}
	cfg, err = loadServerOptions([]string{"--config", config, "--max-runs", "3"}, io.Discard)
	if err != nil || cfg.MaxRuns != 3 {
		t.Fatalf("max-runs override=%d: %v", cfg.MaxRuns, err)
	}
	for _, args := range [][]string{
		{"--max-runs", "-1"},
		{"--port", "0"}, {"--port", "65536"}, {"--host", ""}, {"--host", "1.2.3.4:5"}, {"--host", "host/name"}, {"--unknown"}, {"--token", "a", "--token-file", secret}, {"unexpected"},
	} {
		if _, err := loadServerOptions(args, io.Discard); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	for _, content := range []string{"null", `{"port":1,"typo":true}`, `{} {}`} {
		if err := os.WriteFile(config, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadServerOptions([]string{"--config", config}, io.Discard); err == nil {
			t.Fatalf("accepted %s", content)
		}
	}
}

func TestServerOptionsEnvironmentAndDefaults(t *testing.T) {
	t.Setenv("ALLY_SERVER_HOST", "")
	t.Setenv("ALLY_SERVER_PORT", "")
	t.Setenv("WAILS_SERVER_HOST", "")
	t.Setenv("WAILS_SERVER_PORT", "")
	cfg, err := loadServerOptions(nil, io.Discard)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != apiDefaultPort || cfg.MaxRuns != 0 {
		t.Fatalf("default options: %+v %v", cfg, err)
	}
	t.Setenv("WAILS_SERVER_HOST", "localhost")
	t.Setenv("WAILS_SERVER_PORT", "49001")
	t.Setenv("ALLY_SERVER_HOST", "0.0.0.0")
	t.Setenv("ALLY_SERVER_PORT", "49002")
	cfg, err = loadServerOptions(nil, io.Discard)
	if err != nil || cfg.Host != "0.0.0.0" || cfg.Port != 49002 {
		t.Fatalf("environment options: %+v %v", cfg, err)
	}
	cfg, err = loadServerOptions([]string{"--host", "::1", "--port", "49003"}, io.Discard)
	if err != nil || cfg.address() != "[::1]:49003" {
		t.Fatalf("CLI options: %+v %v", cfg, err)
	}
}

func TestRuntimeDataDirectoryLock(t *testing.T) {
	dir := t.TempDir()
	otherDir := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", otherDir)
	a := newAppState(dir)
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.stopRuntime(time.Second) })
	b := newAppState(dir)
	if err := b.acquireRuntimeLock(); err == nil {
		t.Fatal("second runtime acquired the same data directory")
	}
	other := NewApp()
	if err := other.acquireRuntimeLock(); err != nil {
		t.Fatalf("independent data directory was blocked: %v", err)
	}
	if err := other.stopRuntime(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := a.stopRuntime(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := b.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	if err := b.stopRuntime(time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeLockFileCannotBeChangedByFileTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", dir)
	a := NewApp()
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.stopRuntime(time.Second) })
	cfg := ConfigState{Workspace: t.TempDir()}
	lockPath := filepath.Join(dir, runtimeLockFileName)
	if _, err := a.createFileWithConfig(cfg, CreateFileRequest{Path: lockPath, Content: "replacement", Overwrite: true}); toolErrorCode(err) != "E_PROTECTED_PATH" {
		t.Fatalf("overwrite lock error = %v, want E_PROTECTED_PATH", err)
	}
	if _, err := a.deletePathsWithConfig(cfg, []string{lockPath}, false); toolErrorCode(err) != "E_PROTECTED_PATH" {
		t.Fatalf("delete lock error = %v, want E_PROTECTED_PATH", err)
	}
}

func TestRuntimeShutdownTimeoutKeepsDirectoryLocked(t *testing.T) {
	a := newApiTestApp(t)
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	_, cancel := context.WithCancel(context.Background())
	a.runs["blocked"] = cancel
	if err := a.stopRuntime(10 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "checkpoints") {
		t.Fatalf("expected bounded checkpoint failure: %v", err)
	}
	b := newAppState(a.AppDataDir())
	if err := b.acquireRuntimeLock(); err == nil {
		t.Fatal("released data lock while a task could still write")
	}
	delete(a.runs, "blocked")
	if err := a.stopRuntime(time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestSplitHeadlessArgs(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		headless bool
		rest     []string
	}{
		{[]string{"--headless", "--port", "1"}, true, []string{"--port", "1"}},
		{[]string{"--port", "1", "--headless"}, true, []string{"--port", "1"}},
		{[]string{"-headless", "--host", "::1"}, true, []string{"--host", "::1"}},
		{[]string{"--headless=false", "--port", "1"}, false, []string{"--port", "1"}},
		{[]string{"--port", "1"}, false, []string{"--port", "1"}},
		{nil, false, []string{}},
	} {
		rest, headless, err := SplitHeadlessArgs(tc.args)
		if err != nil || headless != tc.headless || !slices.Equal(rest, tc.rest) {
			t.Fatalf("%v -> %v %v %v", tc.args, rest, headless, err)
		}
	}
	// A value that happens to look like the switch is untouched.
	if rest, headless, err := SplitHeadlessArgs([]string{"--token=--headless"}); err != nil || headless || len(rest) != 1 {
		t.Fatalf("token value parsed as a switch: %v %v %v", rest, headless, err)
	}
	if _, _, err := SplitHeadlessArgs([]string{"--headless=maybe"}); err == nil {
		t.Fatal("invalid boolean accepted")
	}
}
