// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestToolOutcomeUnifiesBusinessStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result toolResult
		want   toolOutcomeState
	}{
		{"command success", toolResult{OK: true, Data: CommandResult{}}, toolSucceeded},
		{"command exit", toolResult{OK: true, Data: &CommandResult{ExitCode: 2}}, toolFailed},
		{"command timeout", toolResult{OK: true, Data: CommandResult{TimedOut: true}}, toolFailed},
		{"remote unknown", toolResult{OK: true, Data: CommandResult{RemoteExitUnconfirmed: true}}, toolUnknown},
		{"http failure", toolResult{OK: true, Data: HTTPRequestToolResult{Status: 404}}, toolFailed},
		{"partial read", toolResult{OK: true, Data: BatchReadResult{Files: []BatchReadResultItem{{Path: "a"}}, Missing: []ReadPathStatus{{Path: "b"}}}}, toolPartial},
		{"all missing", toolResult{OK: true, Data: BatchReadResult{Missing: []ReadPathStatus{{Path: "b"}}}}, toolFailed},
		{"subagent accepted", toolResult{OK: true, Data: AgentDelegateResult{Status: "queued"}}, toolSucceeded},
		{"subagent result read", toolResult{OK: true, Data: AgentDelegateResult{Status: "cancelled", Action: "result"}}, toolSucceeded},
		{"subagent exhausted", toolResult{OK: true, Data: AgentDelegateResult{Status: "completed", StopReason: "step_limit"}}, toolPartial},
		{"subagent failed", toolResult{OK: true, Data: AgentDelegateResult{Status: "failed"}}, toolFailed},
		{"typed nil", toolResult{OK: true, Data: (*BatchReadResult)(nil)}, toolUnknown},
		{"cancelled", toolResult{ErrorCode: "E_CANCELLED"}, toolCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := finishToolResult(tc.result)
			if r.Outcome != tc.want {
				t.Fatalf("unexpected outcome: %+v", r)
			}
			s := newReasoningStash()
			m := openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call", Content: "observation"}
			meta := toolHistoryMetadataFor(openai.ToolCall{}, "", r, "// tool")
			s.recordToolStatus("scope", m, r, meta)
			if meta.Status != tc.want.displayStatus() || s.toolStatuses("scope")[toolStatusIdentity(m)] != (tc.want != toolSucceeded) {
				t.Fatal("provider/display status diverged")
			}
		})
	}
}
