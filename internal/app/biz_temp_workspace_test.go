// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.

package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// redirectTempRoot 把 Go 的临时目录根重定向到测试沙箱，绝不让测试触碰
// 真实的系统临时目录。
func redirectTempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TEMP", root)
	t.Setenv("TMP", root)
	return root
}

func TestCreateAndDeleteTempWorkspace(t *testing.T) {
	root := redirectTempRoot(t)
	a := NewApp()
	t.Cleanup(a.cleanupTempWorkspacesOnExit)

	dir, err := a.CreateTempWorkspace()
	if err != nil {
		t.Fatalf("CreateTempWorkspace: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(dir), tempWorkspacePrefix) {
		t.Fatalf("directory base %q lacks prefix %q", filepath.Base(dir), tempWorkspacePrefix)
	}
	if parent := filepath.Dir(dir); !samePath(parent, root) {
		t.Fatalf("created dir %q is not under redirected temp root %q", dir, root)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("created dir missing: %v", err)
	}

	if err := a.DeleteTempWorkspace(dir); err != nil {
		t.Fatalf("DeleteTempWorkspace: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dir still exists after delete: %v", err)
	}

	// 幂等：再删一次已不存在的目录不应报错（RemoveAll 语义）。
	if err := a.DeleteTempWorkspace(dir); err != nil {
		t.Fatalf("second DeleteTempWorkspace: %v", err)
	}
}

func TestDeleteTempWorkspaceRejectsInvalidPaths(t *testing.T) {
	root := redirectTempRoot(t)
	a := NewApp()

	// 在重定向根下造几个诱饵目录，验证护栏拒绝时它们原样保留。
	decoyHome := filepath.Join(t.TempDir(), "user-home")
	if err := os.MkdirAll(filepath.Join(decoyHome, "ally-temp-evil"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 拒绝用例只使用测试沙箱内或不存在的路径：护栏是纯词法校验，不依赖
	// 目标存在。绝不把真实系统路径（C:\Windows、/etc 等）或会解析到沙箱外的
	// 路径喂给一个底层是 os.RemoveAll 的函数——护栏一旦回归，那种用例会
	// 把测试变成对真实路径的删除尝试。
	invalid := []string{
		"",
		"   ",
		filepath.Join(root, "not-ally-temp"),
		filepath.Join(root, "ally-temp-x", "nested"),
		filepath.Join(decoyHome, "ally-temp-evil"),
		"ally-temp-relative",
	}
	for _, path := range invalid {
		if err := a.DeleteTempWorkspace(path); err == nil {
			t.Fatalf("DeleteTempWorkspace(%q) unexpectedly succeeded", path)
		} else if code := toolErrorCode(err); code != tempWorkspaceErrorCode {
			t.Fatalf("DeleteTempWorkspace(%q) error code = %q, want %q", path, code, tempWorkspaceErrorCode)
		}
	}
	if _, err := os.Stat(filepath.Join(decoyHome, "ally-temp-evil")); err != nil {
		t.Fatalf("decoy directory was deleted: %v", err)
	}
}

func TestTempWorkspaceScheduledTaskIsEphemeral(t *testing.T) {
	redirectTempRoot(t)
	root := t.TempDir()
	app := NewApp()
	app.configPath = filepath.Join(root, "config.json")
	app.config = ConfigState{Workspace: root}
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.stopScheduledTaskManager)
	t.Cleanup(app.cleanupTempWorkspacesOnExit)

	tempDir, err := app.CreateTempWorkspace()
	if err != nil {
		t.Fatalf("CreateTempWorkspace: %v", err)
	}

	persistent, err := app.executeScheduledTaskTool(ConfigState{Workspace: root}, ScheduledTaskToolRequest{
		Action: "create", Name: "keep", Instruction: "x", Schedule: "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	keepID := persistent.(ScheduledTaskToolResult).Task.ID
	ephemeral, err := app.executeScheduledTaskTool(ConfigState{Workspace: tempDir}, ScheduledTaskToolRequest{
		Action: "create", Name: "temp", Instruction: "x", Schedule: "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	tempID := ephemeral.(ScheduledTaskToolResult).Task.ID

	data, err := os.ReadFile(filepath.Join(root, "scheduled_tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored []ScheduledTask
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].ID != keepID {
		t.Fatalf("temp workspace task must not be persisted, store = %#v", stored)
	}

	if err := app.DeleteTempWorkspace(tempDir); err != nil {
		t.Fatalf("DeleteTempWorkspace: %v", err)
	}
	tasks := app.ListScheduledTasks()
	if len(tasks) != 1 || tasks[0].ID != keepID {
		t.Fatalf("closing temp workspace must remove task %s, got %#v", tempID, tasks)
	}

	app.stopScheduledTaskManager()
	app2 := NewApp()
	app2.configPath = filepath.Join(root, "config.json")
	app2.config = ConfigState{Workspace: root}
	if err := app2.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app2.stopScheduledTaskManager)
	restored := app2.ListScheduledTasks()
	if len(restored) != 1 || restored[0].ID != keepID {
		t.Fatalf("restart must restore only persistent task, got %#v", restored)
	}
}

func TestScheduledTaskLoadDropsTempWorkspaceTasks(t *testing.T) {
	root := redirectTempRoot(t)
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	tempDir, err := os.MkdirTemp("", tempWorkspacePrefix+"old-*")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "scheduled_tasks.json")
	stored := []ScheduledTask{
		{ID: "task_old_temp", Name: "temp", Instruction: "x", Workspace: tempDir,
			Schedule: ScheduledTaskSchedule{Type: "interval", Every: "1h"}, LastStatus: "scheduled"},
		{ID: "task_normal", Name: "normal", Instruction: "x", Workspace: workspace,
			Schedule: ScheduledTaskSchedule{Type: "interval", Every: "1h"}, LastStatus: "scheduled"},
	}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.configPath = filepath.Join(root, "config.json")
	app.config = ConfigState{Workspace: workspace}
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.stopScheduledTaskManager)

	tasks := app.ListScheduledTasks()
	if len(tasks) != 1 || tasks[0].ID != "task_normal" {
		t.Fatalf("temp workspace task must not load, got %#v", tasks)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rewritten []ScheduledTask
	if err := json.Unmarshal(data, &rewritten); err != nil {
		t.Fatal(err)
	}
	if len(rewritten) != 1 || rewritten[0].ID != "task_normal" {
		t.Fatalf("stale temp workspace task must be dropped from store, got %#v", rewritten)
	}
}

func TestDeleteTempWorkspaceStopsAndRemovesServices(t *testing.T) {
	redirectTempRoot(t)
	app := NewApp()
	app.configPath = filepath.Join(t.TempDir(), "config.json")
	t.Cleanup(app.cleanupTempWorkspacesOnExit)
	tempDir, err := app.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	app.services["svc_temp"] = &managedService{
		info:     ServiceInfo{ID: "svc_temp", Workspace: tempDir, Status: "running"},
		stopTree: func() error { stopped = true; return nil },
	}
	keepWorkspace := t.TempDir()
	app.services["svc_keep"] = &managedService{
		info: ServiceInfo{ID: "svc_keep", Workspace: keepWorkspace, Status: "exited"},
	}
	if err := app.DeleteTempWorkspace(tempDir); err != nil {
		t.Fatal(err)
	}
	if !stopped {
		t.Fatal("temp workspace service was not stopped")
	}
	services := app.ListServices().Services
	if len(services) != 1 || services[0].ID != "svc_keep" {
		t.Fatalf("temp workspace service record survived deletion: %#v", services)
	}
}

func TestDeleteTempWorkspaceRemovesServicesStartedByCancellingTask(t *testing.T) {
	redirectTempRoot(t)
	app := newIsolatedTestApp(t)
	app.configPath = filepath.Join(t.TempDir(), "config.json")
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.stopScheduledTaskManager)
	dir, err := app.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.DeleteTempWorkspace(dir) })
	m, _ := app.scheduledTaskManager()
	m.tasks["closing-task"] = &ScheduledTask{ID: "closing-task", Workspace: dir, Running: true}
	// Model a worker publishing its final service before acknowledging cancel.
	stopped := false
	m.cancels["closing-task"] = func() {
		app.servicesMu.Lock()
		app.services["late-service"] = &managedService{
			info:     ServiceInfo{ID: "late-service", Workspace: dir, Status: "running"},
			stopTree: func() error { stopped = true; return nil },
		}
		app.servicesMu.Unlock()
	}
	if err := app.DeleteTempWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	if services := app.ListServices().Services; !stopped || len(services) != 0 {
		t.Fatalf("cancelled task left a service behind: stopped=%v services=%+v", stopped, services)
	}
}

func TestDeleteTempWorkspaceWaitsForRunningScheduledCommand(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		name := "listed"
		if deleted {
			name = "already-deleted"
		}
		t.Run(name, func(t *testing.T) { testDeleteTempWorkspaceWaitsForCommand(t, deleted) })
	}
}

func testDeleteTempWorkspaceWaitsForCommand(t *testing.T, deleted bool) {
	t.Helper()
	redirectTempRoot(t)
	app := newIsolatedTestApp(t)
	app.configPath = filepath.Join(t.TempDir(), "config.json")
	app.ctx = t.Context()
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.stopScheduledTaskManager)
	dir, err := app.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.DeleteTempWorkspace(dir) })
	task, err := app.scheduled.create(ConfigState{Workspace: dir}, ScheduledTaskToolRequest{
		Name: "closing command", Command: "echo ready > ready.txt; sleep 5", Schedule: "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	m := app.scheduled
	m.trigger(task.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready.txt")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("scheduled command did not start")
		case <-poll.C:
		}
	}
	if deleted {
		if err := m.delete(task.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.DeleteTempWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	if len(m.runSem) != 0 || len(m.list()) != 0 {
		t.Fatal("workspace deletion returned before its scheduled worker stopped")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("workspace survived deletion: %v", err)
	}
}

func TestDeleteTempWorkspaceFromScheduledEvent(t *testing.T) {
	for _, event := range []string{"scheduled:run_start", "scheduled:run_done"} {
		t.Run(event, func(t *testing.T) {
			redirectTempRoot(t)
			app := newIsolatedTestApp(t)
			app.configPath = filepath.Join(t.TempDir(), "config.json")
			app.ctx = t.Context()
			if err := app.startScheduledTaskManager(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.stopScheduledTaskManager)
			dir, err := app.CreateTempWorkspace()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = app.DeleteTempWorkspace(dir) })
			m := app.scheduled
			task, err := m.create(ConfigState{Workspace: dir}, ScheduledTaskToolRequest{
				Name: "event cleanup", Command: "echo complete", Schedule: "1h",
			})
			if err != nil {
				t.Fatal(err)
			}
			deleted := make(chan error, 1)
			m.events = nativeEventSink{send: func(name string, _ any) {
				if name == event {
					deleted <- app.DeleteTempWorkspace(dir)
				}
			}}
			go m.trigger(task.ID)
			select {
			case err := <-deleted:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("event callback waited for its own scheduled worker")
			}
			if len(m.list()) != 0 {
				t.Fatal("event callback left its task behind")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("event callback did not remove workspace: %v", err)
			}
		})
	}
}

