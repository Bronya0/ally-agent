// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func requestContainsChildReport(t *testing.T, req subagentReportRequest) bool {
	t.Helper()
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "child follows main") || strings.Contains(m.Content, "child finished") {
			return true
		}
	}
	return false
}

func TestSubagentModelChatRouting(t *testing.T) {
	for _, mode := range []string{"follow", "independent", "removed"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			delegate := subagentToolCallReply("subagent", `{"task":"Inspect the plan","role":"reviewer","maxSteps":1}`)
			main := newRoutedReportHarness(t, subagentTextReply("child follows main"), delegate, subagentTextReply("main finished"), subagentTextReply("main finished"))
			child := newSubagentReportHarness(t, subagentTextReply("child finished"))
			cfg := subagentReportBaseConfig(main.server.URL, a.config.Workspace)
			cfg.Model, cfg.ProviderName, cfg.ReasoningEffort = "gpt-5.1", "primary", "low"
			// A same-named model from a different supplier must never substitute for a removed selection.
			selected := ModelConfig{Model: "gpt-5.1", ProviderName: "alternate", BaseURL: child.server.URL, ReasoningEffort: "medium", APIFormat: apiFormatOpenAIChat}
			cfg.Models = []ModelConfig{selected}
			var choice *SubagentModelSelection
			if mode != "follow" {
				choice = &SubagentModelSelection{Model: identityOfModel(selected), ReasoningEffort: "high"}
			}
			if mode == "removed" {
				cfg.Models[0].ProviderName = "different"
			}
			recorder := &compactRecorder{done: make(chan struct{})}
			a.events = recorder
			if _, err := a.StartChat(ChatRequest{SessionID: "chat", Message: "Delegate a review", Config: cfg, SubagentModel: choice}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-recorder.done:
			case <-time.After(5 * time.Second):
				t.Fatal("chat did not finish")
			}
			if status := recorder.endStatus(); status != "run:done" {
				t.Fatalf("chat ended with %s: %v", status, recorder.errorEvents())
			}
			wantMain, wantChild := 2, 0
			if mode == "follow" {
				wantMain = 3
			} else if mode == "independent" {
				wantChild = 1
			}
			mainRequests, childRequests := main.recorded(), child.recorded()
			// An immediate result can share the first post-spawn request.
			// Otherwise the parent gets one more turn to review it.
			if mode != "removed" && !requestContainsChildReport(t, mainRequests[len(mainRequests)-1]) {
				t.Fatal("parent did not receive child outcome")
			}
			if len(mainRequests) == wantMain+1 && mode != "removed" {
				wantMain++
			}
			if len(mainRequests) != wantMain || len(childRequests) != wantChild {
				t.Fatalf("requests (main, child) = (%d, %d), want (%d, %d)", len(mainRequests), len(childRequests), wantMain, wantChild)
			}
			runs := a.GetSubagents()
			if mode == "removed" {
				if len(runs) != 0 {
					t.Fatalf("a removed selection ran a delegate: %+v", runs[0])
				}
				result := a.executeTool(withSubagentModelForRun(context.Background(), resolveSubagentModelForRun(cfg, choice)), cfg, "chat", "subagent", []byte(`{"task":"Inspect the plan","role":"reviewer","maxSteps":1}`))
				if result.OK || result.ErrorCode != "E_SUBAGENT_MODEL" {
					t.Fatalf("removed model result = %+v", result)
				}
				return
			}
			if len(runs) != 1 {
				t.Fatalf("subagent runs = %d, want 1", len(runs))
			}
			if mode == "independent" {
				childRequest, nextMain := childRequests[0], mainRequests[len(mainRequests)-1]
				if childRequest.Model != selected.Model || childRequest.ReasoningEffort != "high" || childRequest.Authorization != "" || nextMain.Model != cfg.Model || nextMain.ReasoningEffort != "low" || nextMain.Authorization != "Bearer test-key" {
					t.Fatal("delegation mixed the main and subagent model parameters")
				}
				if runs[0].ProviderName != selected.ProviderName || runs[0].ReasoningEffort != "high" || !runs[0].IndependentModel {
					t.Fatalf("independent routing did not isolate the child: %+v", runs[0])
				}
			} else if runs[0].Model != cfg.Model || runs[0].ProviderName != "primary" || runs[0].ReasoningEffort != "low" || runs[0].IndependentModel {
				t.Fatalf("inherited run did not keep the main configuration: %+v", runs[0])
			}
		})
	}
}

func TestSubagentModelDefaultPersistsIndependently(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	model := ModelConfig{Model: "test-model", ProviderName: "provider", ReasoningEffort: "low"}
	a.config.Models = []ModelConfig{model}
	main := identityOfModel(model)
	a.config.LastUsedModel = &main
	choice := &SubagentModelSelection{Model: main, ReasoningEffort: "high"}
	if err := a.SetNativeSubagentModel(choice); err != nil {
		t.Fatal(err)
	}
	disk, err := readConfigFile(a.configPath)
	if err != nil || !reflect.DeepEqual(disk.LastSubagentModel, choice) || !reflect.DeepEqual(disk.LastUsedModel, &main) || disk.Models[0].ReasoningEffort != "low" {
		t.Fatalf("saved defaults = (%+v, %+v, %+v), err = %v", disk.LastSubagentModel, disk.LastUsedModel, disk.Models, err)
	}
	if err := a.SetNativeSubagentModel(nil); err != nil {
		t.Fatal(err)
	}
	disk, err = readConfigFile(a.configPath)
	if err != nil || disk.LastSubagentModel != nil || !reflect.DeepEqual(disk.LastUsedModel, &main) {
		t.Fatalf("reset defaults = (%+v, %+v), err = %v", disk.LastSubagentModel, disk.LastUsedModel, err)
	}
}
