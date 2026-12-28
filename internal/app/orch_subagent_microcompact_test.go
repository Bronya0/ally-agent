// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestChatChildMicrocompactTouchesOnlyItsToolHistory(t *testing.T) {
	const session = "microcompact-parent"
	a := newIsolatedChatTestApp(t)
	parentResults, _ := microcompactHistory(microcompactNoticeThreshold, "c1")
	parentResults = parentResults[:len(parentResults)-2] // No cleanup call yet.
	for i := 1; i < len(parentResults); i += 2 {
		parentResults[i].Content = toolResultContentForModel("Keep the parent's evidence.", microcompactMintID("calculate", (i+1)/2))
	}
	parentMessages := append([]openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Keep the parent's question."}}, parentResults...)
	if err := a.saveHistory(session, parentMessages); err != nil {
		t.Fatal(err)
	}
	before := a.loadSessionHistoryCopy(session)
	a.recordMicrocompactNotice(session, "parent-notice")

	batch := make([]map[string]any, microcompactNoticeThreshold)
	for i := range batch {
		batch[i] = map[string]any{
			"index": i, "id": "worker-call-" + strconv.Itoa(i), "type": "function",
			"function": map[string]any{
				"name": "calculate", "arguments": fmt.Sprintf("{\"expression\":%q}", fmt.Sprintf("%d+1", 1000+i)),
			},
		}
	}
	delta, err := json.Marshal(map[string]any{"choices": []map[string]any{{
		"index": 0, "delta": map[string]any{"tool_calls": batch},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	h := newSubagentReportHarness(t,
		"data: "+string(delta)+"\n\n"+sseChatFinishChunk("tool_calls")+sseDone,
		subagentToolCallReply("micro_compact", "{\"trims\":[{\"id\":\"c1\",\"reason\":\"checked\"}]}"),
		subagentTextReply("The first calculation is no longer needed."),
	)
	var receipt string
	a.events = nativeEventSink{send: func(name string, p any) {
		if fields, ok := p.(map[string]any); name == "sub:tool:result" && ok && fields["name"] == microcompactName {
			receipt, _ = fields["summary"].(string)
		}
	}}
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	cfg.ContextWindow = 128000
	g := newDelegateGroup()
	ctx := context.WithValue(t.Context(), delegateGroupKey{}, g)
	if _, err := a.executeDelegate(ctx, cfg, session, AgentDelegateRequest{Task: "Verify the calculations", MaxSteps: 5}); err != nil {
		t.Fatal(err)
	}
	g.workers.Wait()

	requests := h.recorded()
	if len(requests) != 3 {
		t.Fatalf("wanted work, cleanup, and reporting requests, got %d", len(requests))
	}
	assertToolPairing(t, requests[2].Messages)
	prefix := requests[0].Messages
	if len(requests[2].Messages) < len(prefix) || !reflect.DeepEqual(prefix, requests[2].Messages[:len(prefix)]) {
		t.Fatal("child cleanup changed the initial task prompt or budget")
	}
	if !toolsContainBuiltin(requests[0].Tools, microcompactName) {
		t.Fatal("child cleanup was not available by default")
	}
	if !requestHasMessage(requests[1], "tool", "id=c1") ||
		!requestHasMessage(requests[1], "user", turnNoticeMarker(microcompactName)) {
		t.Fatal("the child could not discover addresses and the cleanup quota")
	}
	if !requestHasMessage(requests[2], "tool", "[trimmed: checked]") ||
		!requestHasMessage(requests[2], "tool", "cleared=1") ||
		requestHasMessage(requests[2], "tool", "1000+1") ||
		!requestHasMessage(requests[2], "tool", "1001+1") ||
		requestHasMessage(requests[2], "user", turnNoticeMarker(microcompactName)) {
		t.Fatal("cleanup did not clear just the requested child output or leave the reminder transient")
	}
	if !strings.HasPrefix(receipt, "// micro_compact | cleared=1") {
		t.Fatalf("child did not report the applied receipt: %q", receipt)
	}

	after := a.loadSessionHistoryCopy(session)
	a.mu.Lock()
	parentNotice := a.historyCacheStateLocked(session).microcompactNoticeAfter
	a.mu.Unlock()
	if !reflect.DeepEqual(before, after) || parentNotice != "parent-notice" {
		t.Fatal("child cleanup touched the main session's history or reminder cursor")
	}
}

func TestChatChildMicrocompactHonorsToolSwitches(t *testing.T) {
	for _, setting := range []string{"global", "child"} {
		t.Run(setting, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			h := newSubagentReportHarness(t,
				subagentToolCallReply("micro_compact", "{\"trims\":[{\"id\":\"c1\",\"reason\":\"checked\"}]}"),
				subagentTextReply("Cleanup is disabled."),
			)
			cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
			if setting == "global" {
				cfg.DisabledTools = []string{microcompactName}
			} else {
				cfg.SubagentDisabledTools = []string{microcompactName}
			}
			g := newDelegateGroup()
			ctx := context.WithValue(t.Context(), delegateGroupKey{}, g)
			if _, err := a.executeDelegate(ctx, cfg, "parent", AgentDelegateRequest{Task: "Check cleanup availability", MaxSteps: 3}); err != nil {
				t.Fatal(err)
			}
			g.workers.Wait()
			requests := h.recorded()
			if len(requests) != 2 || toolsContainBuiltin(requests[0].Tools, microcompactName) ||
				!requestHasMessage(requests[1], "tool", "E_TOOL_DISABLED") {
				t.Fatalf("%s switch did not remove and reject child cleanup", setting)
			}
		})
	}
}
