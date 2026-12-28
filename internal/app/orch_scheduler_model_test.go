// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// TestScheduledTaskRecordsModelIdentity: 配置里只有「最近使用模型」身份、且它会被
// 用户切走，所以 LLM 委托型任务必须在创建时把自己的模型身份记进任务记录（之后切
// 模型不影响已建任务）；命令型任务不碰模型，留空。
func TestScheduledTaskRecordsModelIdentity(t *testing.T) {
	root := t.TempDir()
	app := NewApp()
	app.configPath = filepath.Join(root, "config.json")
	app.config = ConfigState{
		Workspace: root,
		Models: []ModelConfig{
			{ProviderName: "Relay", Model: "relay-model", APIFormat: apiFormatOpenAIChat, APIKeys: []string{"k1"}},
			{ProviderName: "Other", Model: "other-model", APIFormat: apiFormatOpenAIChat, APIKeys: []string{"k2"}},
		},
	}
	if err := app.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.stopScheduledTaskManager)

	// 创建任务时执行方交给工具的请求配置（StartChat 展开后的形状）。
	runCfg := ConfigState{
		Workspace:    root,
		ProviderName: "Relay",
		APIFormat:    apiFormatOpenAIChat,
		Model:        "relay-model",
		Models:       app.config.Models,
	}
	runCfg.Models = append(runCfg.Models, ModelConfig{ModelID: "explicit", ProviderName: "Relay", Model: "relay-model", BaseURL: defaultBaseURLForAPIFormat(apiFormatOpenAIChat)})
	runCfg.fillDefaultModelURL()
	if _, err := app.executeScheduledTaskTool(runCfg, ScheduledTaskToolRequest{
		Action:      "create",
		Name:        "llm",
		Instruction: "summarize the repo",
		Schedule:    "30m",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.executeScheduledTaskTool(runCfg, ScheduledTaskToolRequest{
		Action:   "create",
		Name:     "cmd",
		Command:  "echo hi",
		Schedule: "30m",
	}); err != nil {
		t.Fatal(err)
	}

	tasks := app.ListScheduledTasks()
	if len(tasks) != 2 {
		t.Fatalf("expected two tasks, got %#v", tasks)
	}
	byName := map[string]ScheduledTask{}
	for _, task := range tasks {
		byName[task.Name] = task
	}
	llm := byName["llm"]
	if llm.Model == nil || llm.Model.ProviderName != "Relay" || llm.Model.Model != "relay-model" {
		t.Fatalf("LLM task must record the model in use at creation, got %#v", llm.Model)
	}
	if cmd := byName["cmd"]; cmd.Model != nil {
		t.Fatalf("command task must not record a model, got %#v", cmd.Model)
	}

	// 任务记录的模型按身份在 models[] 里展开：命中就用那一条，预设被删就明确失败，
	// 不静默换一个模型跑用户的任务。
	if _, ok := modelConfigForTask(ConfigState{Models: []ModelConfig{{ProviderName: "Other", Model: llm.Model.Model}}}, llm); ok {
		t.Fatal("deleted model switched provider")
	}
	resolved, ok := modelConfigForTask(ConfigState{Models: app.config.Models, ContextWindow: 12345}, llm)
	if !ok || resolved.ContextWindow != 0 || resolved.ProviderName != "Relay" || resolved.Model != "relay-model" {
		t.Fatalf("recorded identity must expand from models[], got ok=%v cfg=%#v", ok, resolved)
	}
	if _, ok := modelConfigForTask(ConfigState{Models: []ModelConfig{{Model: "other-model"}}}, llm); ok {
		t.Fatal("a dangling identity must not silently fall back to another model")
	}
	if llm.ModelID != presetID(app.config.Models[0]) || llm.Model.BaseURL != "" {
		t.Fatal("missing stable model ID")
	}
	if cfg, ok := modelConfigForTask(ConfigState{Models: []ModelConfig{{ModelID: llm.ModelID, Model: "renamed"}}}, llm); !ok || cfg.Model != "renamed" {
		t.Fatal("an edit broke the task binding")
	}
	if _, ok := modelConfigForTask(ConfigState{Models: []ModelConfig{{ModelID: "replacement", ProviderName: "Relay", Model: "relay-model"}}}, llm); ok {
		t.Fatal("deleted preset was silently replaced")
	}
	if cfg, ok := modelConfigForTask(app.config, ScheduledTask{Model: llm.Model}); !ok || cfg.Model != "relay-model" {
		t.Fatal("legacy pinned model lost")
	}
	// 旧任务文件没有模型身份：回落到配置里的模型（与记录模型之前的行为一致）。
	legacy, ok := modelConfigForTask(ConfigState{Model: "other-model"}, ScheduledTask{})
	if !ok || legacy.Model != "other-model" {
		t.Fatalf("tasks without a recorded identity must fall back to the request config, got ok=%v cfg=%#v", ok, legacy)
	}
	if _, ok := modelConfigForTask(ConfigState{}, ScheduledTask{}); ok {
		t.Fatal("no recorded identity and no configured model must be reported as unusable")
	}
}

func TestScheduledTaskModelSourceMatchesLegacyAndNewIdentities(t *testing.T) {
	models := []ModelConfig{
		{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1"},
		{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1"},
	}
	legacy := ScheduledTask{Model: &ModelIdentity{ProviderName: "Relay", Model: "same"}}
	if _, ok := modelConfigForTask(ConfigState{Models: models}, legacy); ok {
		t.Fatal("ambiguous legacy task identity must not guess a source")
	}
	if cfg, ok := modelConfigForTask(ConfigState{Models: models[:1]}, legacy); !ok || cfg.BaseURL != "https://a.example/v1" {
		t.Fatalf("legacy task identity must match the unique source, ok=%v cfg=%#v", ok, cfg)
	}
	pinned := ScheduledTask{Model: &ModelIdentity{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1"}}
	if cfg, ok := modelConfigForTask(ConfigState{Models: models}, pinned); !ok || cfg.BaseURL != "https://b.example/v1" {
		t.Fatalf("pinned source not resolved, ok=%v cfg=%#v", ok, cfg)
	}
}

func TestQueuedScheduledTaskKeepsCancelOrTimeoutStatus(t *testing.T) {
	for _, want := range []string{"cancelled", "timed_out"} {
		t.Run(want, func(t *testing.T) {
			root := t.TempDir()
			a := NewApp()
			if want == "timed_out" {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now())
				defer cancel()
				a.ctx = ctx
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				a.ctx = ctx
			}
			a.config = ConfigState{Workspace: root, Models: []ModelConfig{
				{ModelID: "test-id", ProviderName: "test", Model: "test-model", APIFormat: apiFormatOpenAIChat},
			}}
			a.subSlots.setLimit(1)
			// Keep the task in the wait path without starting a model.
			if err := a.acquireSubagentSlot(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer a.releaseSubagentSlot()
			task := ScheduledTask{ID: "task", Workspace: root, Instruction: "queued", ModelID: "test-id", TimeoutSeconds: 10, Running: true}
			m := &scheduledTaskManager{
				app: a, path: filepath.Join(root, "tasks.json"), tasks: map[string]*ScheduledTask{task.ID: &task},
				cancels: make(map[string]context.CancelFunc), runSem: make(chan struct{}, 1),
			}
			m.runSem <- struct{}{}
			m.run(task)
			if task.LastStatus != want || task.Running || task.LastError == "" {
				t.Fatalf("queued task ended as %q (running=%v, error=%q), want %q", task.LastStatus, task.Running, task.LastError, want)
			}
		})
	}
}

func TestScheduledTaskModelDoesNotReceiveDelegationTools(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	app.ctx = context.Background()
	root := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		hasCommand := false
		for _, tool := range req.Tools {
			switch name := tool.Function.Name; name {
			case "command":
				hasCommand = true
			case "ask", "scheduled_task", "subagent":
				t.Errorf("scheduled model received unavailable tool %q", name)
			}
		}
		if !hasCommand {
			t.Error("scheduled model did not receive command")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentTextReply("scheduled report"))
	}))
	defer server.Close()

	app.config = ConfigState{Workspace: root, Models: []ModelConfig{
		{ModelID: "test-id", ProviderName: "test", Model: "test-model", APIFormat: apiFormatOpenAIChat, BaseURL: server.URL},
	}}
	task := ScheduledTask{ID: "task", Workspace: root, Instruction: "inspect", ModelID: "test-id", TimeoutSeconds: 10, MaxSteps: 2, Running: true}
	manager := &scheduledTaskManager{
		app: app, path: filepath.Join(root, "tasks.json"), tasks: map[string]*ScheduledTask{task.ID: &task},
		cancels: make(map[string]context.CancelFunc), runSem: make(chan struct{}, 1),
	}
	manager.runSem <- struct{}{}
	manager.run(task)
	if task.LastStatus != "completed" || task.LastSummary != "scheduled report" {
		t.Fatalf("scheduled task = %q, summary = %q, error = %q", task.LastStatus, task.LastSummary, task.LastError)
	}
}