func TestTempWorkspaceTaskCreationWarns(t *testing.T) {
	redirectTempRoot(t)
	app := newIsolatedToolTestApp(t)
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.cleanupTempWorkspacesOnExit)
	t.Cleanup(app.stopAllServices)
	t.Cleanup(app.stopScheduledTaskManager)
	tempDir, err := app.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg := ConfigState{Workspace: tempDir}

	scheduledArgs := []byte(`{"action":"create","name":"temp task","instruction":"x","schedule":"1h"}`)
	scheduled := app.executeTool(ctx, cfg, "s", "scheduled_task", scheduledArgs)
	if !scheduled.OK || len(scheduled.Warnings) == 0 {
		t.Fatalf("temp workspace scheduled task must carry a warning: %+v", scheduled)
	}
	if text := compactToolResultForModel("scheduled_task", scheduled, ""); !strings.Contains(text, "warnings=") {
		t.Fatalf("model result lost warning: %s", text)
	}
	normal := app.executeTool(ctx, ConfigState{Workspace: app.config.Workspace}, "s", "scheduled_task", scheduledArgs)
	if !normal.OK || len(normal.Warnings) != 0 {
		t.Fatalf("normal workspace scheduled task must not warn: %+v", normal)
	}

	serviceArgs := []byte(`{"action":"start","purpose":"temp worker","command":"echo ok"}`)
	service := app.executeTool(ctx, cfg, "s", "service", serviceArgs)
	if !service.OK || len(service.Warnings) == 0 {
		t.Fatalf("temp workspace service must carry a warning: %+v", service)
	}
	if info, ok := service.Data.(ServiceInfo); !ok || info.Description != "temp worker" {
		t.Fatalf("service start did not persist purpose as description: %+v", service)
	}
	if text := compactToolResultForModel("service", service, ""); !strings.Contains(text, "warnings=") {
		t.Fatalf("model result lost warning: %s", text)
	}
	// Allow the short-lived process to release its Windows working-directory
	// handle before the test's temporary workspace teardown.
	app.servicesMu.Lock()
	var done <-chan struct{}
	for _, proc := range app.services {
		done = proc.waitDone
	}
	app.servicesMu.Unlock()
	if done == nil {
		t.Fatal("temporary workspace service was not registered")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("temporary workspace service did not finish")
	}
}

func TestCleanupTempWorkspacesOnExit(t *testing.T) {
	redirectTempRoot(t)
	a := NewApp()

	dirs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		dir, err := a.CreateTempWorkspace()
		if err != nil {
			t.Fatalf("CreateTempWorkspace: %v", err)
		}
		dirs = append(dirs, dir)
	}
	a.cleanupTempWorkspacesOnExit()
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("temp dir %q survived exit cleanup: %v", dir, err)
		}
	}
}

func TestCleanupStaleTempWorkspaces(t *testing.T) {
	root := redirectTempRoot(t)
	a := NewApp()

	stale := filepath.Join(root, tempWorkspacePrefix+"stale")
	fresh := filepath.Join(root, tempWorkspacePrefix+"fresh")
	foreign := filepath.Join(root, "unrelated-dir")
	for _, dir := range []string{stale, fresh, foreign} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	staleTime := time.Now().Add(-staleTempWorkspaceAge - time.Hour)
	if err := os.Chtimes(stale, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	a.cleanupStaleTempWorkspaces()

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale dir survived cleanup: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh dir was wrongly deleted: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatalf("foreign dir was wrongly deleted: %v", err)
	}
}

func TestCleanupStaleTempWorkspacesPreservesOtherActiveProfile(t *testing.T) {
	const fixtureEnv = "ALLY_TEST_STALE_TEMP_SHARED_ROOT"
	if root := os.Getenv(fixtureEnv); root != "" {
		t.Setenv("TMPDIR", root)
		t.Setenv("TEMP", root)
		t.Setenv("TMP", root)
		owner := newAppState(filepath.Join(root, "owner-appdata"))
		if err := owner.acquireRuntimeLock(); err != nil {
			t.Fatal(err)
		}
		// Do not run normal temp cleanup in this helper: its descendants
		// should look abandoned to the other profile once the process exits.
		defer owner.runtime.lock.Unlock()
		dir, err := owner.CreateTempWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		nested := filepath.Join(dir, "nested")
		if err := os.Mkdir(nested, 0o700); err != nil {
			t.Fatal(err)
		}
		stale := time.Now().Add(-staleTempWorkspaceAge - time.Hour)
		if err := os.Chtimes(dir, stale, stale); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "work.txt"), []byte("still active"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Keep this test's App (and the workspace lease it owns) alive
		// while the second process attempts startup cleanup.
		runtime.GC()
		fmt.Println(dir)
		_, _ = io.Copy(io.Discard, os.Stdin)
		runtime.KeepAlive(owner)
		return
	}

	root := redirectTempRoot(t)
	other := newAppState(filepath.Join(root, "other-appdata"))
	if err := other.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	defer other.runtime.lock.Unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCleanupStaleTempWorkspacesPreservesOtherActiveProfile$")
	cmd.Env = append(os.Environ(), fixtureEnv+"="+root)
	var childErrors bytes.Buffer
	cmd.Stderr = &childErrors
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		_ = in.Close()
		if !waited {
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		_ = cmd.Wait()
		waited = true
		t.Fatalf("workspace owner did not start: %v; %s", scanner.Err(), childErrors.String())
	}
	dir := scanner.Text()
	if !isValidTempWorkspacePath(dir) || !samePath(filepath.Dir(dir), root) {
		t.Fatalf("unexpected workspace outside fixture: %q", dir)
	}
	other.cleanupStaleTempWorkspaces()
	if err := other.DeleteTempWorkspace(dir); err == nil {
		t.Error("a second profile was allowed to delete the live workspace")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "nested", "work.txt")); err != nil || string(data) != "still active" {
		t.Errorf("an independent running profile's aging workspace was deleted: %q, %v", data, err)
	}

	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	// Drain the test executable's final PASS output before waiting.
	_, _ = io.Copy(io.Discard, out)
	err = cmd.Wait()
	waited = true
	if err != nil {
		t.Fatalf("workspace owner subprocess: %v; %s", err, childErrors.String())
	}
	other.cleanupStaleTempWorkspaces()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("workspace remained after its owner exited: %v", err)
	}
	if _, err := os.Stat(tempWorkspaceLeasePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("lease remained after the stale workspace was removed: %v", err)
	}
}

func TestCleanupTempWorkspacesOnExitKeepsOtherLocalRegistry(t *testing.T) {
	root := redirectTempRoot(t)
	a, b := newAppState(filepath.Join(root, "first")), newAppState(filepath.Join(root, "second"))
	t.Cleanup(b.cleanupTempWorkspacesOnExit)
	first, err := a.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	a.cleanupTempWorkspacesOnExit()
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("first runtime's workspace remained: %v", err)
	}
	if _, err := os.Stat(tempWorkspaceLeasePath(first)); !os.IsNotExist(err) {
		t.Fatalf("first runtime's workspace lease remained: %v", err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatalf("second runtime's workspace was removed: %v", err)
	}
	if _, err := a.CreateTempWorkspace(); err == nil {
		t.Fatal("a late request created another workspace after shutdown")
	}
}

func TestTempWorkspaceDeletionPreservesActiveTaskDuringRuntimeStop(t *testing.T) {
	redirectTempRoot(t)
	a := newIsolatedChatTestApp(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var released bool
	unblock := func() {
		if !released {
			close(release)
			released = true
		}
	}
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name == "sub:spawn" {
			close(started)
			<-release
		}
	}}
	if err := a.startRuntime(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		unblock()
		_ = a.stopRuntime(time.Second)
	})
	dir, err := a.CreateTempWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "still-needed.txt")
	if err := os.WriteFile(file, []byte("still active"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := a.scheduledTaskManager()
	if err != nil {
		t.Fatal(err)
	}
	cfg := ConfigState{Workspace: dir, ProviderName: "fixture", Model: "fixture"}
	cfg.Models = []ModelConfig{{ProviderName: cfg.ProviderName, Model: cfg.Model, APIFormat: apiFormatOpenAIChat}}
	a.mu.Lock()
	a.config.Models = cfg.Models
	a.mu.Unlock()
	task, err := m.create(cfg, ScheduledTaskToolRequest{Name: "fixture", Instruction: "local test only", Schedule: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	m.trigger(task.ID)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("actual scheduled worker did not start: %v", m.list())
	}

	quit := make(chan error, 1)
	go func() { quit <- a.stopRuntime(3 * time.Second) }()
	deadline := time.Now().Add(time.Second)
	for {
		a.scheduledMu.Lock()
		closing := a.scheduledClosing
		a.scheduledMu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("runtime shutdown did not close scheduler admission")
		}
		time.Sleep(time.Millisecond)
	}

	// A desktop last-tab close has already queued this backend call while
	// quit is waiting for a scheduled worker to acknowledge cancellation.
	if err := a.DeleteTempWorkspace(dir); err == nil {
		t.Error("workspace deletion reported success during active task shutdown")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "still active" {
		t.Errorf("the runtime destroyed workspace data before the task stopped: %q, %v", data, err)
	}
	unblock()
	if err := <-quit; err != nil {
		t.Fatalf("runtime shutdown after the worker left: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("workspace was not removed after the worker left: %v", err)
	}
}
